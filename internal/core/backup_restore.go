package core

import (
	"compress/gzip"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/dargen/dockster/internal/backup"
	"github.com/dargen/dockster/internal/composer"
	"github.com/dargen/dockster/internal/store"
)

// Восстановление опаснее любой другой операции: оно перетирает и базу, и тома.
// Поэтому порядок такой — сначала защитная копия текущего состояния, затем данные
// (их можно вернуть повторным восстановлением), и только последней база, после
// чего панель перезапускается уже на ней.

// RestoreInput — что и откуда раскатывать.
type RestoreInput struct {
	DestID   int64  `json:"dest_id"`
	Artifact string `json:"artifact"`
	// Config и Volumes позволяют вернуть только часть копии; по умолчанию берём всё,
	// что в ней есть.
	Config  *bool `json:"config"`
	Volumes *bool `json:"volumes"`
	// KeepStacks оставляет стеки работающими. По умолчанию стеки, чьи тома
	// восстанавливаются, гасятся: распаковка под работающей записью портит данные.
	KeepStacks bool `json:"keep_stacks"`
}

// RunRestore запускает восстановление в фоне и возвращает id записи истории.
func (e *Engine) RunRestore(in RestoreInput) (int64, error) {
	d, err := e.db.GetBackupDest(in.DestID)
	if err != nil {
		return 0, err
	}
	if strings.TrimSpace(in.Artifact) == "" {
		return 0, ErrBadRequest("не указана копия")
	}
	if _, err := backup.New(d.Spec); err != nil {
		return 0, ErrBadRequest(err.Error())
	}
	if !acquireDest(d.ID) {
		return 0, ErrBadRequest("по этому назначению уже идёт прогон")
	}
	run, err := e.db.CreateBackupRun(d.ID, store.BackupKindRestore)
	if err != nil {
		releaseDest(d.ID)
		return 0, err
	}
	run.Artifact = in.Artifact
	go func() {
		defer releaseDest(d.ID)
		e.executeBackup(run, d, func(ctx context.Context, logLine composer.LogFunc) error {
			return e.runRestore(ctx, run, d, in, logLine)
		})
	}()
	return run.ID, nil
}

func (e *Engine) runRestore(ctx context.Context, run *store.BackupRun, d *store.BackupDest,
	in RestoreInput, logLine composer.LogFunc) error {

	dest, err := backup.New(d.Spec)
	if err != nil {
		return err
	}
	local, err := e.downloadArtifact(ctx, dest, in.Artifact, logLine)
	if err != nil {
		return err
	}
	defer os.Remove(local)

	m, err := readManifestFile(local)
	if err != nil {
		return err
	}
	logLine(fmt.Sprintf("Копия от %s, версия Dockster %s",
		m.CreatedAt.Local().Format("02.01.2006 15:04"), m.Dockster))

	wantConfig := m.HasConfig && (in.Config == nil || *in.Config)
	wantVolumes := m.HasVolumes && (in.Volumes == nil || *in.Volumes)
	if !wantConfig && !wantVolumes {
		return fmt.Errorf("нечего восстанавливать: в копии нет выбранных частей")
	}
	run.Config = wantConfig
	run.Size = fileSize(local)

	if err := e.safetyCopy(ctx, logLine); err != nil {
		return fmt.Errorf("защитная копия: %w", err)
	}

	if wantVolumes && !in.KeepStacks {
		e.stopStacksForVolumes(ctx, m, logLine)
	}

	restored, err := e.applyArchive(ctx, local, m, wantConfig, wantVolumes, logLine)
	if err != nil {
		return err
	}
	run.Volumes = restored

	if wantConfig {
		return e.swapDatabase(ctx, logLine)
	}
	logLine("Конфигурация не восстанавливалась — перезапуск не требуется")
	return nil
}

