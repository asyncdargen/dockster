package composer

import (
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

// ServiceInfo — сведения о сервисе, вытащенные из compose-файла.
type ServiceInfo struct {
	Name           string   `json:"name"`
	Image          string   `json:"image"`
	Build          bool     `json:"build"`
	Ports          []string `json:"ports"`
	HasHostPorts   bool     `json:"has_host_ports"`
	HasHealthcheck bool     `json:"has_healthcheck"`
	RollingCapable bool     `json:"rolling_capable"`
	RollingReason  string   `json:"rolling_reason,omitempty"`
	ContainerName  bool     `json:"has_container_name"`
	Replicas       int      `json:"replicas"`
	DependsOn      []string `json:"depends_on"`
	Aliases        []string `json:"aliases"`
	ExposedPorts   []int    `json:"exposed_ports"`
}

// RenderOptions — параметры инъекции инфраструктуры пространства в compose-файл.
type RenderOptions struct {
	Project        string   // имя compose-проекта
	StackSlug      string   // слаг стека — база для сетевых алиасов
	Networks       []string // внешние сети пространства
	AttachNetworks bool     // подключать ли сервисы к этим сетям
	// EnvFile — путь к общему .env относительно каталога проекта. Если задан,
	// подмешивается всем сервисам, чтобы переменные пространства попали внутрь контейнеров.
	EnvFile string
	// DNS — адреса резолвера кластера. Докеровский DNS контейнера остаётся на месте
	// (короткие имена внутри стека продолжают работать), а всё, чего он не знает,
	// уходит сюда — там живёт таблица имён по всем узлам.
	DNS []string
}

// Render разбирает compose-файл, подмешивает сети пространства с алиасами
// и возвращает итоговый YAML вместе со сведениями о сервисах.
func Render(source string, opts RenderOptions) (string, []ServiceInfo, error) {
	var doc yaml.Node
	if err := yaml.Unmarshal([]byte(source), &doc); err != nil {
		return "", nil, fmt.Errorf("некорректный YAML: %w", err)
	}
	if doc.Kind == 0 || len(doc.Content) == 0 {
		return "", nil, fmt.Errorf("compose-файл пуст")
	}
	root := doc.Content[0]
	if root.Kind != yaml.MappingNode {
		return "", nil, fmt.Errorf("ожидался объект на верхнем уровне")
	}

	servicesNode := mapGet(root, "services")
	if servicesNode == nil || servicesNode.Kind != yaml.MappingNode {
		return "", nil, fmt.Errorf("не найден раздел services")
	}

	// Убираем устаревший ключ version — compose v2 ругается на него предупреждением.
	mapDelete(root, "version")

	extra := []string{}
	if opts.AttachNetworks {
		extra = uniqueNonEmpty(opts.Networks)
	}

	var infos []ServiceInfo
	for i := 0; i+1 < len(servicesNode.Content); i += 2 {
		name := servicesNode.Content[i].Value
		svc := servicesNode.Content[i+1]
		if svc.Kind != yaml.MappingNode {
			continue
		}
		info := inspectService(name, svc)

		if len(extra) > 0 {
			aliases := serviceAliases(opts.StackSlug, name)
			info.Aliases = aliases
			attachNetworks(svc, extra, aliases)
		}
		if opts.EnvFile != "" && !info.Build {
			attachEnvFile(svc, opts.EnvFile)
		}
		attachDNS(svc, uniqueNonEmpty(opts.DNS))
		infos = append(infos, info)
	}

	if len(extra) > 0 {
		declareExternalNetworks(root, extra)
	}

	out, err := marshalNode(&doc)
	if err != nil {
		return "", nil, err
	}
	return out, infos, nil
}

// serviceAliases формирует DNS-имена, по которым сервис доступен в общих сетях.
// Короткое имя сервиса намеренно не добавляем: в общей сети живут стеки из разных
// пространств, и одинаковые «web» или «db» превратились бы в случайную маршрутизацию.
// Внутри своего стека сервис по-прежнему доступен по короткому имени через сеть default.
func serviceAliases(stackSlug, service string) []string {
	return []string{sanitizeDNS(stackSlug + "-" + service)}
}

// ServiceTarget возвращает основное DNS-имя сервиса в общей сети.
func ServiceTarget(stackSlug, service string) string {
	return sanitizeDNS(stackSlug + "-" + service)
}

var dnsBad = regexp.MustCompile(`[^a-z0-9-]+`)

func sanitizeDNS(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	s = dnsBad.ReplaceAllString(s, "-")
	s = strings.Trim(s, "-")
	for strings.Contains(s, "--") {
		s = strings.ReplaceAll(s, "--", "-")
	}
	if len(s) > 63 {
		s = strings.Trim(s[:63], "-")
	}
	return s
}

// inspectService собирает характеристики сервиса, важные для UI и rolling-обновления.
func inspectService(name string, svc *yaml.Node) ServiceInfo {
	info := ServiceInfo{Name: name, Replicas: 1, Ports: []string{}, DependsOn: []string{},
		Aliases: []string{}, ExposedPorts: []int{}}

	if n := mapGet(svc, "image"); n != nil {
		info.Image = n.Value
	}
	if n := mapGet(svc, "build"); n != nil {
		info.Build = true
	}
	if n := mapGet(svc, "container_name"); n != nil && n.Value != "" {
		info.ContainerName = true
	}
	if n := mapGet(svc, "healthcheck"); n != nil {
		info.HasHealthcheck = true
	}
	if n := mapGet(svc, "ports"); n != nil && n.Kind == yaml.SequenceNode {
		for _, p := range n.Content {
			spec := portSpecString(p)
			if spec == "" {
				continue
			}
			info.Ports = append(info.Ports, spec)
			host, cont := parsePortSpec(spec)
			if host {
				info.HasHostPorts = true
			}
			if cont > 0 {
				info.ExposedPorts = append(info.ExposedPorts, cont)
			}
		}
	}
	if n := mapGet(svc, "expose"); n != nil && n.Kind == yaml.SequenceNode {
		for _, p := range n.Content {
			if v, err := strconv.Atoi(strings.Split(p.Value, "/")[0]); err == nil {
				info.ExposedPorts = append(info.ExposedPorts, v)
			}
		}
	}
	if n := mapGet(svc, "depends_on"); n != nil {
		switch n.Kind {
		case yaml.SequenceNode:
			for _, d := range n.Content {
				info.DependsOn = append(info.DependsOn, d.Value)
			}
		case yaml.MappingNode:
			for i := 0; i+1 < len(n.Content); i += 2 {
				info.DependsOn = append(info.DependsOn, n.Content[i].Value)
			}
		}
	}
	if n := mapGet(svc, "deploy"); n != nil {
		if r := mapGet(n, "replicas"); r != nil {
			if v, err := strconv.Atoi(r.Value); err == nil && v > 0 {
				info.Replicas = v
			}
		}
	}

	// Rolling возможен только когда контейнеров сервиса можно временно иметь два.
	switch {
	case info.HasHostPorts:
		info.RollingReason = "у сервиса проброшены порты на хост — два контейнера одновременно конфликтуют"
	case info.ContainerName:
		info.RollingReason = "задан container_name — второй контейнер создать нельзя"
	case info.Build:
		info.RollingReason = "сервис собирается из Dockerfile, обновление образа недоступно"
	default:
		info.RollingCapable = true
	}
	return info
}

// portSpecString приводит запись порта (строка, число или объект) к строке.
func portSpecString(n *yaml.Node) string {
	switch n.Kind {
	case yaml.ScalarNode:
		return n.Value
	case yaml.MappingNode:
		var target, published string
		if v := mapGet(n, "target"); v != nil {
			target = v.Value
		}
		if v := mapGet(n, "published"); v != nil {
			published = v.Value
		}
		if published != "" {
			return published + ":" + target
		}
		return target
	}
	return ""
}

// splitOutsideSubst режет строку по разделителю, пропуская вхождения внутри
// подстановки `${…}` и внутри скобок IPv6-адреса `[…]`: в `${APP_PORT:-3000}`
// двоеточие принадлежит подстановке и частей спецификации не разделяет.
func splitOutsideSubst(s string, sep byte) []string {
	var parts []string
	depth, bracket, start := 0, 0, 0
	for i := 0; i < len(s); i++ {
		switch {
		case s[i] == '$' && i+1 < len(s) && s[i+1] == '{':
			depth++
			i++
		case s[i] == '}' && depth > 0:
			depth--
		case depth == 0 && s[i] == '[':
			bracket++
		case depth == 0 && s[i] == ']' && bracket > 0:
			bracket--
		case depth == 0 && bracket == 0 && s[i] == sep:
			parts = append(parts, s[start:i])
			start = i + 1
		}
	}
	return append(parts, s[start:])
}

// substDefault разворачивает `${VAR:-3000}` и `${VAR-3000}` в значение по умолчанию.
// Для подстановки без умолчания (`${VAR}`, `${VAR:?err}`) номер порта неизвестен — возвращается пустая строка.
func substDefault(s string) string {
	if !strings.HasPrefix(s, "${") || !strings.HasSuffix(s, "}") {
		return s
	}
	body := s[2 : len(s)-1]
	if i := strings.Index(body, ":-"); i >= 0 {
		return body[i+2:]
	}
	if i := strings.Index(body, "-"); i > 0 {
		return body[i+1:]
	}
	return ""
}

// parsePortSpec отвечает, публикуется ли порт на хост, и возвращает порт внутри контейнера.
func parsePortSpec(spec string) (hostPublished bool, containerPort int) {
	s := splitOutsideSubst(spec, '/')[0] // отбрасываем протокол
	parts := splitOutsideSubst(s, ':')
	last := substDefault(parts[len(parts)-1])
	// Диапазон вида 8000-8010 — берём начало.
	if i := strings.Index(last, "-"); i > 0 {
		last = last[:i]
	}
	containerPort, _ = strconv.Atoi(last)
	return len(parts) > 1, containerPort
}

// attachNetworks добавляет сервису подключение к внешним сетям с алиасами,
// сохраняя уже объявленные пользователем сети.
func attachNetworks(svc *yaml.Node, networks, aliases []string) {
	nets := mapGet(svc, "networks")

	// Приводим любую форму записи к mapping: {имя: {aliases: [...]}}.
	normalized := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
	existing := map[string]bool{}

	if nets != nil {
		switch nets.Kind {
		case yaml.SequenceNode:
			for _, n := range nets.Content {
				if n.Value == "" {
					continue
				}
				existing[n.Value] = true
				normalized.Content = append(normalized.Content,
					scalar(n.Value), &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!null", Value: "null"})
			}
		case yaml.MappingNode:
			for i := 0; i+1 < len(nets.Content); i += 2 {
				existing[nets.Content[i].Value] = true
				normalized.Content = append(normalized.Content, nets.Content[i], nets.Content[i+1])
			}
		}
	} else {
		// Сервис не объявлял сети — сохраняем неявную default, иначе связность
		// внутри стека по коротким именам сломается.
		existing["default"] = true
		normalized.Content = append(normalized.Content,
			scalar("default"), &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!null", Value: "null"})
	}

	aliasSeq := &yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq"}
	for _, a := range aliases {
		aliasSeq.Content = append(aliasSeq.Content, scalar(a))
	}

	for _, net := range networks {
		if existing[net] {
			continue
		}
		cfg := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
		cfg.Content = append(cfg.Content, scalar("aliases"), aliasSeq)
		normalized.Content = append(normalized.Content, scalar(net), cfg)
	}

	mapSet(svc, "networks", normalized)
}

// attachEnvFile подмешивает общий .env первым в список env_file сервиса,
// чтобы значения, заданные пользователем явно, имели приоритет.
func attachEnvFile(svc *yaml.Node, path string) {
	seq := &yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq"}
	seq.Content = append(seq.Content, scalar(path))

	if cur := mapGet(svc, "env_file"); cur != nil {
		switch cur.Kind {
		case yaml.ScalarNode:
			if cur.Value != path {
				seq.Content = append(seq.Content, scalar(cur.Value))
			}
		case yaml.SequenceNode:
			for _, n := range cur.Content {
				if n.Kind == yaml.ScalarNode && n.Value == path {
					continue
				}
				seq.Content = append(seq.Content, n)
			}
		}
	}
	mapSet(svc, "env_file", seq)
}

// attachDNS прописывает сервису резолвер кластера. Свой `dns` пользователя не трогаем:
// раз он задан руками, значит, так и задумано.
func attachDNS(svc *yaml.Node, servers []string) {
	if len(servers) == 0 || mapGet(svc, "dns") != nil {
		return
	}
	seq := &yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq"}
	for _, s := range servers {
		seq.Content = append(seq.Content, scalar(s))
	}
	mapSet(svc, "dns", seq)
}

// declareExternalNetworks объявляет сети пространства как внешние на верхнем уровне.
func declareExternalNetworks(root *yaml.Node, networks []string) {
	nets := mapGet(root, "networks")
	if nets == nil || nets.Kind != yaml.MappingNode {
		nets = &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
		mapSet(root, "networks", nets)
	}
	for _, net := range networks {
		if mapGet(nets, net) != nil {
			continue // пользователь описал сеть сам — не трогаем
		}
		cfg := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
		cfg.Content = append(cfg.Content, scalar("external"),
			&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!bool", Value: "true"})
		cfg.Content = append(cfg.Content, scalar("name"), scalar(net))
		nets.Content = append(nets.Content, scalar(net), cfg)
	}
}

// Validate проверяет синтаксис и минимальную структуру compose-файла.
func Validate(source string) ([]ServiceInfo, error) {
	if strings.TrimSpace(source) == "" {
		return nil, fmt.Errorf("compose-файл пуст")
	}
	_, infos, err := Render(source, RenderOptions{})
	if err != nil {
		return nil, err
	}
	if len(infos) == 0 {
		return nil, fmt.Errorf("не описан ни один сервис")
	}
	for _, s := range infos {
		if s.Image == "" && !s.Build {
			return infos, fmt.Errorf("сервис %q: нужно указать image или build", s.Name)
		}
	}
	return infos, nil
}

// ServiceNames возвращает отсортированный список имён сервисов.
func ServiceNames(source string) []string {
	_, infos, err := Render(source, RenderOptions{})
	if err != nil {
		return nil
	}
	out := make([]string, 0, len(infos))
	for _, s := range infos {
		out = append(out, s.Name)
	}
	sort.Strings(out)
	return out
}

// ---------------------------------------------------------------- работа с yaml.Node

func scalar(v string) *yaml.Node {
	return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: v}
}

func mapGet(m *yaml.Node, key string) *yaml.Node {
	if m == nil || m.Kind != yaml.MappingNode {
		return nil
	}
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			return m.Content[i+1]
		}
	}
	return nil
}

func mapSet(m *yaml.Node, key string, val *yaml.Node) {
	if m == nil || m.Kind != yaml.MappingNode {
		return
	}
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			m.Content[i+1] = val
			return
		}
	}
	m.Content = append(m.Content, scalar(key), val)
}

func mapDelete(m *yaml.Node, key string) {
	if m == nil || m.Kind != yaml.MappingNode {
		return
	}
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			m.Content = append(m.Content[:i], m.Content[i+2:]...)
			return
		}
	}
}

func marshalNode(doc *yaml.Node) (string, error) {
	var sb strings.Builder
	enc := yaml.NewEncoder(&sb)
	enc.SetIndent(2)
	if err := enc.Encode(doc); err != nil {
		return "", err
	}
	if err := enc.Close(); err != nil {
		return "", err
	}
	return sb.String(), nil
}

func uniqueNonEmpty(in []string) []string {
	seen := map[string]bool{}
	out := []string{}
	for _, s := range in {
		s = strings.TrimSpace(s)
		if s == "" || seen[s] {
			continue
		}
		seen[s] = true
		out = append(out, s)
	}
	return out
}
