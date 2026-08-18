package nodes

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/dargen/dockster/internal/dockerx"
)

// Обновление самого Dockster на узле.
//
// Контейнер не может пересоздать сам себя: как только его удалят, некому будет создать
// новый. Поэтому работу делает контейнер-помощник, запущенный из уже скачанного нового
// образа, — он и есть тот самый бинарь, только с командой `recreate`. Помощник снимает
// с узла inspect, поднимает контейнер заново с тем же описанием и новым образом,
// а при неудаче возвращает прежний образ, чтобы узел не остался без агента.

// UpdaterContainer — имя контейнера-помощника. Оно постоянное: прошлый экземпляр
// удаляется перед новым запуском, а его логи остаются доступными до следующего раза.
const UpdaterContainer = "dockster-updater"

// dockerSocket — путь к сокету внутри контейнера; на хосте он может лежать иначе,
// поэтому источник берётся из монтирований обновляемого контейнера.
const dockerSocket = "/var/run/docker.sock"

// UpdateSpec — что обновлять. Пустой образ означает «тот же, что сейчас у контейнера».
type UpdateSpec struct {
	Image string `json:"image"`
	// Force пересоздаёт контейнер, даже если образ не изменился.
	Force bool `json:"force"`
}

// UpdateResult — что получилось. Started = true означает, что помощник запущен и узел
// вот-вот перезапустится; отвечать после этого он какое-то время не будет.
type UpdateResult struct {
	Started   bool     `json:"started"`
	Image     string   `json:"image"`
	Container string   `json:"container"`
	Message   string   `json:"message"`
	Log       []string `json:"log"`
}

// SelfUpdate тянет свежий образ и поручает помощнику пересоздать контейнер узла.
func (l *Local) SelfUpdate(ctx context.Context, spec UpdateSpec) (*UpdateResult, error) {
	insp, err := l.SelfContainer(ctx)
	if err != nil {
		return nil, err
	}
	image := strings.TrimSpace(spec.Image)
	if image == "" {
		image = insp.Config.Image
	}
	if image == "" {
		return nil, fmt.Errorf("не удалось определить образ узла")
	}

	res := &UpdateResult{Image: image, Container: insp.Name, Log: []string{}}
	res.Log = append(res.Log, "Загружаем образ "+image)
	if err := l.docker.PullImageWait(ctx, image, func(line string) {
		// В логе достаточно вех: построчный прогресс слоёв здесь только мешает.
		if strings.HasPrefix(line, "Status:") || strings.Contains(line, "Downloaded newer") {
			res.Log = append(res.Log, line)
		}
	}); err != nil {
		return nil, fmt.Errorf("не удалось загрузить %s: %w", image, err)
	}

	fresh, err := l.docker.ImageID(ctx, image)
	if err != nil {
		return nil, fmt.Errorf("образ %s не найден после загрузки: %w", image, err)
	}
	if fresh == insp.Image && !spec.Force {
		res.Message = "узел уже работает на последнем образе"
		res.Log = append(res.Log, res.Message)
		return res, nil
	}

	// Помощнику нужен тот же доступ к докеру, что и узлу: сокет с хоста или адрес демона.
	var binds, env []string
	if host := strings.TrimSpace(l.cfg.DockerHost); host != "" && !strings.HasPrefix(host, "unix://") {
		env = append(env, "DOCKER_HOST="+host)
	} else {
		socket := dockerSocket
		for _, m := range insp.Mounts {
			if m.Destination == dockerSocket && m.Source != "" {
				socket = m.Source
			}
		}
		binds = append(binds, socket+":"+dockerSocket)
	}

	if err := l.removeContainerByName(ctx, UpdaterContainer); err != nil {
		return nil, fmt.Errorf("не удалось убрать прошлый %s: %w", UpdaterContainer, err)
	}
	id, err := l.docker.CreateContainer(ctx, dockerx.ContainerSpec{
		Name:       UpdaterContainer,
		Image:      image,
		Entrypoint: []string{"/usr/local/bin/dockster"},
		Cmd: []string{"recreate", "--container", insp.ID, "--image", image,
			"--delay", "3"},
		Binds:   binds,
		Env:     env,
		Restart: "no",
		Labels:  map[string]string{"dockster.component": "updater"},
	})
	if err != nil {
		return nil, fmt.Errorf("создание контейнера обновления: %w", err)
	}
	if err := l.docker.StartContainer(ctx, id); err != nil {
		return nil, fmt.Errorf("запуск контейнера обновления: %w", err)
	}

	res.Started = true
	res.Message = "узел перезапускается на новом образе"
	res.Log = append(res.Log, "Помощник запущен: "+UpdaterContainer,
		"Контейнер "+insp.Name+" будет пересоздан через несколько секунд")
	return res, nil
}

