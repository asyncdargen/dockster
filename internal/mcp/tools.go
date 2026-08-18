package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/dargen/dockster/internal/config"
	"github.com/dargen/dockster/internal/core"
	"github.com/dargen/dockster/internal/dockerx"
	"github.com/dargen/dockster/internal/store"
)

// buildTools собирает набор инструментов над движком.
func buildTools(e *core.Engine) []Tool {
	var tools []Tool
	tools = append(tools, readTools(e)...)
	tools = append(tools, writeTools(e)...)
	return tools
}

// ---------------------------------------------------------------- чтение

func readTools(e *core.Engine) []Tool {
	return []Tool{
		{
			Name: "list_spaces",
			Description: "Список пространств Dockster (логических групп стеков) с числом стеков " +
				"и количеством запущенных контейнеров. С этого стоит начинать знакомство с сервером.",
			Schema: objSchema(nil),
			Run: func(ctx context.Context, a map[string]any) (string, error) {
				list, err := e.ListSpaces(ctx)
				if err != nil {
					return "", err
				}
				return jsonText(list)
			},
		},
		{
			Name: "list_stacks",
			Description: "Список стеков (compose-проектов) со статусом и числом контейнеров. " +
				"Тело compose-файла не возвращается — для него используй get_stack.",
			Schema: objSchema(map[string]any{
				"space_id": intProp("идентификатор пространства; без него вернутся стеки всех пространств"),
			}),
			Run: func(ctx context.Context, a map[string]any) (string, error) {
				list, err := e.ListStacks(ctx, argInt64(a, "space_id"))
				if err != nil {
					return "", err
				}
				for _, st := range list {
					st.Compose = "" // в списке тело файла только мешает
				}
				return jsonText(list)
			},
		},
		{
			Name: "get_stack",
			Description: "Полные сведения о стеке вместе с исходным compose-файлом, статусом " +
				"и списком сервисов. Нужен перед правкой стека через update_stack.",
			Schema: objSchema(map[string]any{
				"stack_id": intProp("идентификатор стека"),
			}, "stack_id"),
			Run: func(ctx context.Context, a map[string]any) (string, error) {
				id, err := requireID(a, "stack_id")
				if err != nil {
					return "", err
				}
				st, err := e.GetStack(ctx, id)
				if err != nil {
					return "", err
				}
				return jsonText(st)
			},
		},
		{
			Name: "stack_services",
			Description: "Сервисы стека с фактическим состоянием (running/stopped), здоровьем, " +
				"числом реплик и признаком rolling_capable — можно ли обновить сервис без простоя.",
			Schema: objSchema(map[string]any{
				"stack_id": intProp("идентификатор стека"),
			}, "stack_id"),
			Run: func(ctx context.Context, a map[string]any) (string, error) {
				id, err := requireID(a, "stack_id")
				if err != nil {
					return "", err
				}
				st, err := e.DB().GetStack(id)
				if err != nil {
					return "", err
				}
				services, err := e.StackServices(ctx, st)
				if err != nil {
					return "", err
				}
				return jsonText(services)
			},
		},
		{
			Name: "list_containers",
			Description: "Контейнеры docker: имя, образ, сервис, состояние, здоровье и порты. " +
				"С stack_id — только контейнеры конкретного стека, включая остановленные.",
			Schema: objSchema(map[string]any{
				"stack_id": intProp("идентификатор стека; без него вернутся все контейнеры хоста"),
			}),
			Run: func(ctx context.Context, a map[string]any) (string, error) {
				project := ""
				if id := argInt64(a, "stack_id"); id > 0 {
					st, err := e.DB().GetStack(id)
					if err != nil {
						return "", err
					}
					project = st.Project
				}
				list, err := e.Docker().ListContainers(ctx, project, true)
				if err != nil {
					return "", err
				}
				return jsonText(list)
			},
		},
		{
			Name: "container_logs",
			Description: "Последние строки лога контейнера — главный инструмент при разборе падений " +
				"и ошибок запуска. Идентификатор контейнера берётся из list_containers.",
			Schema: objSchema(map[string]any{
				"container_id": strProp("идентификатор или имя контейнера"),
				"tail":         intProp("сколько последних строк вернуть, по умолчанию 100"),
			}, "container_id"),
			Run: func(ctx context.Context, a map[string]any) (string, error) {
				id := argString(a, "container_id")
				if id == "" {
					return "", errors.New("укажите container_id")
				}
				tail := argInt(a, "tail", 100)
				if tail <= 0 || tail > 2000 {
					tail = 100
				}
				return containerLogs(ctx, e, id, tail)
			},
		},
		{
			Name: "list_deployments",
			Description: "История операций над стеками (up, down, update, rolling и прочие) " +
				"со статусом и длительностью. Лог операции здесь не возвращается.",
			Schema: objSchema(map[string]any{
				"stack_id": intProp("идентификатор стека; без него — операции по всем стекам"),
				"limit":    intProp("сколько записей вернуть, по умолчанию 20"),
			}),
			Run: func(ctx context.Context, a map[string]any) (string, error) {
				list, err := e.DB().ListDeployments(argInt64(a, "stack_id"), argInt(a, "limit", 20))
				if err != nil {
					return "", err
				}
				return jsonText(list)
			},
		},
		{
			Name: "get_deployment",
			Description: "Подробности операции вместе с её логом — чем закончился деплой " +
				"и что именно сломалось.",
			Schema: objSchema(map[string]any{
				"deployment_id": intProp("идентификатор операции из list_deployments или stack_action"),
			}, "deployment_id"),
			Run: func(ctx context.Context, a map[string]any) (string, error) {
				id, err := requireID(a, "deployment_id")
				if err != nil {
					return "", err
				}
				dep, err := e.DB().GetDeployment(id)
				if err != nil {
					return "", err
				}
				dep.Log = lastLines(dep.Log, 300)
				return jsonText(dep)
			},
		},
		{
			Name:        "list_networks",
			Description: "Docker-сети хоста: драйвер, подсеть и число подключённых контейнеров.",
			Schema:      objSchema(nil),
			Run: func(ctx context.Context, a map[string]any) (string, error) {
				list, err := e.Docker().ListNetworks(ctx)
				if err != nil {
					return "", err
				}
				return jsonText(list)
			},
		},
		{
			Name:        "list_images",
			Description: "Локальные образы docker с тегами, размером и признаком использования.",
			Schema:      objSchema(nil),
			Run: func(ctx context.Context, a map[string]any) (string, error) {
				list, err := e.Docker().ListImages(ctx)
				if err != nil {
					return "", err
				}
				return jsonText(list)
			},
		},
		{
			Name: "system_info",
			Description: "Состояние хоста: версии docker, compose и Dockster, ОС, CPU, память, " +
				"количество контейнеров, образов, пространств и стеков.",
			Schema: objSchema(nil),
			Run: func(ctx context.Context, a map[string]any) (string, error) {
				info, err := e.Docker().Info(ctx)
				if err != nil {
					return "", err
				}
				spaces, _ := e.DB().ListSpaces()
				stacks, _ := e.DB().ListStacks(0)
				return jsonText(map[string]any{
					"dockster_version": config.Version,
					"docker_version":   info.DockerVersion,
					"compose_version":  e.Compose().Version(ctx),
					"os":               info.OS,
					"arch":             info.Arch,
					"kernel":           info.Kernel,
					"host":             info.Name,
					"cpu":              info.CPU,
					"mem_total":        info.MemTotal,
					"images":           info.Images,
					"containers":       map[string]int{"running": info.Running, "total": info.Containers},
					"spaces":           len(spaces),
					"stacks":           len(stacks),
					"shared_network":   e.DB().Settings().SharedNetwork,
				})
			},
		},
		{
			Name: "cloudflare_status",
			Description: "Состояние интеграции с Cloudflare Tunnel: режим, выбранный туннель, " +
				"контейнер cloudflared и число маршрутов.",
			Schema: objSchema(nil),
			Run: func(ctx context.Context, a map[string]any) (string, error) {
				return jsonText(e.Tunnel().Status(ctx))
			},
		},
		{
			Name: "cloudflare_routes",
			Description: "Публичные маршруты Cloudflare Tunnel: домен, стек, сервис, порт " +
				"и адрес, на который идёт трафик.",
			Schema: objSchema(nil),
			Run: func(ctx context.Context, a map[string]any) (string, error) {
				routes, err := e.Tunnel().ListRoutes(ctx)
				if err != nil {
					return "", err
				}
				return jsonText(routes)
			},
		},
	}
}

