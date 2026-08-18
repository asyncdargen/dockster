package core

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/dargen/dockster/internal/sshx"
	"github.com/dargen/dockster/internal/store"
)

// Узел поднимается одним и тем же скриптом — что при ручной установке (пользователь
// копирует его в терминал), что при установке по SSH (скрипт скармливается машине
// через ssh). Одна дорога, а не две расходящиеся.

// BootstrapOptions — параметры скрипта установки агента.
type BootstrapOptions struct {
	Token     string
	Image     string
	Port      int
	DataDir   string
	Network   string
	Container string
	MasterURL string
}

// BootstrapInfo — скрипт и то, что понадобится вставить в панель.
type BootstrapInfo struct {
	Script    string `json:"script"`
	Token     string `json:"token"`
	Image     string `json:"image"`
	Port      int    `json:"port"`
	DataDir   string `json:"data_dir"`
	Container string `json:"container"`
	// Command — короткий вариант для машины, где docker уже есть.
	Command string `json:"command"`
}

const defaultAgentContainer = "dockster-agent"
const defaultAgentDataDir = "/opt/dockster/data"

func (e *Engine) bootstrapDefaults(in BootstrapOptions) BootstrapOptions {
	s := e.db.Settings()
	if strings.TrimSpace(in.Token) == "" {
		in.Token = randomToken()
	}
	if strings.TrimSpace(in.Image) == "" {
		in.Image = strings.TrimSpace(s.NodeImage)
	}
	if in.Image == "" {
		in.Image = store.DefaultNodeImage
	}
	if in.Port <= 0 {
		in.Port = s.AgentPort
	}
	if in.Port <= 0 {
		in.Port = store.DefaultAgentPort
	}
	if strings.TrimSpace(in.DataDir) == "" {
		in.DataDir = defaultAgentDataDir
	}
	if strings.TrimSpace(in.Network) == "" {
		in.Network = s.SharedNetwork
	}
	if in.Network == "" {
		in.Network = "dockster_shared"
	}
	if strings.TrimSpace(in.Container) == "" {
		in.Container = defaultAgentContainer
	}
	return in
}

// NodeBootstrap собирает скрипт полной установки узла: докер, сеть, образ, контейнер агента.
func (e *Engine) NodeBootstrap(in BootstrapOptions) BootstrapInfo {
	o := e.bootstrapDefaults(in)
	return BootstrapInfo{
		Script:    bootstrapScript(o),
		Token:     o.Token,
		Image:     o.Image,
		Port:      o.Port,
		DataDir:   o.DataDir,
		Container: o.Container,
		Command:   agentRunCommand(o),
	}
}

// agentRunCommand — та же установка одной командой, для машины с готовым докером.
func agentRunCommand(o BootstrapOptions) string {
	return fmt.Sprintf(`docker run -d --name %s --restart unless-stopped \
  -e DOCKSTER_ROLE=agent \
  -e DOCKSTER_AGENT_TOKEN=%s \
  -e DOCKSTER_DATA=%s \
  -v /var/run/docker.sock:/var/run/docker.sock \
  -v %s:%s \
  --network %s \
  -p %d:8080 \
  %s`, o.Container, o.Token, o.DataDir, o.DataDir, o.DataDir, o.Network, o.Port, o.Image)
}

