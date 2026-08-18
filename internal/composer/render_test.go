package composer

import (
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

func parse(t *testing.T, s string) map[string]any {
	t.Helper()
	var m map[string]any
	if err := yaml.Unmarshal([]byte(s), &m); err != nil {
		t.Fatalf("итоговый yaml не разбирается: %v\n%s", err, s)
	}
	return m
}

func TestRenderInjectsNetworksAndAliases(t *testing.T) {
	src := `
services:
  web:
    image: nginx:latest
    ports:
      - "8080:80"
  worker:
    image: busybox
`
	out, infos, err := Render(src, RenderOptions{
		Project: "prod-app", StackSlug: "app",
		Networks: []string{"dockster_shared"}, AttachNetworks: true, EnvFile: ".env",
	})
	if err != nil {
		t.Fatal(err)
	}
	m := parse(t, out)

	svcs := m["services"].(map[string]any)
	web := svcs["web"].(map[string]any)
	nets := web["networks"].(map[string]any)

	if _, ok := nets["default"]; !ok {
		t.Error("неявная сеть default должна сохраняться, иначе ломается связность внутри стека")
	}
	shared, ok := nets["dockster_shared"].(map[string]any)
	if !ok {
		t.Fatalf("сервис не подключён к общей сети: %#v", nets)
	}
	aliases := shared["aliases"].([]any)
	if aliases[0].(string) != "app-web" {
		t.Errorf("ожидался алиас app-web, получен %v", aliases[0])
	}

	top := m["networks"].(map[string]any)["dockster_shared"].(map[string]any)
	if top["external"] != true {
		t.Error("сеть пространства должна объявляться внешней")
	}

	if ef, ok := web["env_file"].([]any); !ok || ef[0].(string) != ".env" {
		t.Errorf("общий .env не подмешан: %#v", web["env_file"])
	}

	byName := map[string]ServiceInfo{}
	for _, s := range infos {
		byName[s.Name] = s
	}
	if !byName["web"].HasHostPorts {
		t.Error("web публикует порт на хост")
	}
	if byName["web"].RollingCapable {
		t.Error("сервис с host-портами не должен считаться пригодным для rolling")
	}
	if !byName["worker"].RollingCapable {
		t.Errorf("worker должен поддерживать rolling, причина: %s", byName["worker"].RollingReason)
	}
}

func TestRenderKeepsUserNetworks(t *testing.T) {
	src := `
services:
  db:
    image: postgres:16
    networks:
      - backend
networks:
  backend:
    driver: bridge
`
	out, _, err := Render(src, RenderOptions{
		StackSlug: "data", Networks: []string{"dockster_shared"}, AttachNetworks: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	m := parse(t, out)
	nets := m["services"].(map[string]any)["db"].(map[string]any)["networks"].(map[string]any)
	if _, ok := nets["backend"]; !ok {
		t.Error("пользовательская сеть потерялась")
	}
	if _, ok := nets["dockster_shared"]; !ok {
		t.Error("общая сеть не добавлена")
	}
	if _, ok := nets["default"]; ok {
		t.Error("default не должна появляться, если сети объявлены явно")
	}
	backend := m["networks"].(map[string]any)["backend"].(map[string]any)
	if backend["external"] == true {
		t.Error("пользовательскую сеть нельзя объявлять внешней")
	}
}

func TestRenderStripsVersion(t *testing.T) {
	out, _, err := Render("version: '3.8'\nservices:\n  a:\n    image: alpine\n", RenderOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out, "version:") {
		t.Error("устаревший ключ version должен вырезаться")
	}
}

func TestRollingReasons(t *testing.T) {
	src := `
services:
  named:
    image: alpine
    container_name: fixed
  built:
    build: .
  ok:
    image: alpine
    healthcheck:
      test: ["CMD", "true"]
`
	_, infos, err := Render(src, RenderOptions{})
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]ServiceInfo{}
	for _, s := range infos {
		got[s.Name] = s
	}
	if got["named"].RollingCapable || !strings.Contains(got["named"].RollingReason, "container_name") {
		t.Errorf("container_name должен блокировать rolling: %+v", got["named"])
	}
	if got["built"].RollingCapable {
		t.Error("сборочный сервис не пригоден для rolling")
	}
	if !got["ok"].RollingCapable || !got["ok"].HasHealthcheck {
		t.Errorf("сервис с healthcheck пригоден для rolling: %+v", got["ok"])
	}
}

func TestValidate(t *testing.T) {
	if _, err := Validate("services:\n  a:\n    restart: always\n"); err == nil {
		t.Error("сервис без image и build должен отбраковываться")
	}
	if _, err := Validate("не: [yaml"); err == nil {
		t.Error("битый YAML должен отбраковываться")
	}
	if _, err := Validate("services: {}"); err == nil {
		t.Error("пустой список сервисов должен отбраковываться")
	}
	if _, err := Validate("services:\n  a:\n    image: alpine\n"); err != nil {
		t.Errorf("корректный файл отбракован: %v", err)
	}
}

func TestRenderEnv(t *testing.T) {
	out := RenderEnv(map[string]string{"B": "2", "A": "значение с пробелом", "C": ""})
	if !strings.Contains(out, "A=\"значение с пробелом\"") {
		t.Errorf("значение с пробелом должно экранироваться: %s", out)
	}
	ai := strings.Index(out, "A=")
	bi := strings.Index(out, "B=")
	if ai > bi {
		t.Error("ключи должны идти в стабильном порядке")
	}
}

func TestParsePortSpec(t *testing.T) {
	cases := []struct {
		spec string
		host bool
		port int
	}{
		{"8080:80", true, 80},
		{"80", false, 80},
		{"127.0.0.1:8080:80", true, 80},
		{"8080:80/udp", true, 80},
		{"3000-3005:3000-3005", true, 3000},
		{"[::1]:8080:80", true, 80},
		// Подстановки окружения: двоеточие внутри `${…}` не разделяет части спецификации,
		// а номер порта берётся из значения по умолчанию.
		{"127.0.0.1:3000:${APP_PORT:-3000}", true, 3000},
		{"${HOST_PORT:-8080}:${APP_PORT:-3000}", true, 3000},
		{"${APP_PORT-3000}", false, 3000},
		{"${APP_PORT:-3000}/udp", false, 3000},
		{"8080:${APP_PORT}", true, 0},
	}
	for _, c := range cases {
		h, p := parsePortSpec(c.spec)
		if h != c.host || p != c.port {
			t.Errorf("%s → (%v,%d), ожидалось (%v,%d)", c.spec, h, p, c.host, c.port)
		}
	}
}

func TestRenderAddsClusterResolver(t *testing.T) {
	src := `
services:
  web:
    image: nginx:latest
  worker:
    image: busybox
    dns:
      - 1.1.1.1
`
	out, _, err := Render(src, RenderOptions{
		Project: "prod-app", StackSlug: "app",
		Networks: []string{"dockster_shared"}, AttachNetworks: true,
		DNS: []string{"172.28.1.2"},
	})
	if err != nil {
		t.Fatal(err)
	}
	svcs := parse(t, out)["services"].(map[string]any)

	dns, ok := svcs["web"].(map[string]any)["dns"].([]any)
	if !ok || len(dns) != 1 || dns[0].(string) != "172.28.1.2" {
		t.Fatalf("сервис не получил резолвер кластера: %#v", svcs["web"])
	}
	// Свой dns пользователя перебивать нельзя: раз задан руками, значит, так и надо.
	own := svcs["worker"].(map[string]any)["dns"].([]any)
	if own[0].(string) != "1.1.1.1" {
		t.Fatalf("dns сервиса перезаписан: %v", own)
	}
}
