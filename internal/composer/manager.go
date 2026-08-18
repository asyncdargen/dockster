package composer

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const (
	composeFileName = "docker-compose.yml"
	envFileName     = ".env"
)

// LogFunc принимает строки вывода операции.
type LogFunc func(line string)

// Project — подготовленный на диске compose-проект.
type Project struct {
	Name     string // имя compose-проекта
	Dir      string // рабочий каталог
	File     string // путь к docker-compose.yml
	EnvFile  string // путь к .env
	Services []ServiceInfo
}

// Manager выполняет операции docker compose.
type Manager struct {
	root       string // корень каталогов проектов
	binary     string // путь к docker
	mu         sync.Mutex
	projectMux map[string]*sync.Mutex // сериализация операций по проектам
}

func NewManager(root string) *Manager {
	return &Manager{root: root, binary: "docker", projectMux: map[string]*sync.Mutex{}}
}

// Lock сериализует операции над одним проектом: параллельный up/down ломает состояние.
func (m *Manager) Lock(project string) func() {
	m.mu.Lock()
	mux, ok := m.projectMux[project]
	if !ok {
		mux = &sync.Mutex{}
		m.projectMux[project] = mux
	}
	m.mu.Unlock()
	mux.Lock()
	return mux.Unlock
}

// Dir возвращает каталог проекта. Путь обязан совпадать с путём на хосте,
// иначе docker-демон не разрешит относительные bind-mount'ы.
func (m *Manager) Dir(spaceSlug, stackSlug string) string {
	return filepath.Join(m.root, spaceSlug, stackSlug)
}

// PrepareInput — всё, что нужно для материализации проекта на диске.
type PrepareInput struct {
	SpaceSlug      string
	StackSlug      string
	Project        string
	Compose        string
	Env            map[string]string
	Networks       []string
	AttachNetworks bool
	// DNS — адреса резолвера кластера для сервисов стека.
	DNS []string
}

// Prepare рендерит compose-файл и .env и раскладывает их по диску.
func (m *Manager) Prepare(in PrepareInput) (*Project, error) {
	dir := m.Dir(in.SpaceSlug, in.StackSlug)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, fmt.Errorf("создание каталога проекта: %w", err)
	}

	rendered, services, err := Render(in.Compose, RenderOptions{
		Project:        in.Project,
		StackSlug:      in.StackSlug,
		Networks:       in.Networks,
		AttachNetworks: in.AttachNetworks,
		EnvFile:        envFileName,
		DNS:            in.DNS,
	})
	if err != nil {
		return nil, err
	}

	composePath := filepath.Join(dir, composeFileName)
	envPath := filepath.Join(dir, envFileName)

	if err := writeFileAtomic(composePath, []byte(rendered), 0o644); err != nil {
		return nil, err
	}
	if err := writeFileAtomic(envPath, []byte(RenderEnv(in.Env)), 0o600); err != nil {
		return nil, err
	}

	return &Project{
		Name: in.Project, Dir: dir, File: composePath, EnvFile: envPath, Services: services,
	}, nil
}

// Materialize раскладывает по диску уже отрендеренный проект.
// Используется на узле-исполнителе: рендер живёт на мастере, узел получает готовые файлы.
func (m *Manager) Materialize(spaceSlug, stackSlug, project, composeYAML, envFile string) (*Project, error) {
	dir := filepath.Join(m.root, spaceSlug, stackSlug)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, fmt.Errorf("создание каталога проекта: %w", err)
	}
	composePath := filepath.Join(dir, composeFileName)
	envPath := filepath.Join(dir, envFileName)

	if err := writeFileAtomic(composePath, []byte(composeYAML), 0o644); err != nil {
		return nil, err
	}
	if envFile == "" {
		envFile = "# Переменные окружения пространства и стека\n"
	}
	if err := writeFileAtomic(envPath, []byte(envFile), 0o600); err != nil {
		return nil, err
	}

	// Сведения о сервисах нужны для rolling-обновления.
	_, services, err := Render(composeYAML, RenderOptions{StackSlug: stackSlug})
	if err != nil {
		return nil, err
	}
	return &Project{Name: project, Dir: dir, File: composePath, EnvFile: envPath, Services: services}, nil
}

// RenderPreview рендерит compose-файл без записи на диск.
func RenderPreview(in PrepareInput) (string, []ServiceInfo, error) {
	return Render(in.Compose, RenderOptions{
		Project:        in.Project,
		StackSlug:      in.StackSlug,
		Networks:       in.Networks,
		AttachNetworks: in.AttachNetworks,
		EnvFile:        envFileName,
		DNS:            in.DNS,
	})
}

// RenderEnv сериализует переменные в формат .env-файла.
func RenderEnv(env map[string]string) string {
	if len(env) == 0 {
		return "# Переменные окружения пространства и стека\n"
	}
	keys := make([]string, 0, len(env))
	for k := range env {
		keys = append(keys, k)
	}
	// Стабильный порядок, чтобы файл не «дрожал» между деплоями.
	sortStrings(keys)

	var sb strings.Builder
	sb.WriteString("# Файл сгенерирован Dockster, править вручную бессмысленно\n")
	for _, k := range keys {
		sb.WriteString(k)
		sb.WriteString("=")
		sb.WriteString(quoteEnvValue(env[k]))
		sb.WriteString("\n")
	}
	return sb.String()
}