// ---------------------------------------------------------------- изменение

func writeTools(e *core.Engine) []Tool {
	return []Tool{
		{
			Name: "create_space",
			Description: "Создать пространство — группу стеков с общими сетями и переменными. " +
				"С create_network заводится отдельная docker-сеть dockster_<slug>.",
			Schema: objSchema(map[string]any{
				"name":           strProp("название пространства"),
				"description":    strProp("описание"),
				"create_network": boolProp("создать отдельную сеть для пространства"),
			}, "name"),
			Run: func(ctx context.Context, a map[string]any) (string, error) {
				sp, err := e.CreateSpace(ctx, core.SpaceInput{
					Name:          argString(a, "name"),
					Description:   argString(a, "description"),
					CreateNetwork: argBool(a, "create_network"),
				})
				if err != nil {
					return "", err
				}
				return jsonText(sp)
			},
		},
		{
			Name: "create_stack",
			Description: "Создать стек с телом docker-compose.yml. Стек только сохраняется — " +
				"чтобы поднять контейнеры, вызови stack_action с action=up.",
			Schema: objSchema(map[string]any{
				"space_id": intProp("идентификатор пространства"),
				"name":     strProp("название стека"),
				"compose":  strProp("содержимое docker-compose.yml"),
			}, "space_id", "name", "compose"),
			Run: func(ctx context.Context, a map[string]any) (string, error) {
				spaceID, err := requireID(a, "space_id")
				if err != nil {
					return "", err
				}
				st, err := e.CreateStack(ctx, core.StackInput{
					SpaceID: spaceID,
					Name:    argString(a, "name"),
					Compose: argString(a, "compose"),
				})
				if err != nil {
					return "", err
				}
				return jsonText(st)
			},
		},
		{
			Name: "update_stack",
			Description: "Изменить compose-файл и/или название стека. Изменения вступают в силу " +
				"только после stack_action (up, recreate или rolling).",
			Schema: objSchema(map[string]any{
				"stack_id": intProp("идентификатор стека"),
				"compose":  strProp("новое содержимое docker-compose.yml"),
				"name":     strProp("новое название стека"),
			}, "stack_id"),
			Run: func(ctx context.Context, a map[string]any) (string, error) {
				id, err := requireID(a, "stack_id")
				if err != nil {
					return "", err
				}
				st, err := e.UpdateStack(ctx, id, core.StackInput{
					Name:    argString(a, "name"),
					Compose: argString(a, "compose"),
				})
				if err != nil {
					return "", err
				}
				return jsonText(st)
			},
		},
		{
			Name: "stack_action",
			Description: "Выполнить операцию над стеком и дождаться её завершения: up (поднять), " +
				"down (остановить и удалить), stop, start, restart, recreate (пересоздать), " +
				"pull (скачать образы), update (pull + up), rolling (обновление без простоя). " +
				"Возвращает статус и хвост лога — по нему видно, удалась ли операция.",
			Schema: objSchema(map[string]any{
				"stack_id": intProp("идентификатор стека"),
				"action": enumProp("что сделать со стеком",
					core.ActionUp, core.ActionDown, core.ActionStop, core.ActionStart,
					core.ActionRestart, core.ActionRecreate, core.ActionPull,
					core.ActionUpdate, core.ActionRolling),
				"services": arrProp("имена сервисов; по умолчанию операция затрагивает весь стек"),
			}, "stack_id", "action"),
			Run: func(ctx context.Context, a map[string]any) (string, error) {
				id, err := requireID(a, "stack_id")
				if err != nil {
					return "", err
				}
				action := strings.ToLower(argString(a, "action"))
				if action == "" {
					return "", errors.New("укажите action")
				}
				depID, err := e.RunAction(id, action, argStrings(a, "services"), false)
				if err != nil {
					return "", err
				}
				return waitAction(ctx, e, depID, action)
			},
		},
		{
			Name: "delete_stack",
			Description: "Удалить стек. С purge=true перед удалением выполняется down с томами " +
				"и стираются файлы проекта — операция необратима.",
			Schema: objSchema(map[string]any{
				"stack_id": intProp("идентификатор стека"),
				"purge":    boolProp("снести контейнеры, тома и файлы проекта"),
			}, "stack_id"),
			Run: func(ctx context.Context, a map[string]any) (string, error) {
				id, err := requireID(a, "stack_id")
				if err != nil {
					return "", err
				}
				if err := e.DeleteStack(ctx, id, argBool(a, "purge")); err != nil {
					return "", err
				}
				return fmt.Sprintf("стек %d удалён", id), nil
			},
		},
		{
			Name: "cloudflare_add_route",
			Description: "Опубликовать сервис стека наружу через Cloudflare Tunnel: домен → " +
				"сервис:порт. DNS-запись создаётся автоматически, если настроен режим api.",
			Schema: objSchema(map[string]any{
				"hostname": strProp("публичный домен, например app.example.com"),
				"stack_id": intProp("идентификатор стека"),
				"service":  strProp("имя сервиса из compose-файла"),
				"port":     intProp("порт сервиса внутри контейнера"),
				"scheme":   enumProp("протокол до сервиса, по умолчанию http", "http", "https"),
				"path":     strProp("префикс пути, если наружу отдаётся только его часть"),
			}, "hostname", "stack_id", "service", "port"),
			Run: func(ctx context.Context, a map[string]any) (string, error) {
				stackID, err := requireID(a, "stack_id")
				if err != nil {
					return "", err
				}
				r, err := e.Tunnel().CreateRoute(ctx, core.RouteInput{
					Hostname: argString(a, "hostname"),
					StackID:  stackID,
					Service:  argString(a, "service"),
					Port:     argInt(a, "port", 0),
					Scheme:   argString(a, "scheme"),
					Path:     argString(a, "path"),
				})
				if err != nil {
					return "", err
				}
				return jsonText(r)
			},
		},
		{
			Name: "cloudflare_apply",
			Description: "Перегенерировать конфигурацию cloudflared, синхронизировать DNS " +
				"и перезапустить туннель. Нужен, если маршруты правились в обход Dockster.",
			Schema: objSchema(nil),
			Run: func(ctx context.Context, a map[string]any) (string, error) {
				if err := e.Tunnel().Apply(ctx, nil); err != nil {
					return "", err
				}
				return "конфигурация Cloudflare Tunnel применена", nil
			},
		},
	}
}