// bootstrapScript печатает в конце адрес и токен: их достаточно вставить в панель.
func bootstrapScript(o BootstrapOptions) string {
	master := o.MasterURL
	return fmt.Sprintf(`#!/bin/sh
# Установка узла Dockster. Запускать от root:
#   curl -fsSL <адрес скрипта> | sh   —  или просто вставить целиком в терминал.
set -e

TOKEN='%s'
IMAGE='%s'
PORT='%d'
DATA='%s'
NET='%s'
NAME='%s'
MASTER='%s'

say() { printf '\n\033[1m%%s\033[0m\n' "$1"; }

if [ "$(id -u)" != "0" ]; then
  echo "Нужны права root: запустите через sudo."
  exit 1
fi

say "1/5 Docker"
if command -v docker >/dev/null 2>&1; then
  echo "уже установлен: $(docker --version)"
else
  echo "ставим по официальному скрипту get.docker.com"
  if command -v curl >/dev/null 2>&1; then
    curl -fsSL https://get.docker.com | sh
  elif command -v wget >/dev/null 2>&1; then
    wget -qO- https://get.docker.com | sh
  else
    echo "нет ни curl, ни wget — поставьте любой из них и повторите"
    exit 1
  fi
fi
systemctl enable --now docker >/dev/null 2>&1 || service docker start >/dev/null 2>&1 || true
docker info >/dev/null 2>&1 || { echo "docker не отвечает"; exit 1; }

say "2/5 Каталог данных и сеть"
# Путь внутри контейнера обязан совпадать с путём на хосте: иначе относительные
# bind-mount'ы стеков не разрешатся докер-демоном.
mkdir -p "$DATA"
docker network inspect "$NET" >/dev/null 2>&1 || docker network create "$NET" >/dev/null
echo "данные: $DATA, сеть: $NET"

say "3/5 Образ $IMAGE"
docker pull "$IMAGE"

say "4/5 Контейнер агента"
docker rm -f "$NAME" >/dev/null 2>&1 || true
docker run -d --name "$NAME" --restart unless-stopped \
  -e DOCKSTER_ROLE=agent \
  -e DOCKSTER_AGENT_TOKEN="$TOKEN" \
  -e DOCKSTER_DATA="$DATA" \
  -e DOCKSTER_MASTER_URL="$MASTER" \
  -v /var/run/docker.sock:/var/run/docker.sock \
  -v "$DATA:$DATA" \
  --network "$NET" \
  -p "$PORT:8080" \
  "$IMAGE" >/dev/null

say "5/5 Проверка"
i=0
while [ $i -lt 30 ]; do
  if wget -qO- "http://127.0.0.1:$PORT/healthz" >/dev/null 2>&1 ||
     curl -fsS "http://127.0.0.1:$PORT/healthz" >/dev/null 2>&1; then
    break
  fi
  i=$((i+1)); sleep 1
done
if [ $i -ge 30 ]; then
  echo "агент не ответил за 30 секунд, смотрите: docker logs $NAME"
  exit 1
fi

ADDR=$(curl -fsS --max-time 5 https://api.ipify.org 2>/dev/null || true)
[ -n "$ADDR" ] || ADDR=$(hostname -I 2>/dev/null | awk '{print $1}')
[ -n "$ADDR" ] || ADDR=$(hostname)

echo
echo "======================================================"
echo " Узел готов. Вставьте это в панель Dockster:"
echo
echo "   Адрес:  http://$ADDR:$PORT"
echo "   Токен:  $TOKEN"
echo
echo " Проверить:  docker logs -f %s"
echo "======================================================"
`, o.Token, o.Image, o.Port, o.DataDir, o.Network, o.Container, master, o.Container)
}

// ---------------------------------------------------------------- установка по SSH

// ProvisionInput — установка узла на машину по SSH в один клик.
type ProvisionInput struct {
	Name        string `json:"name"`
	Description string `json:"description"`

	Host    string `json:"host"`
	SSHPort int    `json:"ssh_port"`
	User    string `json:"user"`
	// Auth: password | key | managed (ключ самой панели).
	Auth       string `json:"auth"`
	Password   string `json:"password"`
	PrivateKey string `json:"private_key"`
	Passphrase string `json:"passphrase"`
	// SaveCredentials сохраняет доступ у узла — чтобы позже переустановить или обновить.
	SaveCredentials bool `json:"save_credentials"`

	// AgentPort — порт, который агент займёт на машине; Endpoint переопределяет
	// адрес, по которому мастер будет к нему обращаться (например, адрес в VPN).
	AgentPort int    `json:"agent_port"`
	Endpoint  string `json:"endpoint"`
	Token     string `json:"token"`
	Image     string `json:"image"`

	WGEnabled  bool   `json:"wg_enabled"`
	WGEndpoint string `json:"wg_endpoint"`
	WGPort     int    `json:"wg_port"`
}

// ProvisionResult — что получилось.
type ProvisionResult struct {
	Node     *store.Node `json:"node"`
	Log      []string    `json:"log"`
	HostKey  string      `json:"host_key"`
	Endpoint string      `json:"endpoint"`
}

