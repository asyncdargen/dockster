package core

import (
	"context"
	"fmt"
	"sort"
	"time"

	"github.com/dargen/dockster/internal/composer"
	"github.com/dargen/dockster/internal/nodes"
	"github.com/dargen/dockster/internal/store"
)

// ActionMigrate — перенос стека на другой узел вместе с данными томов.
const ActionMigrate = "migrate"

// RunMigration запускает перенос в фоне и возвращает id записи истории.
func (e *Engine) RunMigration(stackID, targetNodeID int64) (int64, error) {
	st, err := e.db.GetStack(stackID)
	if err != nil {
		return 0, err
	}
	if st.NodeID == targetNodeID {
		return 0, ErrBadRequest("стек уже работает на этом узле")
	}
	// Узел должен существовать: 0 — это мастер, он есть всегда.
	if targetNodeID != 0 {
		if _, err := e.db.GetNode(targetNodeID); err != nil {
			return 0, ErrBadRequest("целевой узел не найден")
		}
	}
	dep, err := e.db.CreateDeployment(stackID, ActionMigrate)
	if err != nil {
		return 0, err
	}
	go e.execute(dep.ID, st, ActionMigrate, func(ctx context.Context, logLine composer.LogFunc) error {
		return e.runMigration(ctx, st, targetNodeID, logLine)
	})
	return dep.ID, nil
}

// ---------------------------------------------------------------- массовый перенос

// MigrationStep — один стек в плане массового переноса.
type MigrationStep struct {
	StackID      int64    `json:"stack_id"`
	StackName    string   `json:"stack_name"`
	SpaceName    string   `json:"space_name"`
	FromNodeID   int64    `json:"from_node_id"`
	FromNode     string   `json:"from_node"`
	DependsOn    []string `json:"depends_on"`
	InternalDeps bool     `json:"internal_deps"`
	Order        int      `json:"order"`
	DeploymentID int64    `json:"deployment_id,omitempty"`
}

// MigrationPlan — что и в каком порядке поедет на целевой узел.
type MigrationPlan struct {
	TargetNodeID int64           `json:"target_node_id"`
	TargetNode   string          `json:"target_node"`
	Steps        []MigrationStep `json:"steps"`
	Skipped      []string        `json:"skipped"`
	Warnings     []string        `json:"warnings"`
}

// PlanMigration строит порядок переноса: стеки, от которых зависят другие, едут первыми.
//
// Зависимости внутри одного стека соблюдает docker compose (depends_on), между
// стеками — Dockster: он видит, что стек ходит к соседу по его сетевому имени.
func (e *Engine) PlanMigration(stackIDs []int64, targetNodeID int64) (*MigrationPlan, error) {
	if len(stackIDs) == 0 {
		return nil, ErrBadRequest("не выбрано ни одного стека")
	}
	if targetNodeID != 0 {
		if _, err := e.db.GetNode(targetNodeID); err != nil {
			return nil, ErrBadRequest("целевой узел не найден")
		}
	}
	plan := &MigrationPlan{
		TargetNodeID: targetNodeID,
		TargetNode:   e.nodeTitle(targetNodeID),
		Steps:        []MigrationStep{},
		Skipped:      []string{},
		Warnings:     []string{},
	}

	seen := map[int64]bool{}
	var stacks []*store.Stack
	for _, id := range stackIDs {
		if seen[id] {
			continue
		}
		seen[id] = true
		st, err := e.db.GetStack(id)
		if err != nil {
			return nil, ErrBadRequest(fmt.Sprintf("стек %d не найден", id))
		}
		if st.NodeID == targetNodeID {
			plan.Skipped = append(plan.Skipped, st.Name+" — уже на этом узле")
			continue
		}
		stacks = append(stacks, st)
	}
	if len(stacks) == 0 {
		return plan, nil
	}

	ordered, deps, warnings := orderStacks(stacks)
	plan.Warnings = append(plan.Warnings, warnings...)

	byID := map[int64]*store.Stack{}
	for _, st := range stacks {
		byID[st.ID] = st
	}
	for i, st := range ordered {
		var names []string
		for _, d := range deps[st.ID] {
			if other, ok := byID[d]; ok {
				names = append(names, other.Name)
			}
		}
		sort.Strings(names)
		plan.Steps = append(plan.Steps, MigrationStep{
			StackID: st.ID, StackName: st.Name, SpaceName: st.SpaceName,
			FromNodeID: st.NodeID, FromNode: e.nodeTitle(st.NodeID),
			DependsOn: names, InternalDeps: hasInternalDeps(st), Order: i + 1,
		})
	}
	return plan, nil
}