// ---------------------------------------------------------------- вспомогательное

// waitAction ждёт завершения операции и отдаёт статус вместе с хвостом лога.
func waitAction(ctx context.Context, e *core.Engine, depID int64, action string) (string, error) {
	const limit = 10 * time.Minute

	deadline := time.Now().Add(limit)
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()

	for {
		dep, err := e.DB().GetDeployment(depID)
		if err != nil {
			return "", err
		}
		if dep.Status != store.DeployRunning {
			summary, jerr := jsonText(map[string]any{
				"deployment_id": depID,
				"action":        action,
				"status":        dep.Status,
				"error":         dep.Error,
				"duration_ms":   dep.DurationMS,
				"log":           lastLines(dep.Log, 80),
			})
			if jerr != nil {
				return "", jerr
			}
			if dep.Status == store.DeployFailed {
				return "", errors.New(summary)
			}
			return summary, nil
		}
		if time.Now().After(deadline) {
			return jsonText(map[string]any{
				"deployment_id": depID,
				"action":        action,
				"status":        dep.Status,
				"note": "операция не завершилась за 10 минут и продолжает выполняться; " +
					"проверь результат через get_deployment",
			})
		}
		select {
		case <-ctx.Done():
			return "", fmt.Errorf("ожидание операции %d прервано: %w", depID, ctx.Err())
		case <-ticker.C:
		}
	}
}

