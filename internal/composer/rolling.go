package composer

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/dargen/dockster/internal/dockerx"
)

// RollingOptions управляет поведением поэтапной замены контейнеров.
type RollingOptions struct {
	// Timeout — сколько ждать готовности нового контейнера.
	Timeout time.Duration
	// Grace — пауза перед остановкой старого контейнера (дать проксирующему слою
	// подхватить новый адрес).
	Grace time.Duration
	// StopTimeout — сколько ждать корректной остановки старого контейнера.
	StopTimeout int
	// SkipPull — не тянуть образ (например, когда его только что уже подтянули).
	SkipPull bool
}

func DefaultRollingOptions() RollingOptions {
	return RollingOptions{Timeout: 120 * time.Second, Grace: 3 * time.Second, StopTimeout: 15}
}

// Rolling заменяет контейнеры сервиса без простоя: поднимает новый рядом со старым,
// дожидается готовности и только потом убирает старый.
//
// Схема (аналог docker-rollout):
//  1. compose pull <svc>
//  2. compose up -d --no-deps --scale <svc>=2N --no-recreate <svc>
//  3. ждём healthy/стабильного running у новых контейнеров
//  4. останавливаем и удаляем старые
//  5. compose up -d --no-deps --scale <svc>=N --no-recreate <svc> — нормализуем счётчик
//
// Для сервисов с проброшенными на хост портами или container_name схема неприменима:
// два контейнера одновременно не уживутся, поэтому вызывающий код должен откатиться
// на обычное пересоздание.
func (m *Manager) Rolling(ctx context.Context, docker *dockerx.Client, p *Project,
	svc ServiceInfo, opts RollingOptions, log LogFunc) error {

	if opts.Timeout <= 0 {
		opts.Timeout = 120 * time.Second
	}
	if opts.StopTimeout <= 0 {
		opts.StopTimeout = 15
	}
	logf := func(format string, args ...any) {
		if log != nil {
			log(fmt.Sprintf(format, args...))
		}
	}

	if !svc.RollingCapable {
		return fmt.Errorf("сервис %s не поддерживает rolling: %s", svc.Name, svc.RollingReason)
	}

	old, err := docker.ServiceContainers(ctx, p.Name, svc.Name, false)
	if err != nil {
		return fmt.Errorf("список контейнеров сервиса: %w", err)
	}

	if !opts.SkipPull {
		logf("→ Тянем образ сервиса %s", svc.Name)
		if err := m.Pull(ctx, p, log, []string{svc.Name}); err != nil {
			return err
		}
	}

	if len(old) == 0 {
		logf("→ Работающих контейнеров нет, просто запускаем %s", svc.Name)
		return m.Run(ctx, p, log, "up", "-d", "--no-deps", svc.Name)
	}

	replicas := len(old)
	oldIDs := map[string]bool{}
	for _, c := range old {
		oldIDs[c.ID] = true
	}

	logf("→ Поднимаем новые контейнеры рядом со старыми (%d → %d)", replicas, replicas*2)
	err = m.Run(ctx, p, log, "up", "-d", "--no-deps", "--no-recreate",
		"--scale", fmt.Sprintf("%s=%d", svc.Name, replicas*2), svc.Name)
	if err != nil {
		// Пытаемся вернуть исходное количество, чтобы не оставить мусор.
		m.scaleBack(ctx, p, svc.Name, replicas, log)
		return fmt.Errorf("не удалось поднять новый контейнер: %w", err)
	}

	fresh, err := m.newContainers(ctx, docker, p.Name, svc.Name, oldIDs)
	if err != nil || len(fresh) == 0 {
		m.scaleBack(ctx, p, svc.Name, replicas, log)
		return fmt.Errorf("новые контейнеры сервиса %s не появились", svc.Name)
	}

	logf("→ Ждём готовности: %s", strings.Join(names(fresh), ", "))
	if err := m.waitReady(ctx, docker, fresh, opts.Timeout, logf); err != nil {
		logf("✗ %v — откатываемся", err)
		for _, c := range fresh {
			_ = docker.RemoveContainer(ctx, c.ID, true, false)
		}
		m.scaleBack(ctx, p, svc.Name, replicas, log)
		return err
	}

	// Сначала выводим старые контейнеры из DNS сетей: пока они ещё отвечают,
	// новые запросы уже уходят только на свежий контейнер. Это и делает замену
	// незаметной — иначе часть соединений успевает попасть в останавливаемый контейнер.
	for _, c := range old {
		for _, n := range c.Networks {
			if err := docker.DisconnectNetwork(ctx, n, c.ID); err != nil {
				logf("  предупреждение: отключение %s от сети %s: %v", c.Name, n, err)
			}
		}
	}
	if len(old) > 0 {
		logf("→ Старые контейнеры выведены из DNS")
	}

	if opts.Grace > 0 {
		logf("→ Пауза %s: даём завершиться начатым запросам", opts.Grace)
		select {
		case <-time.After(opts.Grace):
		case <-ctx.Done():
			return ctx.Err()
		}
	}

	for _, c := range old {
		logf("→ Останавливаем старый контейнер %s", c.Name)
		if err := docker.StopContainer(ctx, c.ID, opts.StopTimeout); err != nil {
			logf("  предупреждение: остановка %s: %v", c.Name, err)
		}
		if err := docker.RemoveContainer(ctx, c.ID, true, false); err != nil {
			logf("  предупреждение: удаление %s: %v", c.Name, err)
		}
	}

	logf("→ Нормализуем количество реплик до %d", replicas)
	m.scaleBack(ctx, p, svc.Name, replicas, log)
	logf("✓ Сервис %s обновлён без простоя", svc.Name)
	return nil
}

