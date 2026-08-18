package nodes

import (
	"context"
	"fmt"
	"strings"

	"github.com/dargen/dockster/internal/dockerx"
)

// Правила ufw помечаются этим комментарием: по нему мы находим и удаляем ровно то,
// что поставили сами, не трогая правила пользователя.
const ufwTag = "dockster"

// runHost выполняет команду в контексте хоста через nsenter в PID 1.
// ufw хранит состояние в файлах системы, поэтому запускать его копию внутри контейнера
// бессмысленно — нужен именно ufw хоста.
func (l *Local) runHost(ctx context.Context, script string) (string, error) {
	image := l.selfImage(ctx)
	if image == "" {
		return "", fmt.Errorf("не удалось определить образ для служебного контейнера")
	}
	wrapped := "nsenter -t 1 -m -u -i -n -p -- /bin/sh -c " + shellQuote(script)
	id, err := l.docker.CreateContainer(ctx, dockerx.ContainerSpec{
		Image:       image,
		Entrypoint:  []string{"/bin/sh", "-c"},
		Cmd:         []string{wrapped},
		NetworkMode: "host",
		PidMode:     "host",
		Privileged:  true,
		Restart:     "no",
		Labels:      map[string]string{"dockster.component": "firewall"},
	})
	if err != nil {
		return "", fmt.Errorf("создание служебного контейнера: %w", err)
	}
	defer func() { _ = l.docker.RemoveContainer(context.WithoutCancel(ctx), id, true, false) }()

	if err := l.docker.StartContainer(ctx, id); err != nil {
		return "", fmt.Errorf("запуск служебного контейнера: %w", err)
	}
	code, err := l.docker.WaitContainer(ctx, id)
	if err != nil {
		return "", err
	}
	out := readLogs(ctx, l, id)
	if code != 0 {
		return out, fmt.Errorf("команда на хосте завершилась с кодом %d: %s", code, strings.TrimSpace(out))
	}
	return out, nil
}

// InstallUFW ставит ufw на хост его же пакетным менеджером.
func (l *Local) InstallUFW(ctx context.Context) (string, error) {
	script := `set -e
if command -v ufw >/dev/null 2>&1; then echo "ufw уже установлен: $(ufw --version 2>/dev/null | head -1)"; exit 0; fi
if command -v apt-get >/dev/null 2>&1; then
  export DEBIAN_FRONTEND=noninteractive
  apt-get update -qq && apt-get install -y -qq ufw
elif command -v dnf >/dev/null 2>&1; then dnf install -y ufw
elif command -v yum >/dev/null 2>&1; then yum install -y ufw
elif command -v apk >/dev/null 2>&1; then apk add --no-cache ufw
elif command -v pacman >/dev/null 2>&1; then pacman -Sy --noconfirm ufw
else echo "не найден поддерживаемый пакетный менеджер"; exit 2
fi
command -v ufw >/dev/null 2>&1 || { echo "ufw не появился после установки"; exit 3; }
echo "ufw установлен: $(ufw --version 2>/dev/null | head -1)"
`
	return l.runHost(ctx, script)
}

// BuildUFWScript собирает команды ufw. Свои прежние правила снимаем по комментарию,
// чужие остаются нетронутыми.
func BuildUFWScript(spec FirewallSpec) string {
	var b strings.Builder
	b.WriteString("set -e\n")
	b.WriteString(`command -v ufw >/dev/null 2>&1 || { echo "ufw не установлен"; exit 4; }` + "\n")
	// Удаляем ровно свои правила: ufw нумерует их, и после каждого удаления номера едут.
	b.WriteString(`while ufw status numbered 2>/dev/null | grep -q "# ` + ufwTag + `"; do
  N=$(ufw status numbered | grep "# ` + ufwTag + `" | head -1 | sed -E 's/^\[[ ]*([0-9]+)\].*/\1/')
  [ -n "$N" ] || break
  yes | ufw delete "$N" >/dev/null
done
`)

	if !spec.Enabled {
		b.WriteString(`echo "firewall: правила Dockster сняты (сам ufw не выключаем)"` + "\n")
		return b.String()
	}

	add := func(args string) {
		b.WriteString("ufw " + args + " comment '" + ufwTag + "' >/dev/null\n")
	}
	for _, src := range spec.Bypass {
		src = strings.TrimSpace(src)
		if src == "" {
			continue
		}
		add("allow from " + shellQuote(src))
	}
	for _, p := range spec.KeepPorts {
		if p > 0 && p <= 65535 {
			add(fmt.Sprintf("allow %d/tcp", p))
		}
	}
	// Транзит между приватной сетью и docker-мостами: без него кластерные сети
	// заканчиваются на своём узле.
	if spec.ForwardWG {
		iface := strings.TrimSpace(spec.WGInterface)
		if iface == "" {
			iface = DefaultWGInterface
		}
		add("route allow in on " + shellQuote(iface))
		add("route allow out on " + shellQuote(iface))
	}
	for _, r := range spec.Rules {
		action := "allow"
		if strings.EqualFold(r.Action, "deny") {
			action = "deny"
		}
		proto := strings.ToLower(strings.TrimSpace(r.Proto))
		port := strings.ReplaceAll(strings.TrimSpace(r.Port), ":", "-")
		src := strings.TrimSpace(r.Source)

		switch {
		case src != "" && port != "":
			cmd := action + " from " + shellQuote(src) + " to any port " + shellQuote(port)
			if proto == "tcp" || proto == "udp" {
				cmd += " proto " + proto
			}
			add(cmd)
		case src != "":
			add(action + " from " + shellQuote(src))
		case port != "":
			if proto == "tcp" || proto == "udp" {
				add(action + " " + shellQuote(port+"/"+proto))
			} else {
				add(action + " " + shellQuote(port))
			}
		}
	}

	if strings.EqualFold(spec.DefaultIncoming, "deny") {
		b.WriteString("ufw default deny incoming >/dev/null\n")
	} else {
		b.WriteString("ufw default allow incoming >/dev/null\n")
	}
	b.WriteString("yes | ufw enable >/dev/null\n")
	b.WriteString(`echo "firewall: применено через ufw"` + "\n")
	return b.String()
}

// ufwStatusScript отдаёт состояние ufw хоста.
func ufwStatusScript() string {
	return `command -v ufw >/dev/null 2>&1 || { echo '__NOUFW__'; exit 0; }
echo '__CHAIN__'
ufw status numbered 2>/dev/null | grep "# ` + ufwTag + `" || echo '(правил Dockster нет)'
echo '__HOOK__'
ufw status 2>/dev/null | head -1 | grep -qi active && echo yes || echo no
echo '__UFW__'
ufw status 2>/dev/null | head -3
`
}
