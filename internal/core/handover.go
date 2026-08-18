package core

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/dargen/dockster/internal/config"
	"github.com/dargen/dockster/internal/nodes"
	"github.com/dargen/dockster/internal/store"
)

// Мастер и агент — один и тот же бинарь; отличается только роль. Поэтому «перенос
// мастера» сводится к трём вещам: скопировать состояние, поменять роли местами
// и перецепить публикацию панели на новую машину.

// HandoverTopic — топик шины с логом переноса.
const HandoverTopic = "handover"

// handoverMarker — ключ в настройках, по которому новый мастер понимает, что он
// только что повышен и должен досоздать у себя недостающую инфраструктуру.
const handoverMarker = "handover_pending"

// HandoverInput — параметры переноса роли мастера.
type HandoverInput struct {
	TargetNodeID int64 `json:"target_node_id"`
	// MasterEndpoint — адрес, по которому новый мастер будет обращаться к бывшему,
	// когда тот станет агентом. Например http://1.2.3.4:8090.
	MasterEndpoint string `json:"master_endpoint"`
	// AgentToken — секрет бывшего мастера в роли агента; пусто — сгенерируем сами.
	AgentToken string `json:"agent_token"`
	// StopStacks гасит стеки бывшего мастера перед переездом роли.
	// По умолчанию они продолжают работать — роль переезжает, стеки остаются.
	StopStacks bool `json:"stop_stacks"`
}

// HandoverState — что происходит с переносом прямо сейчас.
type HandoverState struct {
	Running    bool       `json:"running"`
	TargetID   int64      `json:"target_node_id"`
	TargetName string     `json:"target_node"`
	TargetURL  string     `json:"target_url"`
	StartedAt  *time.Time `json:"started_at"`
	FinishedAt *time.Time `json:"finished_at"`
	Error      string     `json:"error,omitempty"`
	Log        []string   `json:"log"`
}

type handover struct {
	mu    sync.Mutex
	state HandoverState
}

// HandoverState отдаёт текущее состояние переноса.
func (e *Engine) HandoverState() HandoverState {
	e.handover.mu.Lock()
	defer e.handover.mu.Unlock()
	st := e.handover.state
	st.Log = append([]string(nil), st.Log...)
	return st
}

func (e *Engine) handoverLog(line string) {
	e.handover.mu.Lock()
	e.handover.state.Log = append(e.handover.state.Log, line)
	e.handover.mu.Unlock()
	e.log.Printf("перенос мастера: %s", line)
	e.bus.Publish(HandoverTopic, Event{Type: "log", Data: map[string]string{"line": line}})
}

// StartHandover запускает перенос роли мастера в фоне; лог идёт в шину.
func (e *Engine) StartHandover(in HandoverInput) error {
	e.handover.mu.Lock()
	if e.handover.state.Running {
		e.handover.mu.Unlock()
		return ErrBadRequest("перенос мастера уже идёт")
	}
	target, err := e.db.GetNode(in.TargetNodeID)
	if err != nil {
		e.handover.mu.Unlock()
		return ErrBadRequest("целевой узел не найден")
	}
	if target.Local {
		e.handover.mu.Unlock()
		return ErrBadRequest("этот узел и так мастер")
	}
	if strings.TrimSpace(target.Endpoint) == "" || strings.TrimSpace(target.Token) == "" {
		e.handover.mu.Unlock()
		return ErrBadRequest("у целевого узла должны быть адрес и токен")
	}
	endpoint := normalizeURL(in.MasterEndpoint)
	if endpoint == "" {
		e.handover.mu.Unlock()
		return ErrBadRequest("укажите адрес, по которому новый мастер будет обращаться к этой машине")
	}
	in.MasterEndpoint = endpoint
	if strings.TrimSpace(in.AgentToken) == "" {
		in.AgentToken = randomToken()
	}

	now := time.Now()
	e.handover.state = HandoverState{
		Running: true, TargetID: target.ID, TargetName: target.Name,
		TargetURL: target.Endpoint, StartedAt: &now, Log: []string{},
	}
	e.handover.mu.Unlock()
	e.bus.DropHistory(HandoverTopic)

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
		defer cancel()
		err := e.runHandover(ctx, in, target)

		finished := time.Now()
		e.handover.mu.Lock()
		e.handover.state.Running = false
		e.handover.state.FinishedAt = &finished
		if err != nil {
			e.handover.state.Error = err.Error()
		}
		e.handover.mu.Unlock()

		if err != nil {
			e.handoverLog("✗ " + err.Error())
		}
		e.bus.Publish(HandoverTopic, Event{Type: "done", Data: map[string]any{
			"error": errText(err), "target_url": target.Endpoint,
		}})
	}()
	return nil
}