// RecreateContainer поднимает контейнер заново с тем же описанием и новым образом.
// Выполняется в контейнере-помощнике: обновляемый контейнер к этому моменту исчезнет.
func RecreateContainer(ctx context.Context, docker *dockerx.Client, target, image string, log func(string)) error {
	logf := func(format string, a ...any) {
		if log != nil {
			log(fmt.Sprintf(format, a...))
		}
	}
	raw, err := docker.InspectRaw(ctx, target)
	if err != nil {
		return fmt.Errorf("контейнер %s не найден: %w", target, err)
	}
	name := strings.TrimPrefix(stringField(raw, "Name"), "/")
	oldImage := stringField(raw, "Image")
	if strings.TrimSpace(image) == "" {
		image = oldImage
	}
	logf("Пересоздаём %s: %s → %s", name, oldImage, image)

	body := createBodyFrom(raw, image)

	if err := docker.StopContainer(ctx, target, 20); err != nil {
		logf("остановка: %v", err)
	}
	if err := docker.RemoveContainer(ctx, target, true, false); err != nil {
		return fmt.Errorf("удаление контейнера: %w", err)
	}

	id, err := docker.CreateRaw(ctx, name, body)
	if err != nil {
		// Новый образ не подошёл — возвращаем узел на прежний, иначе он останется
		// вообще без контейнера.
		logf("не удалось создать контейнер на новом образе: %v", err)
		logf("возвращаем прежний образ %s", oldImage)
		body["Image"] = oldImage
		id, err = docker.CreateRaw(ctx, name, body)
		if err != nil {
			return fmt.Errorf("контейнер не создан ни на новом, ни на прежнем образе: %w", err)
		}
	}
	if err := docker.StartContainer(ctx, id); err != nil {
		return fmt.Errorf("запуск контейнера: %w", err)
	}
	logf("Готово: %s запущен", name)
	return nil
}

// createBodyFrom превращает inspect в тело запроса на создание контейнера.
func createBodyFrom(raw map[string]any, image string) map[string]any {
	body := map[string]any{}
	if cfg, ok := raw["Config"].(map[string]any); ok {
		for k, v := range cfg {
			body[k] = v
		}
	}
	// Hostname по умолчанию равен идентификатору контейнера, а Dockster ищет себя
	// именно по нему: унаследованное имя указывало бы на удалённый контейнер.
	delete(body, "Hostname")
	body["Image"] = image
	if hc, ok := raw["HostConfig"].(map[string]any); ok {
		body["HostConfig"] = hc
	}
	if endpoints := endpointsFrom(raw); len(endpoints) > 0 {
		body["NetworkingConfig"] = map[string]any{"EndpointsConfig": endpoints}
	}
	return body
}

// endpointsFrom оставляет от сетей только то, что имеет смысл при создании:
// адреса и идентификаторы выдаст сам демон.
func endpointsFrom(raw map[string]any) map[string]any {
	mode := ""
	if hc, ok := raw["HostConfig"].(map[string]any); ok {
		mode = stringField(hc, "NetworkMode")
	}
	if mode == "host" || mode == "none" || strings.HasPrefix(mode, "container:") {
		return nil
	}
	settings, ok := raw["NetworkSettings"].(map[string]any)
	if !ok {
		return nil
	}
	nets, ok := settings["Networks"].(map[string]any)
	if !ok {
		return nil
	}
	id := stringField(raw, "Id")
	short := id
	if len(short) > 12 {
		short = short[:12]
	}

	out := map[string]any{}
	for name, v := range nets {
		conf := map[string]any{}
		if cur, ok := v.(map[string]any); ok {
			if aliases, ok := cur["Aliases"].([]any); ok {
				kept := []any{}
				for _, a := range aliases {
					// Короткий идентификатор контейнера docker подставляет сам,
					// и от удалённого контейнера он бы только мешал.
					if s, ok := a.(string); ok && s != short && s != id {
						kept = append(kept, s)
					}
				}
				if len(kept) > 0 {
					conf["Aliases"] = kept
				}
			}
			if ipam, ok := cur["IPAMConfig"].(map[string]any); ok && len(ipam) > 0 {
				conf["IPAMConfig"] = ipam
			}
		}
		out[name] = conf
	}
	return out
}

func stringField(m map[string]any, key string) string {
	if v, ok := m[key].(string); ok {
		return v
	}
	return ""
}

// WaitBeforeRecreate даёт узлу договорить с мастером: ответ на запрос обновления
// должен уйти раньше, чем контейнер исчезнет.
func WaitBeforeRecreate(d time.Duration) {
	if d > 0 {
		time.Sleep(d)
	}
}
