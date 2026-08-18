package core

import (
	"compress/gzip"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"time"

	"github.com/dargen/dockster/internal/backup"
	"github.com/dargen/dockster/internal/composer"
	"github.com/dargen/dockster/internal/config"
	"github.com/dargen/dockster/internal/nodes"
	"github.com/dargen/dockster/internal/store"
)

// Копия собирается в три приёма: части раскладываются по временному каталогу,
// по ним считается манифест, и только потом всё сшивается в один tar.gz.
// Иначе манифест пришлось бы дописывать в конец, а читать его нужно первым.

// archiveOptions — что класть в копию.
type archiveOptions struct {
	Destination string
	Config      bool
	Volumes     bool
}

// archiveResult — готовый файл копии и его оглавление.
type archiveResult struct {
	Path     string
	Manifest backup.Manifest
	Size     int64
}

// backupTmpDir — рабочий каталог: и промежуточные части, и защитные копии.
func (e *Engine) backupTmpDir() string { return filepath.Join(e.cfg.DataDir, "backups") }

// buildArchive собирает копию на диске мастера. Вызывающий обязан удалить result.Path.
func (e *Engine) buildArchive(ctx context.Context, opts archiveOptions,
	logLine composer.LogFunc) (*archiveResult, error) {

	root := e.backupTmpDir()
	if err := os.MkdirAll(root, 0o700); err != nil {
		return nil, fmt.Errorf("рабочий каталог: %w", err)
	}
	stage, err := os.MkdirTemp(root, "stage-")
	if err != nil {
		return nil, fmt.Errorf("временный каталог: %w", err)
	}
	defer os.RemoveAll(stage)

	now := time.Now()
	m := backup.Manifest{
		Version:     backup.FormatVersion,
		CreatedAt:   now.UTC(),
		Dockster:    config.Version,
		Destination: opts.Destination,
		HasConfig:   opts.Config,
		HasVolumes:  opts.Volumes,
		Volumes:     []backup.VolumeEntry{},
		Stacks:      []backup.StackEntry{},
	}
	if host, herr := os.Hostname(); herr == nil {
		m.Hostname = host
	}
	var files []backup.StagedFile

	if opts.Config {
		part, cfgFiles, cerr := e.stageConfig(stage, logLine)
		if cerr != nil {
			return nil, cerr
		}
		m.Config = part
		files = append(files, cfgFiles...)
	}
	m.Stacks = e.stackEntries()

	if opts.Volumes {
		vols, volFiles, verr := e.stageVolumes(ctx, stage, logLine)
		if verr != nil {
			return nil, verr
		}
		m.Volumes = vols
		files = append(files, volFiles...)
	}
	for _, f := range files {
		if st, serr := os.Stat(f.Path); serr == nil {
			m.TotalSize += st.Size()
		}
	}

	name := backup.ArtifactName(now)
	out := filepath.Join(root, "tmp-"+name)
	if err := writeArchiveFile(out, m, files); err != nil {
		_ = os.Remove(out)
		return nil, err
	}
	st, err := os.Stat(out)
	if err != nil {
		return nil, err
	}
	logLine(fmt.Sprintf("Архив собран: %s (%s)", name, humanSize(st.Size())))
	return &archiveResult{Path: out, Manifest: m, Size: st.Size()}, nil
}

func writeArchiveFile(path string, m backup.Manifest, files []backup.StagedFile) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if err := backup.WriteArchive(f, m, files); err != nil {
		f.Close()
		return fmt.Errorf("сборка архива: %w", err)
	}
	return f.Close()
}

// stageConfig кладёт во временный каталог снимок базы и каталоги проектов.
func (e *Engine) stageConfig(stage string, logLine composer.LogFunc) (*backup.ConfigEntry,
	[]backup.StagedFile, error) {

	dir := filepath.Join(stage, "config")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, nil, err
	}
	// Копировать файл базы на живую нельзя: VACUUM INTO даёт согласованный снимок.
	dbPath := filepath.Join(dir, "dockster.db")
	if err := e.db.SnapshotTo(dbPath); err != nil {
		return nil, nil, fmt.Errorf("снимок базы: %w", err)
	}
	dbSize := fileSize(dbPath)
	logLine(fmt.Sprintf("Снимок базы: %s", humanSize(dbSize)))

	projPath := filepath.Join(dir, "projects.tar.gz")
	pf, err := os.OpenFile(projPath, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, nil, err
	}
	if err := backup.PackDir(pf, e.cfg.SpacesDir()); err != nil {
		pf.Close()
		return nil, nil, fmt.Errorf("каталоги стеков: %w", err)
	}
	if err := pf.Close(); err != nil {
		return nil, nil, err
	}
	projSize := fileSize(projPath)
	logLine(fmt.Sprintf("Каталоги стеков: %s", humanSize(projSize)))

	entry := &backup.ConfigEntry{
		Database: backup.PathDatabase, DatabaseSize: dbSize,
		Projects: backup.PathProjects, ProjectsSize: projSize,
	}
	return entry, []backup.StagedFile{
		{Name: backup.PathDatabase, Path: dbPath},
		{Name: backup.PathProjects, Path: projPath},
	}, nil
}