// downloadArtifact тянет копию из хранилища на диск мастера.
func (e *Engine) downloadArtifact(ctx context.Context, dest backup.Destination, name string,
	logLine composer.LogFunc) (string, error) {

	root := e.backupTmpDir()
	if err := os.MkdirAll(root, 0o700); err != nil {
		return "", err
	}
	logLine("Скачиваем копию " + name)
	rc, err := dest.Get(ctx, name)
	if err != nil {
		return "", fmt.Errorf("копия недоступна: %w", err)
	}
	defer rc.Close()

	f, err := os.CreateTemp(root, "restore-*.tar.gz")
	if err != nil {
		return "", err
	}
	size, err := io.Copy(f, rc)
	cerr := f.Close()
	if err == nil && cerr != nil {
		err = cerr
	}
	if err != nil {
		_ = os.Remove(f.Name())
		return "", fmt.Errorf("скачивание копии: %w", err)
	}
	logLine(fmt.Sprintf("Скачано %s", humanSize(size)))
	return f.Name(), nil
}

func readManifestFile(path string) (backup.Manifest, error) {
	f, err := os.Open(path)
	if err != nil {
		return backup.Manifest{}, err
	}
	defer f.Close()
	return backup.ReadManifest(f)
}

// safetyCopy снимает текущее состояние конфигурации рядом с данными: если после
// восстановления окажется, что откатились не туда, вернуться будет куда.
func (e *Engine) safetyCopy(ctx context.Context, logLine composer.LogFunc) error {
	res, err := e.buildArchive(ctx, archiveOptions{
		Destination: "защитная копия перед восстановлением", Config: true,
	}, func(string) {})
	if err != nil {
		return err
	}
	target := filepath.Join(e.backupTmpDir(),
		"pre-restore-"+time.Now().UTC().Format("20060102-150405")+".tar.gz")
	if err := os.Rename(res.Path, target); err != nil {
		_ = os.Remove(res.Path)
		return err
	}
	logLine(fmt.Sprintf("Защитная копия текущей конфигурации: %s (%s)", target, humanSize(res.Size)))
	return nil
}

// stopStacksForVolumes гасит стеки, чьи тома сейчас будут перезаписаны.
func (e *Engine) stopStacksForVolumes(ctx context.Context, m backup.Manifest, logLine composer.LogFunc) {
	projects := map[string]bool{}
	for _, v := range m.Volumes {
		if v.Project != "" {
			projects[v.Project] = true
		}
	}
	if len(projects) == 0 {
		return
	}
	stacks, err := e.db.ListStacks(0)
	if err != nil {
		logLine("! Не удалось получить список стеков: " + err.Error())
		return
	}
	for _, st := range stacks {
		if !projects[st.Project] {
			continue
		}
		sp, err := e.db.GetSpace(st.SpaceID)
		if err != nil {
			continue
		}
		ex, err := e.cluster.Executor(st.NodeID)
		if err != nil {
			logLine(fmt.Sprintf("! Стек %s: узел недоступен (%v)", st.Name, err))
			continue
		}
		logLine("Останавливаем стек " + st.Name)
		if err := e.deployTo(ctx, ex, sp, st, ActionStop, func(string) {}); err != nil {
			logLine(fmt.Sprintf("! Стек %s не остановлен: %v", st.Name, err))
		}
	}
}

// applyArchive проходит архив один раз и раскладывает его части по местам.
// База при этом ложится рядом с боевой: подменять её на живой панели нельзя.
func (e *Engine) applyArchive(ctx context.Context, path string, m backup.Manifest,
	wantConfig, wantVolumes bool, logLine composer.LogFunc) (int, error) {

	byPath := map[string]backup.VolumeEntry{}
	for _, v := range m.Volumes {
		byPath[v.Path] = v
	}

	f, err := os.Open(path)
	if err != nil {
		return 0, err
	}
	defer f.Close()

	restored := 0
	err = backup.Walk(f, func(name string, size int64, body io.Reader) error {
		switch {
		case name == backup.ManifestName:
			return nil

		case name == backup.PathDatabase:
			if !wantConfig {
				return nil
			}
			target := e.cfg.DBPath() + ".restored"
			if err := writeStreamFile(target, body); err != nil {
				return fmt.Errorf("снимок базы: %w", err)
			}
			logLine(fmt.Sprintf("База из копии подготовлена (%s)", humanSize(size)))
			return nil

		case name == backup.PathProjects:
			if !wantConfig {
				return nil
			}
			if err := backup.UnpackDir(body, e.cfg.SpacesDir()); err != nil {
				return fmt.Errorf("каталоги стеков: %w", err)
			}
			logLine("Каталоги стеков восстановлены")
			return nil

		case strings.HasPrefix(name, backup.VolumesDir+"/"):
			if !wantVolumes {
				return nil
			}
			v, ok := byPath[name]
			if !ok {
				logLine("! " + name + " нет в манифесте — пропускаем")
				return nil
			}
			if err := e.restoreVolume(ctx, v, body, logLine); err != nil {
				return err
			}
			restored++
			return nil
		}
		return nil
	})
	if err != nil {
		return restored, err
	}
	return restored, nil
}

