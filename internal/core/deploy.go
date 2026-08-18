package core

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/dargen/dockster/internal/composer"
	"github.com/dargen/dockster/internal/nodes"
	"github.com/dargen/dockster/internal/store"
)

// Действия над стеком.
const (
	ActionUp       = "up"
	ActionDown     = "down"
	ActionStop     = "stop"
	ActionStart    = "start"
	ActionRestart  = "restart"
	ActionRecreate = "recreate"
	ActionPull     = "pull"
	ActionUpdate   = "update"
	ActionRolling  = "rolling"
)

var knownActions = map[string]bool{
	ActionUp: true, ActionDown: true, ActionStop: true, ActionStart: true,
	ActionRestart: true, ActionRecreate: true, ActionPull: true,
	ActionUpdate: true, ActionRolling: true,
}

// DeployTopic — имя топика шины для конкретного деплоя.
func DeployTopic(id int64) string { return fmt.Sprintf("deploy:%d", id) }

// RunAction запускает операцию над стеком в фоне и возвращает id записи истории.
func (e *Engine) RunAction(stackID int64, action string, services []string, downVolumes bool) (int64, error) {
	if !knownActions[action] {
		return 0, ErrBadRequest("неизвестное действие: " + action)
	}
	st, err := e.db.GetStack(stackID)
	if err != nil {
		return 0, err
	}
	dep, err := e.db.CreateDeployment(stackID, action)
	if err != nil {
		return 0, err
	}

	go e.execute(dep.ID, st, action, func(ctx context.Context, logLine composer.LogFunc) error {
		return e.runAction(ctx, st, action, services, downVolumes, logLine)
	})
	return dep.ID, nil
}

// execute выполняет операцию, транслируя вывод в шину и историю.
func (e *Engine) execute(depID int64, st *store.Stack, action string,
	run func(context.Context, composer.LogFunc) error) {
	topic := DeployTopic(depID)
	var (
		mu  sync.Mutex
		buf strings.Builder
	)
	logLine := func(line string) {
		mu.Lock()
		buf.WriteString(line)
		buf.WriteByte('\n')
		mu.Unlock()
		e.bus.Publish(topic, Event{Type: "log", Data: map[string]string{"line": line}})
	}

	// Операции над одним проектом не должны пересекаться.
	unlock := e.compose.Lock(st.Project)
	defer unlock()

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
	defer cancel()

	started := time.Now()
	logLine(fmt.Sprintf("=== %s: стек «%s» (проект %s) ===", actionTitle(action), st.Name, st.Project))

	err := run(ctx, logLine)

	status := store.DeploySuccess
	errMsg := ""
	if err != nil {
		status = store.DeployFailed
		errMsg = err.Error()
		logLine("✗ Ошибка: " + errMsg)
	} else {
		logLine(fmt.Sprintf("✓ Готово за %s", time.Since(started).Round(time.Millisecond)))
	}

	mu.Lock()
	full := buf.String()
	mu.Unlock()

	if err := e.db.FinishDeployment(depID, status, full, errMsg); err != nil {
		e.log.Printf("сохранение истории деплоя: %v", err)
	}
	if status == store.DeploySuccess && action != ActionDown && action != ActionStop {
		_ = e.db.MarkDeployed(st.ID)
	}
	_ = e.db.TrimDeployments(st.ID, 50)

	e.bus.Publish(topic, Event{Type: "done", Data: map[string]any{
		"status": status, "error": errMsg, "duration_ms": time.Since(started).Milliseconds(),
	}})
	// Через минуту предыстория уже никому не нужна.
	time.AfterFunc(time.Minute, func() { e.bus.DropHistory(topic) })
}

func (e *Engine) runAction(ctx context.Context, st *store.Stack, action string,
	services []string, downVolumes bool, logLine composer.LogFunc) error {

	sp, err := e.db.GetSpace(st.SpaceID)
	if err != nil {
		return err
	}

	ex, nodeID, err := e.cluster.ExecutorForStack(st.ID)
	if err != nil {
		return err
	}
	if nodeID != 0 {
		if n, err := e.db.GetNode(nodeID); err == nil {
			logLine(fmt.Sprintf("→ Узел: %s (%s)", n.Name, n.Endpoint))
		}
	}

	var networks []string
	if sp.AttachNetworks {
		networks = sp.Networks
	}

	// Кластерные сети готовим до рендера: адрес их резолвера уезжает сервисам в `dns:`.
	var dns []string
	if action != ActionDown && action != ActionStop {
		dns = e.Networks().PrepareForDeploy(ctx, nodeID, networks, logLine)
	}
	compose, env, err := e.renderStackDNS(st, dns)
	if err != nil {
		return err
	}

	err = ex.Deploy(ctx, nodes.DeployRequest{
		SpaceSlug:      sp.Slug,
		StackSlug:      st.Slug,
		Project:        st.Project,
		Compose:        compose,
		Env:            env,
		Action:         action,
		Services:       services,
		Volumes:        downVolumes,
		Networks:       networks,
		RollingTimeout: e.db.Settings().RollingTimeout,
	}, func(line string) { logLine(line) })

	// Контейнеры сменили адреса — таблица имён кластера должна это застать.
	if err == nil && len(dns) > 0 {
		e.refreshDNSSoon()
	}
	return err
}

func actionTitle(action string) string {
	switch action {
	case ActionUp:
		return "Запуск"
	case ActionDown:
		return "Остановка и удаление"
	case ActionStop:
		return "Остановка"
	case ActionStart:
		return "Старт"
	case ActionRestart:
		return "Перезапуск"
	case ActionRecreate:
		return "Пересоздание"
	case ActionPull:
		return "Загрузка образов"
	case ActionUpdate:
		return "Обновление"
	case ActionRolling:
		return "Плавное обновление"
	}
	return action
}

// StartAutoUpdate раз в час обновляет стеки с включённым авто-обновлением.
func (e *Engine) StartAutoUpdate(ctx context.Context) {
	ticker := time.NewTicker(time.Hour)
	go func() {
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				stacks, err := e.db.AutoUpdateStacks()
				if err != nil {
					e.log.Printf("авто-обновление: %v", err)
					continue
				}
				for _, st := range stacks {
					e.log.Printf("авто-обновление стека %s", st.Project)
					if _, err := e.RunAction(st.ID, ActionRolling, nil, false); err != nil {
						e.log.Printf("авто-обновление %s: %v", st.Project, err)
					}
					time.Sleep(5 * time.Second)
				}
			}
		}
	}()
}