// containerLogs читает мультиплексированный поток docker и склеивает его в текст.
func containerLogs(ctx context.Context, e *core.Engine, id string, tail int) (string, error) {
	rc, err := e.Docker().Logs(ctx, id, tail, false, false)
	if err != nil {
		return "", err
	}
	defer rc.Close()

	demux := dockerx.NewDemuxReader(rc)
	var sb strings.Builder
	for sb.Len() < 512<<10 {
		frame, err := demux.Next()
		if err != nil {
			break
		}
		sb.Write(frame.Data)
	}
	out := strings.TrimRight(sb.String(), "\n")
	if out == "" {
		return "лог пуст", nil
	}
	return out, nil
}

func jsonText(v any) (string, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

func lastLines(s string, n int) string {
	s = strings.TrimRight(s, "\n")
	if s == "" {
		return ""
	}
	lines := strings.Split(s, "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, "\n")
}

// ---------------------------------------------------------------- аргументы

func argString(a map[string]any, key string) string {
	switch v := a[key].(type) {
	case string:
		return strings.TrimSpace(v)
	case float64:
		return strconv.FormatFloat(v, 'f', -1, 64)
	case bool:
		return strconv.FormatBool(v)
	case json.Number:
		return v.String()
	}
	return ""
}

func argInt64(a map[string]any, key string) int64 {
	switch v := a[key].(type) {
	case float64:
		return int64(v)
	case int64:
		return v
	case int:
		return int64(v)
	case json.Number:
		n, _ := v.Int64()
		return n
	case string:
		n, _ := strconv.ParseInt(strings.TrimSpace(v), 10, 64)
		return n
	}
	return 0
}

func argInt(a map[string]any, key string, def int) int {
	if _, present := a[key]; !present {
		return def
	}
	if n := argInt64(a, key); n != 0 {
		return int(n)
	}
	return def
}

func argBool(a map[string]any, key string) bool {
	switch v := a[key].(type) {
	case bool:
		return v
	case string:
		return v == "1" || strings.EqualFold(v, "true") || strings.EqualFold(v, "yes")
	case float64:
		return v != 0
	}
	return false
}

func argStrings(a map[string]any, key string) []string {
	switch v := a[key].(type) {
	case []string:
		return v
	case []any:
		out := make([]string, 0, len(v))
		for _, item := range v {
			if s, ok := item.(string); ok && strings.TrimSpace(s) != "" {
				out = append(out, strings.TrimSpace(s))
			}
		}
		return out
	case string:
		if strings.TrimSpace(v) == "" {
			return nil
		}
		return []string{strings.TrimSpace(v)}
	}
	return nil
}

func requireID(a map[string]any, key string) (int64, error) {
	id := argInt64(a, key)
	if id <= 0 {
		return 0, fmt.Errorf("укажите %s — положительное целое число", key)
	}
	return id, nil
}

// ---------------------------------------------------------------- схемы

func objSchema(props map[string]any, required ...string) map[string]any {
	if props == nil {
		props = map[string]any{}
	}
	if required == nil {
		required = []string{}
	}
	return map[string]any{"type": "object", "properties": props, "required": required}
}

func strProp(desc string) map[string]any {
	return map[string]any{"type": "string", "description": desc}
}

func intProp(desc string) map[string]any {
	return map[string]any{"type": "integer", "description": desc}
}

func boolProp(desc string) map[string]any {
	return map[string]any{"type": "boolean", "description": desc}
}

func enumProp(desc string, values ...string) map[string]any {
	return map[string]any{"type": "string", "description": desc, "enum": values}
}

func arrProp(desc string) map[string]any {
	return map[string]any{
		"type":        "array",
		"description": desc,
		"items":       map[string]any{"type": "string"},
	}
}