// restoreVolume заливает том обратно на тот узел, с которого он снят.
func (e *Engine) restoreVolume(ctx context.Context, v backup.VolumeEntry, body io.Reader,
	logLine composer.LogFunc) error {

	nodeID, title := e.resolveNode(v)
	ex, err := e.cluster.Executor(nodeID)
	if err != nil {
		return fmt.Errorf("узел %s недоступен: %w", title, err)
	}
	gz, err := gzip.NewReader(body)
	if err != nil {
		return fmt.Errorf("том %s повреждён: %w", v.Name, err)
	}
	if err := ex.ImportVolume(ctx, v.Name, gz); err != nil {
		return fmt.Errorf("том %s: %w", v.Name, err)
	}
	logLine(fmt.Sprintf("← том %s (узел %s)", v.Name, title))
	return nil
}

// resolveNode ищет узел копии среди нынешних: сначала по slug, потом по id.
// Не нашли — кладём на мастера: пусть данные вернутся хоть куда-то, чем никуда.
func (e *Engine) resolveNode(v backup.VolumeEntry) (int64, string) {
	list, err := e.db.ListNodes()
	if err != nil {
		return 0, "мастер"
	}
	for _, n := range list {
		if n.Slug != "" && n.Slug == v.Node {
			return n.ID, n.Name
		}
	}
	for _, n := range list {
		if n.ID == v.NodeID {
			return n.ID, n.Name
		}
	}
	return 0, "мастер"
}

// swapDatabase подменяет базу восстановленной и перезапускает панель.
// На живой базе подмена не сработала бы: процесс держит открытый файл.
func (e *Engine) swapDatabase(ctx context.Context, logLine composer.LogFunc) error {
	restored := e.cfg.DBPath() + ".restored"
	if _, err := os.Stat(restored); err != nil {
		return fmt.Errorf("в копии не оказалось базы")
	}
	if err := os.Rename(restored, e.cfg.DBPath()); err != nil {
		return fmt.Errorf("подмена базы: %w", err)
	}
	// Журнал WAL остался от прежней базы и сделал бы новую нечитаемой.
	for _, suffix := range []string{"-wal", "-shm"} {
		_ = os.Remove(e.cfg.DBPath() + suffix)
	}
	logLine("База заменена копией")
	logLine("История этого прогона в новой базе не сохранится — лог целиком виден только здесь")

	insp, err := e.cluster.Local().SelfContainer(ctx)
	if err != nil {
		logLine("! Панель запущена не в контейнере — перезапустите её вручную, чтобы восстановленная база вступила в силу")
		return nil
	}
	logLine("Перезапускаем панель, чтобы она поднялась на восстановленной базе…")
	id := insp.ID
	// Перезапуск откладываем: сначала нужно дописать историю и отдать лог в интерфейс.
	time.AfterFunc(5*time.Second, func() {
		c, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		if err := e.docker.RestartContainer(c, id, 15); err != nil {
			e.log.Printf("перезапуск после восстановления: %v", err)
		}
	})
	return nil
}

func writeStreamFile(path string, r io.Reader) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if _, err := io.Copy(f, r); err != nil {
		f.Close()
		_ = os.Remove(path)
		return err
	}
	return f.Close()
}
