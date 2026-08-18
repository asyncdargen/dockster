package main

import (
	"context"
	"embed"
	"errors"
	"flag"
	"io/fs"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/dargen/dockster/internal/api"
	"github.com/dargen/dockster/internal/config"
	"github.com/dargen/dockster/internal/core"
	"github.com/dargen/dockster/internal/dockerx"
	"github.com/dargen/dockster/internal/nodes"
	"github.com/dargen/dockster/internal/store"
)

// Собранный фронтенд вшивается в бинарь: одно приложение — один файл.
//
//go:embed all:webdist
var webdist embed.FS

func main() {
	logger := log.New(os.Stdout, "", log.LstdFlags)
	logger.Printf("Dockster %s — оркестратор docker compose", config.Version)

	// Служебные команды: обычный запуск идёт без аргументов и поднимает панель или агента.
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "recreate":
			runRecreate(os.Args[2:], logger)
		default:
			logger.Fatalf("неизвестная команда: %s", os.Args[1])
		}
		return
	}

	cfg := config.Load()

	docker, err := dockerx.New(cfg.DockerHost)
	if err != nil {
		logger.Fatalf("docker: %v", err)
	}
	defer docker.Close()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	pingCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	if err := docker.Ping(pingCtx); err != nil {
		cancel()
		logger.Fatalf("нет доступа к docker (%s): %v\nПроверьте, что сокет проброшен в контейнер.",
			cfg.DockerHost, err)
	}
	cancel()

	logger.Printf("роль: %s", cfg.Role)

	// Агенту не нужны ни база, ни веб-интерфейс: он только выполняет команды мастера.
	if cfg.IsAgent() {
		runAgent(ctx, cfg, docker, logger)
		return
	}

	db, err := store.Open(cfg.DBPath())
	if err != nil {
		logger.Fatalf("не удалось открыть базу данных: %v", err)
	}
	defer db.Close()

	if err := db.MigrateTokens(); err != nil {
		logger.Fatalf("миграция токенов: %v", err)
	}
	if err := db.MigrateNodes(); err != nil {
		logger.Fatalf("миграция узлов: %v", err)
	}
	if err := db.MigrateBackups(); err != nil {
		logger.Fatalf("миграция резервных копий: %v", err)
	}

	engine := core.NewEngine(cfg, db, docker, logger)
	if err := engine.Bootstrap(ctx); err != nil {
		logger.Fatalf("инициализация: %v", err)
	}
	if err := engine.Compose().CheckBinary(ctx); err != nil {
		logger.Printf("предупреждение: %v", err)
	}
	engine.StartAutoUpdate(ctx)
	engine.StartBackupScheduler(ctx)
	engine.Cluster().StartProbing(ctx)
	engine.StartNetworkSync(ctx)

	assets, err := fs.Sub(webdist, "webdist")
	if err != nil {
		logger.Printf("предупреждение: фронтенд недоступен: %v", err)
		assets = nil
	} else if _, err := fs.Stat(assets, "index.html"); err != nil {
		logger.Printf("предупреждение: index.html не найден в сборке — интерфейс будет недоступен")
	}

	// Адрес прослушивания задаётся в настройках; DOCKSTER_LISTEN остаётся значением
	// по умолчанию для первого запуска.
	listen := engine.ListenAddr()

	srv := &http.Server{
		Addr:              listen,
		Handler:           api.NewServer(engine, logger, assets).Handler(),
		ReadHeaderTimeout: 15 * time.Second,
		// Таймаут записи не ставим: SSE-потоки живут долго.
		IdleTimeout: 120 * time.Second,
	}

	go func() {
		logger.Printf("слушаем %s, данные в %s", listen, cfg.DataDir)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			logger.Fatalf("сервер остановлен: %v", err)
		}
	}()

	<-ctx.Done()
	logger.Println("завершение работы…")

	shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer shutdownCancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		logger.Printf("принудительная остановка: %v", err)
	}
}

// runRecreate пересоздаёт чужой контейнер на новом образе. Так Dockster обновляет сам
// себя: контейнер не может пересоздать себя изнутри, поэтому команду выполняет
// контейнер-помощник, запущенный из уже скачанного нового образа.
func runRecreate(args []string, logger *log.Logger) {
	fs := flag.NewFlagSet("recreate", flag.ExitOnError)
	container := fs.String("container", "", "идентификатор или имя контейнера")
	image := fs.String("image", "", "образ, на котором его поднять")
	delay := fs.Int("delay", 3, "пауза перед началом, секунды")
	if err := fs.Parse(args); err != nil {
		logger.Fatalf("аргументы: %v", err)
	}
	if *container == "" {
		logger.Fatalf("укажите --container")
	}

	cfg := config.Load()
	docker, err := dockerx.New(cfg.DockerHost)
	if err != nil {
		logger.Fatalf("docker: %v", err)
	}
	defer docker.Close()

	// Пауза даёт узлу ответить мастеру до того, как его контейнер исчезнет.
	nodes.WaitBeforeRecreate(time.Duration(*delay) * time.Second)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	if err := nodes.RecreateContainer(ctx, docker, *container, *image, func(line string) {
		logger.Println(line)
	}); err != nil {
		logger.Fatalf("обновление не удалось: %v", err)
	}
}

// runAgent поднимает узел-исполнитель: HTTP-интерфейс для мастера и ничего больше.
//
// Агент — это докер, cloudflared и WireGuard; ни базы, ни веб-интерфейса, ни
// фоновых задач. Вся остальная инфраструктура поднимается только в роли мастера,
// поэтому повышение узла до мастера — это дозапуск недостающего, а не переустановка.
func runAgent(ctx context.Context, cfg config.Config, docker *dockerx.Client, logger *log.Logger) {
	if cfg.AgentToken == "" {
		logger.Fatalf("в режиме агента обязателен DOCKSTER_AGENT_TOKEN — общий секрет с мастером")
	}
	for _, dir := range []string{cfg.DataDir, cfg.SpacesDir(), cfg.TunnelDir(), cfg.WireGuardDir()} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			logger.Fatalf("каталог %s: %v", dir, err)
		}
	}
	if cfg.RoleFromFile {
		logger.Printf("роль взята из %s", config.RolePath(cfg.DataDir))
	}
	// База у агента может лежать от прошлой жизни в роли мастера — она не открывается.
	if _, err := os.Stat(cfg.DBPath()); err == nil {
		logger.Printf("база %s оставлена как резерв: в роли агента она не используется", cfg.DBPath())
	}

	local := nodes.NewLocal(cfg, docker)
	if err := local.Compose().CheckBinary(ctx); err != nil {
		logger.Printf("предупреждение: %v", err)
	}

	srv := &http.Server{
		Addr:              cfg.Listen,
		Handler:           nodes.NewAgentServer(local, cfg.AgentToken, logger).Handler(),
		ReadHeaderTimeout: 15 * time.Second,
		IdleTimeout:       120 * time.Second,
	}
	go func() {
		logger.Printf("узел-исполнитель слушает %s, данные в %s", cfg.Listen, cfg.DataDir)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			logger.Fatalf("сервер остановлен: %v", err)
		}
	}()

	<-ctx.Done()
	logger.Println("завершение работы узла…")
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_ = srv.Shutdown(shutdownCtx)
}