func errText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

// runHandover выполняет перенос. Порядок выбран так, чтобы в любой момент до
// последнего шага можно было остановиться, не потеряв работающий мастер.
func (e *Engine) runHandover(ctx context.Context, in HandoverInput, target *store.Node) error {
	log := e.handoverLog
	old, err := e.db.LocalNode()
	if err != nil {
		return fmt.Errorf("локальный узел: %w", err)
	}
	log(fmt.Sprintf("Перенос роли мастера: %s → %s", old.Name, target.Name))

	ex, err := e.cluster.Executor(target.ID)
	if err != nil {
		return fmt.Errorf("целевой узел недоступен: %w", err)
	}

	// 1. Целевой узел должен быть на связи и уметь перезапускать себя сам.
	info, err := ex.Info(ctx)
	if err != nil {
		return fmt.Errorf("целевой узел не отвечает: %w", err)
	}
	log(fmt.Sprintf("Целевой узел на связи: Dockster %s, docker %s", info.Version, info.DockerVersion))
	role, err := ex.NodeRole(ctx)
	if err != nil {
		return fmt.Errorf("не удалось узнать состояние целевого узла: %w", err)
	}
	if !role.CanSwitch {
		return fmt.Errorf("целевой узел запущен не в контейнере — сменить роль автоматически нельзя")
	}
	if info.DataDir != "" && info.DataDir != e.cfg.DataDir {
		log(fmt.Sprintf("Внимание: каталоги данных различаются (%s против %s). "+
			"Стеки с относительными bind-mount'ами придётся проверить вручную.",
			e.cfg.DataDir, info.DataDir))
	}
	self, err := e.cluster.Local().NodeRole(ctx)
	if err != nil || !self.CanSwitch {
		return fmt.Errorf("текущий мастер запущен не в контейнере — понизить его до агента автоматически нельзя")
	}

	// 2. Панель публикуется туннелем узла-мастера. Если у цели туннеля нет —
	// заводим, иначе после переезда домен панели окажется без источника.
	e.prepareTargetTunnel(ctx, target, log)

	// 3. Необязательный шаг: погасить стеки бывшего мастера.
	if in.StopStacks {
		e.stopLocalStacks(ctx, log)
	}

	// 4. Снимок состояния: база и файлы стеков. Ключи туннеля и приватной сети
	// целевой узел получит заново — они выводятся из базы.
	tmp, err := os.MkdirTemp(e.cfg.DataDir, "handover-")
	if err != nil {
		return fmt.Errorf("временный каталог: %w", err)
	}
	defer os.RemoveAll(tmp)

	snapshot := filepath.Join(tmp, "dockster.db")
	if err := e.db.SnapshotTo(snapshot); err != nil {
		return fmt.Errorf("снимок базы: %w", err)
	}
	log("Снимок базы готов")

	if err := rewriteSnapshot(snapshot, target.ID, in.MasterEndpoint, in.AgentToken,
		old.Name, target.Name); err != nil {
		return fmt.Errorf("подготовка снимка: %w", err)
	}
	log(fmt.Sprintf("В снимке роли поменялись местами: мастером станет «%s», "+
		"«%s» получит адрес %s", target.Name, old.Name, in.MasterEndpoint))

	// 5. Передача. Пишем архив прямо в тело запроса — состояние может быть большим.
	pr, pw := io.Pipe()
	go func() {
		err := e.cluster.Local().ExportState(ctx, snapshot, pw)
		_ = pw.CloseWithError(err)
	}()
	log("Передаём состояние на целевой узел…")
	if err := ex.ImportState(ctx, pr); err != nil {
		return fmt.Errorf("передача состояния: %w", err)
	}
	log("✓ Состояние принято целевым узлом")

	// 6. Повышение. Узел перезапустит свой контейнер и поднимется уже мастером.
	if err := ex.ApplyRole(ctx, nodes.RoleSpec{
		Role: config.RoleMaster, AgentToken: target.Token, Restart: true,
		Note: "повышен до мастера с узла " + old.Name,
	}); err != nil {
		return fmt.Errorf("повышение целевого узла: %w", err)
	}
	log("Целевой узел перезапускается в роли мастера…")

	// 7. Ждём, пока новая панель ответит. Пока не ответила — старый мастер жив,
	// и перенос можно откатить.
	if err := waitPanel(ctx, target.Endpoint, 4*time.Minute); err != nil {
		log("! Новая панель не поднялась: " + err.Error())
		log("Возвращаем целевой узел в роль агента")
		rollbackCtx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		if rerr := ex.ApplyRole(rollbackCtx, nodes.RoleSpec{
			Role: config.RoleAgent, AgentToken: target.Token, Restart: true,
			Note: "откат неудавшегося повышения",
		}); rerr != nil {
			log("! Откат не удался: " + rerr.Error())
		}
		return fmt.Errorf("новый мастер не поднялся: %w", err)
	}
	log("✓ Новая панель отвечает: " + target.Endpoint)

	// 8. Понижение. После этого текущий процесс перезапустится агентом,
	// и отвечать на запросы будет уже новый мастер.
	log("Понижаем этот узел до агента; панель здесь перестанет отвечать")
	log("→ Новый адрес панели: " + target.Endpoint)
	if err := e.cluster.Local().ApplyRole(ctx, nodes.RoleSpec{
		Role: config.RoleAgent, AgentToken: in.AgentToken, Restart: true,
		MasterURL: target.Endpoint,
		// Наружу проброшен тот порт, который слушала панель, — агент занимает его же.
		Listen: e.ListenAddr(),
		Note:   "роль мастера перенесена на узел " + target.Name,
	}); err != nil {
		return fmt.Errorf("понижение текущего мастера: %w", err)
	}
	log("✓ Готово. Через пару секунд этот контейнер перезапустится агентом.")
	return nil
}