// RunBulkMigration переносит несколько стеков подряд, соблюдая порядок зависимостей.
// Каждый стек получает свою запись истории — лог смотрится как обычный деплой.
func (e *Engine) RunBulkMigration(stackIDs []int64, targetNodeID int64) (*MigrationPlan, error) {
	plan, err := e.PlanMigration(stackIDs, targetNodeID)
	if err != nil {
		return nil, err
	}
	if len(plan.Steps) == 0 {
		return plan, nil
	}
	// Целевой узел должен отвечать: иначе первый же стек ляжет, а остальные не поедут.
	dst, err := e.cluster.Executor(targetNodeID)
	if err != nil {
		return nil, ErrBadRequest("целевой узел недоступен: " + err.Error())
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	_, perr := dst.Info(ctx)
	cancel()
	if perr != nil {
		return nil, ErrBadRequest("целевой узел не отвечает: " + perr.Error())
	}

	type job struct {
		st    *store.Stack
		depID int64
	}
	var jobs []job
	for i := range plan.Steps {
		st, err := e.db.GetStack(plan.Steps[i].StackID)
		if err != nil {
			return nil, err
		}
		dep, err := e.db.CreateDeployment(st.ID, ActionMigrate)
		if err != nil {
			return nil, err
		}
		plan.Steps[i].DeploymentID = dep.ID
		jobs = append(jobs, job{st: st, depID: dep.ID})
	}

	total := len(jobs)
	go func() {
		for i, j := range jobs {
			st, depID, n := j.st, j.depID, i+1
			e.execute(depID, st, ActionMigrate, func(ctx context.Context, logLine composer.LogFunc) error {
				logLine(fmt.Sprintf("Массовый перенос: шаг %d из %d", n, total))
				return e.runMigration(ctx, st, targetNodeID, logLine)
			})
		}
	}()
	return plan, nil
}

// deployTo выполняет действие над стеком на конкретном узле, минуя привязку из БД:
// при переносе стек успевает побывать на обоих узлах.
func (e *Engine) deployTo(ctx context.Context, ex nodes.Executor, sp *store.Space,
	st *store.Stack, action string, logLine composer.LogFunc) error {

	var networks []string
	if sp.AttachNetworks {
		networks = sp.Networks
	}
	// Стек уже привязан к тому узлу, на котором поднимается, — по этой привязке
	// и готовим кластерные сети с их резолвером.
	var dns []string
	if action != ActionDown && action != ActionStop {
		dns = e.Networks().PrepareForDeploy(ctx, st.NodeID, networks, logLine)
	}
	compose, env, err := e.renderStackDNS(st, dns)
	if err != nil {
		return err
	}
	return ex.Deploy(ctx, nodes.DeployRequest{
		SpaceSlug:      sp.Slug,
		StackSlug:      st.Slug,
		Project:        st.Project,
		Compose:        compose,
		Env:            env,
		Action:         action,
		Networks:       networks,
		RollingTimeout: e.db.Settings().RollingTimeout,
	}, func(line string) { logLine(line) })
}

func (e *Engine) nodeTitle(id int64) string {
	if n, err := e.db.GetNode(id); err == nil {
		return n.Name
	}
	if id == 0 {
		return "мастер"
	}
	return fmt.Sprintf("узел %d", id)
}

// runMigration переносит стек: гасит на источнике, копирует тома, поднимает на цели.
// Тома на исходном узле остаются нетронутыми — это единственная страховка на случай,
// если после переноса что-то пойдёт не так.
func (e *Engine) runMigration(ctx context.Context, st *store.Stack, targetID int64,
	logLine composer.LogFunc) error {

	srcID := st.NodeID
	sp, err := e.db.GetSpace(st.SpaceID)
	if err != nil {
		return err
	}
	src, err := e.cluster.Executor(srcID)
	if err != nil {
		return fmt.Errorf("исходный узел недоступен: %w", err)
	}
	dst, err := e.cluster.Executor(targetID)
	if err != nil {
		return fmt.Errorf("целевой узел недоступен: %w", err)
	}
	if _, err := dst.Info(ctx); err != nil {
		return fmt.Errorf("целевой узел не отвечает: %w", err)
	}
	logLine(fmt.Sprintf("Перенос «%s»: %s → %s", st.Name, e.nodeTitle(srcID), e.nodeTitle(targetID)))

	// 1. Какие тома принадлежат проекту — по метке docker compose.
	var volumes []string
	if list, err := src.Volumes(ctx); err == nil {
		for _, v := range list {
			if v.Project == st.Project {
				volumes = append(volumes, v.Name)
			}
		}
	} else {
		logLine("! Не удалось получить список томов: " + err.Error())
	}
	if len(volumes) == 0 {
		logLine("Именованных томов у стека нет — переносим только конфигурацию")
	} else {
		logLine(fmt.Sprintf("Томов к переносу: %d", len(volumes)))
	}

	// 2. Гасим на источнике: копировать данные из-под работающей записи нельзя.
	logLine("Останавливаем стек на исходном узле…")
	if err := e.deployTo(ctx, src, sp, st, ActionDown, logLine); err != nil {
		return fmt.Errorf("остановка на исходном узле: %w", err)
	}

	// 3. Данные.
	for _, name := range volumes {
		logLine("→ том " + name)
		rc, err := src.ExportVolume(ctx, name)
		if err != nil {
			return e.rollbackMigration(ctx, src, sp, st, srcID, logLine,
				fmt.Errorf("чтение тома %s: %w", name, err))
		}
		err = dst.ImportVolume(ctx, name, rc)
		cerr := rc.Close()
		if err == nil && cerr != nil {
			err = cerr
		}
		if err != nil {
			return e.rollbackMigration(ctx, src, sp, st, srcID, logLine,
				fmt.Errorf("перенос тома %s: %w", name, err))
		}
	}

	// 4. Переключаем привязку и поднимаем на цели.
	st.NodeID = targetID
	if err := e.db.UpdateStack(st); err != nil {
		return e.rollbackMigration(ctx, src, sp, st, srcID, logLine,
			fmt.Errorf("смена узла стека: %w", err))
	}
	logLine("Запускаем стек на целевом узле…")
	if err := e.deployTo(ctx, dst, sp, st, ActionUp, logLine); err != nil {
		return e.rollbackMigration(ctx, src, sp, st, srcID, logLine,
			fmt.Errorf("запуск на целевом узле: %w", err))
	}

	// 5. На источнике убираем только файлы проекта: тома остаются копией данных.
	if err := src.RemoveProject(ctx, sp.Slug, st.Slug); err != nil {
		logLine("! Не удалось убрать файлы проекта на исходном узле: " + err.Error())
	}
	if len(volumes) > 0 {
		logLine("Тома на исходном узле оставлены как резервная копия — удалите их вручную, когда убедитесь, что всё работает")
	}

	// 6. Публикация. Домен стека обслуживает туннель того узла, где стек работает,
	// поэтому после переезда нужно перецепить CNAME и пересобрать ingress.
	e.tunnel.AfterStackMoved(ctx, st.ID, logLine)

	logLine("✓ Стек перенесён на " + e.nodeTitle(targetID))
	return nil
}

// rollbackMigration возвращает стек на исходный узел и поднимает его обратно.
func (e *Engine) rollbackMigration(ctx context.Context, src nodes.Executor, sp *store.Space,
	st *store.Stack, srcID int64, logLine composer.LogFunc, cause error) error {

	logLine("! " + cause.Error())
	logLine("Откатываем перенос…")
	st.NodeID = srcID
	if err := e.db.UpdateStack(st); err != nil {
		logLine("! Не удалось вернуть привязку узла: " + err.Error())
	}
	if err := e.deployTo(ctx, src, sp, st, ActionUp, logLine); err != nil {
		logLine("! Не удалось поднять стек обратно: " + err.Error())
		return fmt.Errorf("%w; стек остался остановленным на узле %s", cause, e.nodeTitle(srcID))
	}
	// Публикация тоже возвращается: DNS мог успеть указать на целевой узел.
	e.tunnel.AfterStackMoved(ctx, st.ID, logLine)
	logLine("✓ Стек возвращён на " + e.nodeTitle(srcID))
	return cause
}