// ProvisionNode ставит на машину докер и агента, а затем добавляет её в кластер.
func (e *Engine) ProvisionNode(ctx context.Context, in ProvisionInput) (*ProvisionResult, error) {
	if strings.TrimSpace(in.Name) == "" {
		return nil, ErrBadRequest("укажите название узла")
	}
	host := strings.TrimSpace(in.Host)
	if host == "" {
		return nil, ErrBadRequest("укажите адрес машины")
	}
	user := strings.TrimSpace(in.User)
	if user == "" {
		user = "root"
	}
	if in.SSHPort <= 0 {
		in.SSHPort = 22
	}

	target := sshx.Target{
		Host: host, Port: in.SSHPort, User: user, Passphrase: in.Passphrase,
	}
	switch in.Auth {
	case sshx.AuthPassword, "":
		if in.Password == "" {
			return nil, ErrBadRequest("укажите пароль для SSH")
		}
		in.Auth = sshx.AuthPassword
		target.Password = in.Password
	case sshx.AuthKey:
		if strings.TrimSpace(in.PrivateKey) == "" {
			return nil, ErrBadRequest("вставьте приватный ключ")
		}
		target.PrivateKey = in.PrivateKey
	case sshx.AuthManaged:
		id := e.db.SSHIdentity()
		if strings.TrimSpace(id.PrivateKey) == "" {
			return nil, ErrBadRequest("ключ Dockster ещё не создан — сгенерируйте его в настройках")
		}
		target.PrivateKey = id.PrivateKey
	default:
		return nil, ErrBadRequest("способ входа: password, key или managed")
	}

	boot := e.NodeBootstrap(BootstrapOptions{
		Token: in.Token, Image: in.Image, Port: in.AgentPort,
		MasterURL: e.masterURL(),
	})

	res := &ProvisionResult{Log: []string{}}
	logLine := func(line string) { res.Log = append(res.Log, line) }

	logLine(fmt.Sprintf("Подключаемся к %s@%s:%d", user, host, in.SSHPort))
	dialCtx, cancel := context.WithTimeout(ctx, 45*time.Second)
	cli, err := sshx.Dial(dialCtx, target)
	cancel()
	if err != nil {
		return nil, ErrBadRequest(err.Error())
	}
	defer cli.Close()
	res.HostKey = cli.HostKey
	logLine("Ключ сервера: " + cli.HostKey)

	runCtx, cancelRun := context.WithTimeout(ctx, 15*time.Minute)
	defer cancelRun()
	if err := cli.Run(runCtx, boot.Script, logLine); err != nil {
		return nil, ErrBadRequest("установка не удалась: " + err.Error())
	}

	endpoint := strings.TrimSpace(in.Endpoint)
	if endpoint == "" {
		endpoint = fmt.Sprintf("http://%s:%d", host, boot.Port)
	}
	res.Endpoint = endpoint
	logLine("Добавляем узел в кластер: " + endpoint)

	wg := in.WGEnabled
	node, err := e.cluster.CreateNode(ctx, NodeInput{
		Name: in.Name, Description: in.Description, Endpoint: endpoint, Token: boot.Token,
		WGEnabled: &wg, WGEndpoint: in.WGEndpoint, WGPort: in.WGPort,
	})
	if err != nil {
		return nil, fmt.Errorf("узел установлен, но добавить его не вышло: %w", err)
	}

	// Доступ к машине сохраняем только по явной просьбе: пароль в базе — не мелочь.
	node.SSHHost, node.SSHPort, node.SSHUser, node.SSHAuth = host, in.SSHPort, user, in.Auth
	if in.SaveCredentials {
		switch in.Auth {
		case sshx.AuthPassword:
			node.SSHPassword = in.Password
		case sshx.AuthKey:
			node.SSHKey = in.PrivateKey
		}
	} else if in.Auth != sshx.AuthManaged {
		node.SSHAuth = ""
	}
	if err := e.db.UpdateNode(node); err != nil {
		logLine("! Не удалось сохранить данные доступа: " + err.Error())
	}

	if node.WGEnabled {
		logLine("Раздаём конфигурацию приватной сети")
		if err := e.cluster.ApplyMesh(ctx, logLine); err != nil {
			logLine("! Приватная сеть: " + err.Error())
		}
	}
	e.cluster.Probe(ctx, node)
	fresh, err := e.db.GetNode(node.ID)
	if err != nil {
		fresh = node
	}
	res.Node = fresh
	logLine("✓ Узел «" + fresh.Name + "» добавлен")
	return res, nil
}

// masterURL — подсказка агенту, откуда им управляют. Чисто информационная.
func (e *Engine) masterURL() string {
	if v := strings.TrimSpace(e.cfg.MasterURL); v != "" {
		return v
	}
	if v := strings.TrimSpace(e.db.Settings().PanelHostname); v != "" {
		return "https://" + v
	}
	return ""
}

// ---------------------------------------------------------------- ключ панели

// SSHKeyInfo — публичная часть ключа Dockster.
type SSHKeyInfo struct {
	PublicKey   string `json:"public_key"`
	Fingerprint string `json:"fingerprint"`
	Comment     string `json:"comment"`
	CreatedAt   string `json:"created_at"`
	Exists      bool   `json:"exists"`
}

func (e *Engine) SSHKey() SSHKeyInfo {
	id := e.db.SSHIdentity()
	info := SSHKeyInfo{
		PublicKey: id.PublicKey, Comment: id.Comment,
		Exists: strings.TrimSpace(id.PrivateKey) != "",
	}
	if !id.CreatedAt.IsZero() {
		info.CreatedAt = id.CreatedAt.Format(time.RFC3339)
	}
	if info.PublicKey != "" {
		info.Fingerprint = sshx.Fingerprint(info.PublicKey)
	}
	return info
}

// GenerateSSHKey заводит новую ключевую пару панели. Старый ключ при этом теряется,
// поэтому вызывающий должен спросить подтверждение.
func (e *Engine) GenerateSSHKey() (SSHKeyInfo, error) {
	comment := "dockster"
	priv, pub, err := sshx.GenerateKey(comment)
	if err != nil {
		return SSHKeyInfo{}, err
	}
	if err := e.db.SaveSSHIdentity(store.SSHIdentity{
		PublicKey: pub, PrivateKey: priv, Comment: comment, CreatedAt: time.Now(),
	}); err != nil {
		return SSHKeyInfo{}, err
	}
	return e.SSHKey(), nil
}