// prepareTargetTunnel следит, чтобы у будущего мастера был свой туннель Cloudflare:
// домен панели после переезда должен вести на его машину.
func (e *Engine) prepareTargetTunnel(ctx context.Context, target *store.Node, log func(string)) {
	cfg := e.db.CFConfig()
	if cfg.Mode == "" || cfg.Mode == "off" {
		return
	}
	if cfg.Mode == "token" {
		log("Cloudflare работает по общему токену туннеля — маршруты панели настраиваются в дашборде")
		return
	}
	if target.CFTunnelID != "" {
		log(fmt.Sprintf("У целевого узла уже есть туннель «%s» — домен панели переедет на него",
			target.CFTunnelName))
		return
	}
	if strings.TrimSpace(e.db.Settings().PanelHostname) == "" {
		return
	}
	log("У целевого узла нет туннеля — создаём новый в Cloudflare")
	c, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	if _, err := e.tunnel.CreateNodeTunnel(c, target.ID, ""); err != nil {
		log("! Не удалось создать туннель: " + err.Error() +
			" — домен панели придётся перецепить вручную")
		return
	}
	if fresh, err := e.db.GetNode(target.ID); err == nil {
		target.CFTunnelID, target.CFTunnelName = fresh.CFTunnelID, fresh.CFTunnelName
		log("✓ Туннель создан: " + fresh.CFTunnelName)
	}
}

// stopLocalStacks гасит стеки, привязанные к узлу мастера.
func (e *Engine) stopLocalStacks(ctx context.Context, log func(string)) {
	stacks, err := e.db.ListStacks(0)
	if err != nil {
		return
	}
	for _, st := range stacks {
		if st.NodeID != 0 {
			continue
		}
		sp, err := e.db.GetSpace(st.SpaceID)
		if err != nil {
			continue
		}
		log("Останавливаем стек " + st.Name)
		if err := e.deployTo(ctx, e.cluster.Local(), sp, st, ActionStop, func(string) {}); err != nil {
			log("! " + st.Name + ": " + err.Error())
		}
	}
}