// stageVolumes снимает тома стеков со всех узлов кластера.
func (e *Engine) stageVolumes(ctx context.Context, stage string,
	logLine composer.LogFunc) ([]backup.VolumeEntry, []backup.StagedFile, error) {

	stacks, err := e.db.ListStacks(0)
	if err != nil {
		return nil, nil, err
	}
	nodeList, err := e.db.ListNodes()
	if err != nil {
		return nil, nil, err
	}
	// Том принадлежит стеку — берём только те, у которых метка проекта совпадает
	// с проектом стека, живущего на этом узле. Чужие тома узла нас не касаются.
	projects := map[int64]map[string]bool{}
	for _, st := range stacks {
		if projects[st.NodeID] == nil {
			projects[st.NodeID] = map[string]bool{}
		}
		projects[st.NodeID][st.Project] = true
	}

	var entries []backup.VolumeEntry
	var files []backup.StagedFile
	for _, n := range nodeList {
		want := map[string]bool{}
		for p := range projects[n.ID] {
			want[p] = true
		}
		if n.Local {
			// Стеки мастера хранятся с привязкой 0 — это тот же локальный узел.
			for p := range projects[0] {
				want[p] = true
			}
		}
		if len(want) == 0 {
			continue
		}
		ex, err := e.cluster.Executor(n.ID)
		if err != nil {
			logLine(fmt.Sprintf("! Узел %s недоступен: %v", n.Name, err))
			continue
		}
		list, err := ex.Volumes(ctx)
		if err != nil {
			logLine(fmt.Sprintf("! Узел %s: не удалось получить тома: %v", n.Name, err))
			continue
		}
		sort.Slice(list, func(i, j int) bool { return list[i].Name < list[j].Name })

		for _, v := range list {
			if !want[v.Project] {
				continue
			}
			entry, file, err := e.stageVolume(ctx, ex, stage, n, v.Name, v.Project, logLine)
			if err != nil {
				return nil, nil, err
			}
			entries = append(entries, entry)
			files = append(files, file)
		}
	}
	if len(entries) == 0 {
		logLine("Именованных томов у стеков нет")
	} else {
		// Стеки при этом продолжают работать: снимок берётся «на живую», и база
		// внутри тома может оказаться в середине записи. Для баз данных надёжнее
		// отдельный дамп средствами самой базы.
		logLine("Тома сняты с работающих стеков — останавливать их бэкап не просит")
	}
	return entries, files, nil
}

// stageVolume выкачивает один том в файл: tar с узла сразу сжимается.
func (e *Engine) stageVolume(ctx context.Context, ex nodes.Executor, stage string,
	n *store.Node, name, project string, logLine composer.LogFunc) (backup.VolumeEntry,
	backup.StagedFile, error) {

	slug := n.Slug
	if slug == "" {
		slug = fmt.Sprintf("node-%d", n.ID)
	}
	inner := backup.VolumePath(slug, name)
	path := filepath.Join(stage, filepath.FromSlash(inner))
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return backup.VolumeEntry{}, backup.StagedFile{}, err
	}

	rc, err := ex.ExportVolume(ctx, name)
	if err != nil {
		return backup.VolumeEntry{}, backup.StagedFile{}, fmt.Errorf("чтение тома %s: %w", name, err)
	}
	err = writeGzip(path, rc)
	if cerr := rc.Close(); err == nil && cerr != nil {
		err = cerr
	}
	if err != nil {
		return backup.VolumeEntry{}, backup.StagedFile{}, fmt.Errorf("том %s: %w", name, err)
	}

	size := fileSize(path)
	logLine(fmt.Sprintf("→ том %s (%s, узел %s)", name, humanSize(size), n.Name))
	return backup.VolumeEntry{
			Node: slug, NodeID: n.ID, Name: name, Project: project,
			Path: inner, Size: size,
		},
		backup.StagedFile{Name: inner, Path: path}, nil
}

func writeGzip(path string, r io.Reader) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	gz := gzip.NewWriter(f)
	if _, err := io.Copy(gz, r); err != nil {
		gz.Close()
		f.Close()
		return err
	}
	if err := gz.Close(); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

// stackEntries описывает стеки на момент снятия копии.
func (e *Engine) stackEntries() []backup.StackEntry {
	stacks, err := e.db.ListStacks(0)
	if err != nil {
		return []backup.StackEntry{}
	}
	out := make([]backup.StackEntry, 0, len(stacks))
	for _, st := range stacks {
		node := st.NodeName
		if node == "" {
			node = "мастер"
		}
		out = append(out, backup.StackEntry{
			Space: st.SpaceSlug, Stack: st.Slug, Project: st.Project, Node: node,
		})
	}
	return out
}

func fileSize(path string) int64 {
	st, err := os.Stat(path)
	if err != nil {
		return 0
	}
	return st.Size()
}

// humanSize переводит байты в привычные единицы для лога и интерфейса.
func humanSize(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d Б", n)
	}
	div, exp := int64(unit), 0
	for v := n / unit; v >= unit && exp < 3; v /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %s", float64(n)/float64(div), [...]string{"КБ", "МБ", "ГБ", "ТБ"}[exp])
}