func quoteEnvValue(v string) string {
	if v == "" {
		return ""
	}
	if !strings.ContainsAny(v, " \t\n\"'#$`\\") {
		return v
	}
	r := strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", `\n`)
	return `"` + r.Replace(v) + `"`
}

func sortStrings(s []string) {
	for i := 1; i < len(s); i++ {
		for j := i; j > 0 && s[j] < s[j-1]; j-- {
			s[j], s[j-1] = s[j-1], s[j]
		}
	}
}

func writeFileAtomic(path string, data []byte, perm os.FileMode) error {
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, perm); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// ---------------------------------------------------------------- запуск compose

// baseArgs — общие для всех вызовов аргументы docker compose.
func (p *Project) baseArgs() []string {
	return []string{"compose",
		"--project-name", p.Name,
		"--project-directory", p.Dir,
		"--file", p.File,
		"--env-file", p.EnvFile,
		"--ansi", "never",
	}
}

// Run выполняет команду docker compose, построчно отдавая вывод в log.
func (m *Manager) Run(ctx context.Context, p *Project, log LogFunc, args ...string) error {
	if log != nil {
		log("$ docker compose " + strings.Join(args, " "))
	}

	cmd := exec.CommandContext(ctx, m.binary, append(p.baseArgs(), args...)...)
	cmd.Dir = p.Dir
	cmd.Env = append(os.Environ(),
		"COMPOSE_PROJECT_NAME="+p.Name,
		"DOCKER_CLI_HINTS=false",
		// Интерактивный прогресс-бар в логе превращается в мусор.
		"COMPOSE_PROGRESS=plain",
		"BUILDKIT_PROGRESS=plain",
	)

	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return err
	}

	if err := cmd.Start(); err != nil {
		return err
	}

	var wg sync.WaitGroup
	wg.Add(2)
	scan := func(r io.Reader) {
		defer wg.Done()
		sc := bufio.NewScanner(r)
		sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
		for sc.Scan() {
			line := strings.TrimRight(sc.Text(), "\r")
			if line == "" {
				continue
			}
			if log != nil {
				log(line)
			}
		}
	}
	go scan(stdout)
	go scan(stderr)
	wg.Wait()

	if err := cmd.Wait(); err != nil {
		if ctx.Err() != nil {
			return fmt.Errorf("операция прервана: %w", ctx.Err())
		}
		return fmt.Errorf("docker compose завершился с ошибкой: %w", err)
	}
	return nil
}

// Version возвращает версию docker compose.
func (m *Manager) Version(ctx context.Context) string {
	out, err := exec.CommandContext(ctx, m.binary, "compose", "version", "--short").Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// Config валидирует итоговый файл силами самого compose.
func (m *Manager) Config(ctx context.Context, p *Project) (string, error) {
	cmd := exec.CommandContext(ctx, m.binary, append(p.baseArgs(), "config")...)
	cmd.Dir = p.Dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("%s", strings.TrimSpace(string(out)))
	}
	return string(out), nil
}

// Up поднимает стек.
func (m *Manager) Up(ctx context.Context, p *Project, log LogFunc, services []string, forceRecreate bool) error {
	args := []string{"up", "-d", "--remove-orphans"}
	if forceRecreate {
		args = append(args, "--force-recreate")
	}
	args = append(args, services...)
	return m.Run(ctx, p, log, args...)
}

func (m *Manager) Down(ctx context.Context, p *Project, log LogFunc, volumes bool) error {
	args := []string{"down", "--remove-orphans"}
	if volumes {
		args = append(args, "--volumes")
	}
	return m.Run(ctx, p, log, args...)
}

func (m *Manager) Stop(ctx context.Context, p *Project, log LogFunc, services []string) error {
	return m.Run(ctx, p, log, append([]string{"stop"}, services...)...)
}

func (m *Manager) Start(ctx context.Context, p *Project, log LogFunc, services []string) error {
	return m.Run(ctx, p, log, append([]string{"start"}, services...)...)
}

func (m *Manager) Restart(ctx context.Context, p *Project, log LogFunc, services []string) error {
	return m.Run(ctx, p, log, append([]string{"restart"}, services...)...)
}

func (m *Manager) Pull(ctx context.Context, p *Project, log LogFunc, services []string) error {
	args := []string{"pull", "--ignore-buildable"}
	args = append(args, services...)
	return m.Run(ctx, p, log, args...)
}

// RemoveProjectDir удаляет каталог проекта с диска.
func (m *Manager) RemoveProjectDir(spaceSlug, stackSlug string) error {
	dir := m.Dir(spaceSlug, stackSlug)
	if dir == "" || dir == "/" || !strings.HasPrefix(dir, m.root) {
		return fmt.Errorf("подозрительный путь: %s", dir)
	}
	return os.RemoveAll(dir)
}

// RemoveSpaceDir удаляет каталог пространства целиком.
func (m *Manager) RemoveSpaceDir(spaceSlug string) error {
	dir := filepath.Join(m.root, spaceSlug)
	if !strings.HasPrefix(dir, m.root) || dir == m.root {
		return fmt.Errorf("подозрительный путь: %s", dir)
	}
	return os.RemoveAll(dir)
}

// CheckBinary проверяет наличие docker compose.
func (m *Manager) CheckBinary(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if err := exec.CommandContext(ctx, m.binary, "compose", "version").Run(); err != nil {
		return fmt.Errorf("docker compose недоступен: %w", err)
	}
	return nil
}