// rewriteSnapshot правит копию базы так, чтобы она стала базой нового мастера.
func rewriteSnapshot(path string, targetID int64, oldEndpoint, oldToken, oldName, newName string) error {
	db, err := store.Open(path)
	if err != nil {
		return err
	}
	defer db.Close()
	if err := db.MigrateNodes(); err != nil {
		return err
	}
	if err := db.SwapMasterNode(targetID, oldEndpoint, oldToken); err != nil {
		return err
	}
	// Адрес прослушивания сбрасываем: у новой машины он свой, а чужой
	// `127.0.0.1:8090` из настроек сделал бы панель недоступной.
	s := db.Settings()
	if s.Listen != "" {
		s.Listen = ""
		if err := db.SaveSettings(s); err != nil {
			return err
		}
	}
	marker, _ := json.Marshal(map[string]any{
		"from": oldName, "to": newName, "at": time.Now().Format(time.RFC3339),
	})
	return db.SetSetting(handoverMarker, string(marker))
}

// waitPanel ждёт, пока по адресу узла ответит именно панель, а не агент.
func waitPanel(ctx context.Context, endpoint string, timeout time.Duration) error {
	client := &http.Client{Timeout: 8 * time.Second}
	deadline := time.Now().Add(timeout)
	url := strings.TrimSuffix(endpoint, "/") + "/api/auth/state"
	var last string
	for time.Now().Before(deadline) {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(3 * time.Second):
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
		if err != nil {
			return err
		}
		resp, err := client.Do(req)
		if err != nil {
			last = err.Error()
			continue
		}
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<10))
		resp.Body.Close()
		// Агент на этот адрес отвечает 404 с текстом про режим агента.
		if resp.StatusCode == http.StatusOK && strings.Contains(string(body), "setup_required") {
			return nil
		}
		last = fmt.Sprintf("ответ %d", resp.StatusCode)
	}
	if last == "" {
		last = "нет ответа"
	}
	return fmt.Errorf("панель не ответила за %s (%s)", timeout, last)
}

// ---------------------------------------------------------------- после повышения

// finishPromotion досоздаёт на новом мастере то, чего у него как у агента не было:
// общую сеть, туннели, приватную сеть, правила фаервола и авторизацию в реестрах.
func (e *Engine) finishPromotion(ctx context.Context) {
	raw, _ := e.db.GetSetting(handoverMarker)
	if raw == "" {
		return
	}
	var marker struct {
		From string `json:"from"`
		To   string `json:"to"`
	}
	_ = json.Unmarshal([]byte(raw), &marker)
	e.log.Printf("узел повышен до мастера (был %s) — досоздаём инфраструктуру", marker.From)

	if shared := e.db.Settings().SharedNetwork; shared != "" {
		if err := e.docker.EnsureNetwork(ctx, shared); err != nil {
			e.log.Printf("общая сеть %s: %v", shared, err)
		}
	}
	if err := e.cluster.ApplyMesh(ctx, nil); err != nil {
		e.log.Printf("приватная сеть: %v", err)
	}
	if cfg := e.db.CFConfig(); cfg.Mode != "" && cfg.Mode != "off" {
		if err := e.tunnel.Apply(ctx, nil); err != nil {
			e.log.Printf("туннели: %v", err)
		}
		if err := e.tunnel.SyncPanelDNS(ctx); err != nil {
			e.log.Printf("домен панели: %v", err)
		}
		e.tunnel.SyncAllDNS(ctx, nil)
	}
	if e.db.FirewallConfig().Enabled {
		if err := e.Firewall().Apply(ctx, nil); err != nil {
			e.log.Printf("фаервол: %v", err)
		}
	}
	e.ApplyRegistries(ctx)

	if err := e.db.SetSetting(handoverMarker, ""); err != nil {
		e.log.Printf("сброс отметки о переносе: %v", err)
	}
	e.log.Printf("инфраструктура мастера готова")
}

// normalizeURL приводит адрес к виду http(s)://host:port.
func normalizeURL(v string) string {
	v = strings.TrimSpace(v)
	if v == "" {
		return ""
	}
	if !strings.HasPrefix(v, "http://") && !strings.HasPrefix(v, "https://") {
		v = "http://" + v
	}
	return strings.TrimSuffix(v, "/")
}

// randomToken выдаёт секрет для агента.
func randomToken() string {
	buf := make([]byte, 24)
	if _, err := rand.Read(buf); err != nil {
		return fmt.Sprintf("dockster-%d", time.Now().UnixNano())
	}
	return hex.EncodeToString(buf)
}