func (m *Manager) scaleBack(ctx context.Context, p *Project, service string, replicas int, log LogFunc) {
	// Контекст мог быть уже отменён — используем отдельный с коротким сроком.
	c, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Minute)
	defer cancel()
	_ = m.Run(c, p, log, "up", "-d", "--no-deps", "--no-recreate",
		"--scale", fmt.Sprintf("%s=%d", service, replicas), service)
}

// newContainers ищет контейнеры сервиса, которых не было до масштабирования.
func (m *Manager) newContainers(ctx context.Context, docker *dockerx.Client,
	project, service string, oldIDs map[string]bool) ([]dockerx.Container, error) {

	deadline := time.Now().Add(20 * time.Second)
	for {
		list, err := docker.ServiceContainers(ctx, project, service, true)
		if err != nil {
			return nil, err
		}
		var fresh []dockerx.Container
		for _, c := range list {
			if !oldIDs[c.ID] {
				fresh = append(fresh, c)
			}
		}
		if len(fresh) > 0 {
			return fresh, nil
		}
		if time.Now().After(deadline) {
			return nil, fmt.Errorf("новые контейнеры не найдены")
		}
		select {
		case <-time.After(time.Second):
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

// waitReady дожидается healthy для контейнеров с healthcheck, иначе — устойчивого running.
func (m *Manager) waitReady(ctx context.Context, docker *dockerx.Client,
	list []dockerx.Container, timeout time.Duration, logf func(string, ...any)) error {

	deadline := time.Now().Add(timeout)
	// Для сервисов без healthcheck считаем готовым контейнер, продержавшийся running
	// дольше stableFor: так ловим падение сразу после старта.
	const stableFor = 5 * time.Second
	runningSince := map[string]time.Time{}

	for {
		allReady := true
		for _, c := range list {
			health, state, err := docker.HealthState(ctx, c.ID)
			if err != nil {
				return fmt.Errorf("контейнер %s исчез: %w", c.Name, err)
			}
			switch {
			case state == "exited" || state == "dead":
				return fmt.Errorf("контейнер %s завершился со статусом %s", c.Name, state)
			case health == "unhealthy":
				return fmt.Errorf("контейнер %s не прошёл healthcheck", c.Name)
			case health == "healthy":
				// готов
			case health == "starting":
				allReady = false
			case state == "running":
				if _, ok := runningSince[c.ID]; !ok {
					runningSince[c.ID] = time.Now()
				}
				if time.Since(runningSince[c.ID]) < stableFor {
					allReady = false
				}
			default:
				allReady = false
			}
		}
		if allReady {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("новые контейнеры не стали готовы за %s", timeout)
		}
		select {
		case <-time.After(2 * time.Second):
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

func names(list []dockerx.Container) []string {
	out := make([]string, 0, len(list))
	for _, c := range list {
		out = append(out, c.Name)
	}
	return out
}
