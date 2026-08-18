package core

import (
	"context"
	"encoding/base64"
	"fmt"
	"strings"
	"time"

	"github.com/dargen/dockster/internal/sshx"
	"github.com/dargen/dockster/internal/store"
)

// Управление SSH-доступом на машинах узлов.
//
// Задача одна: сделать так, чтобы на сервер пускали только по перечисленным в панели
// ключам. Порядок шагов выбран из соображения «потерять доступ нельзя»: сначала ключи
// оказываются в authorized_keys, машина сама подтверждает, что они там, и только потом
// выключается вход по паролю. Свои строки Dockster помечает комментарием
// `# dockster:<id>` — чужие ключи не трогаются ни при раскладке, ни при отключении.

// SSHAccessResult — результат применения политики доступа на одной машине.
type SSHAccessResult struct {
	NodeID  int64    `json:"node_id"`
	Node    string   `json:"node"`
	Managed bool     `json:"managed"`
	Log     []string `json:"log"`
	Error   string   `json:"error,omitempty"`
}

// dockerSSHMarker — префикс комментария, по которому узнаются строки Dockster.
const dockerSSHMarker = "# dockster:"

// sshdDropIn — отдельный файл конфигурации sshd; основной конфиг правится только,
// если каталога drop-in на машине нет.
const sshdDropIn = "/etc/ssh/sshd_config.d/99-dockster.conf"

// ApplyNodeSSH приводит SSH на машине узла в состояние, заданное флагом manage_ssh,
// и возвращает подробный лог — им пользуется кнопка «Применить» в интерфейсе.
func (e *Engine) ApplyNodeSSH(ctx context.Context, id int64) (*SSHAccessResult, error) {
	n, err := e.db.GetNode(id)
	if err != nil {
		return nil, err
	}
	res := &SSHAccessResult{NodeID: n.ID, Node: n.Name, Managed: n.ManageSSH}
	err = e.applySSHAccess(ctx, n, func(line string) { res.Log = append(res.Log, line) })
	if err != nil {
		res.Error = err.Error()
		_ = e.db.SetNodeError(n.ID, "SSH-доступ: "+err.Error())
		return res, nil
	}
	if res.Log == nil {
		res.Log = []string{}
	}
	return res, nil
}

// SyncManagedSSH раскладывает актуальный набор ключей по всем узлам, которыми Dockster
// управляет. Вызывается после правки списка ключей, поэтому ошибки не всплывают в ответ
// запроса, а оседают в last_error узла.
func (e *Engine) SyncManagedSSH(ctx context.Context) {
	list, err := e.db.ManagedSSHNodes()
	if err != nil {
		e.log.Printf("SSH-доступ: не удалось получить узлы: %v", err)
		return
	}
	for _, n := range list {
		c, cancel := context.WithTimeout(ctx, 2*time.Minute)
		err := e.applySSHAccess(c, n, nil)
		cancel()
		if err != nil {
			e.log.Printf("SSH-доступ на узле %s: %v", n.Name, err)
			_ = e.db.SetNodeError(n.ID, "SSH-доступ: "+err.Error())
		}
	}
}

// SyncManagedSSHAsync запускает раскладку ключей в фоне: правка списка ключей в
// настройках не должна ждать обхода всех машин.
func (e *Engine) SyncManagedSSHAsync() {
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
		defer cancel()
		e.SyncManagedSSH(ctx)
	}()
}

// ApplyNodeSSHAsync применяет политику к одному узлу в фоне — так переключение флага
// в форме узла не держит запрос открытым несколько десятков секунд.
func (e *Engine) ApplyNodeSSHAsync(id int64) {
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
		defer cancel()
		if _, err := e.ApplyNodeSSH(ctx, id); err != nil {
			e.log.Printf("SSH-доступ на узле %d: %v", id, err)
		}
	}()
}

// applySSHAccess выполняет всю работу на одной машине.
func (e *Engine) applySSHAccess(ctx context.Context, n *store.Node, log func(string)) error {
	logf := func(format string, a ...any) {
		if log != nil {
			log(fmt.Sprintf(format, a...))
		}
	}
	if strings.TrimSpace(n.SSHHost) == "" || strings.TrimSpace(n.SSHUser) == "" {
		return ErrBadRequest("у узла не сохранён доступ по SSH — укажите адрес, пользователя и способ входа")
	}

	script := ""
	if n.ManageSSH {
		keys, err := e.managedKeys()
		if err != nil {
			return err
		}
		logf("Ключей к раскладке: %d", len(keys))
		script = enableSSHScript(n.SSHUser, keys)
	} else {
		script = disableSSHScript(n.SSHUser)
	}

	target, err := e.nodeSSHTarget(n)
	if err != nil {
		return err
	}
	logf("Подключаемся к %s@%s:%d", target.User, target.Host, target.Port)
	dialCtx, cancel := context.WithTimeout(ctx, 45*time.Second)
	cli, err := sshx.Dial(dialCtx, target)
	cancel()
	if err != nil {
		return err
	}
	defer cli.Close()

	runCtx, cancelRun := context.WithTimeout(ctx, 3*time.Minute)
	defer cancelRun()
	if err := cli.Run(runCtx, script, log); err != nil {
		return err
	}

	// Пароль на машине больше не принимается, а в базе узла он остался бы единственным
	// способом входа — переводим узел на ключ панели, который только что туда лёг.
	if n.ManageSSH && n.SSHAuth == sshx.AuthPassword {
		n.SSHAuth, n.SSHPassword = sshx.AuthManaged, ""
		if err := e.db.UpdateNode(n); err != nil {
			return fmt.Errorf("не удалось переключить узел на ключ панели: %w", err)
		}
		logf("Узел переведён на вход по ключу Dockster")
	}
	if n.LastError != "" {
		_ = e.db.SetNodeError(n.ID, "")
	}
	return nil
}

// managedKeys собирает строки для authorized_keys: ключи пользователя из настроек плюс
// собственный ключ панели. Без него Dockster после выключения пароля потерял бы машину,
// поэтому при отсутствии ключа он создаётся здесь же.
func (e *Engine) managedKeys() ([]string, error) {
	var out []string
	for _, k := range e.db.SSHKeys() {
		key := strings.TrimSpace(k.Key)
		if key == "" {
			continue
		}
		out = append(out, key+" "+k.Marker())
	}

	id := e.db.SSHIdentity()
	if strings.TrimSpace(id.PublicKey) == "" {
		info, err := e.GenerateSSHKey()
		if err != nil {
			return nil, fmt.Errorf("ключ панели не создан: %w", err)
		}
		id.PublicKey = info.PublicKey
	}
	out = append(out, strings.TrimSpace(id.PublicKey)+" "+dockerSSHMarker+"panel")

	if len(out) == 0 {
		return nil, ErrBadRequest("нет ни одного публичного ключа — добавьте ключ в настройках")
	}
	return out, nil
}

// nodeSSHTarget собирает параметры подключения к машине узла.
func (e *Engine) nodeSSHTarget(n *store.Node) (sshx.Target, error) {
	t := sshx.Target{
		Host: strings.TrimSpace(n.SSHHost),
		Port: n.SSHPort,
		User: strings.TrimSpace(n.SSHUser),
	}
	if t.Port <= 0 {
		t.Port = 22
	}
	switch n.SSHAuth {
	case sshx.AuthPassword:
		if n.SSHPassword == "" {
			return t, ErrBadRequest("у узла не сохранён пароль SSH")
		}
		t.Password = n.SSHPassword
	case sshx.AuthKey:
		if strings.TrimSpace(n.SSHKey) == "" {
			return t, ErrBadRequest("у узла не сохранён приватный ключ SSH")
		}
		t.PrivateKey = n.SSHKey
	case sshx.AuthManaged:
		id := e.db.SSHIdentity()
		if strings.TrimSpace(id.PrivateKey) == "" {
			return t, ErrBadRequest("ключ Dockster ещё не создан — сгенерируйте его в настройках")
		}
		t.PrivateKey = id.PrivateKey
	default:
		return t, ErrBadRequest("у узла не выбран способ входа по SSH")
	}
	return t, nil
}

// ---------------------------------------------------------------- скрипты

// sshdManagedConfig — то, ради чего всё затевается: вход только по ключам.
const sshdManagedConfig = `PasswordAuthentication no
ChallengeResponseAuthentication no
KbdInteractiveAuthentication no
PubkeyAuthentication yes`

// sshCommon — общая часть скриптов: поиск домашнего каталога, перезапуск sshd и
// снятие правок Dockster с конфигурации.
const sshCommon = `
say() { printf '%s\n' "$1"; }

home_dir() {
  h=$(getent passwd "$DUSER" 2>/dev/null | cut -d: -f6)
  [ -n "$h" ] || h=$(awk -F: -v u="$DUSER" '$1==u{print $6}' /etc/passwd 2>/dev/null)
  printf '%s' "$h"
}

# Первое встреченное значение в sshd_config побеждает, поэтому прежние директивы
# приходится закомментировать — иначе наш блок в конце файла ничего не изменит.
comment_main() {
  for k in PasswordAuthentication ChallengeResponseAuthentication KbdInteractiveAuthentication PubkeyAuthentication; do
    sed -i "s/^[[:space:]]*$k[[:space:]]/#dockster: &/" /etc/ssh/sshd_config
  done
}

restore_main() {
  sed -i 's/^#dockster: //' /etc/ssh/sshd_config
  sed -i '/^# BEGIN dockster$/,/^# END dockster$/d' /etc/ssh/sshd_config
}

reload_sshd() {
  if command -v systemctl >/dev/null 2>&1; then
    systemctl reload sshd 2>/dev/null && return 0
    systemctl reload ssh 2>/dev/null && return 0
    systemctl restart sshd 2>/dev/null && return 0
    systemctl restart ssh 2>/dev/null && return 0
  fi
  if command -v rc-service >/dev/null 2>&1; then
    rc-service sshd restart 2>/dev/null && return 0
  fi
  if command -v service >/dev/null 2>&1; then
    service ssh reload 2>/dev/null && return 0
    service sshd reload 2>/dev/null && return 0
    service ssh restart 2>/dev/null && return 0
    service sshd restart 2>/dev/null && return 0
  fi
  # Совсем без init-системы остаётся послать сигнал самому демону.
  pkill -HUP -x sshd 2>/dev/null && return 0
  return 1
}

check_config() {
  for b in /usr/sbin/sshd /usr/local/sbin/sshd sshd; do
    if command -v "$b" >/dev/null 2>&1; then
      "$b" -t && return 0
      return 1
    fi
  done
  return 0
}
`

// enableSSHScript раскладывает ключи и выключает вход по паролю.
// Пароль выключается только после того, как машина подтвердила наличие ключей в файле:
// иначе единственным итогом стала бы потеря доступа к серверу.
func enableSSHScript(user string, keys []string) string {
	blob := strings.Join(keys, "\n") + "\n"
	encoded := base64.StdEncoding.EncodeToString([]byte(blob))
	return fmt.Sprintf(`#!/bin/sh
set -e
DUSER='%s'
KEYS='%s'
MARK='%s'
DROPIN='%s'
%s

home=$(home_dir)
[ -n "$home" ] || { say "не удалось определить домашний каталог пользователя $DUSER"; exit 1; }

mkdir -p "$home/.ssh"
chmod 700 "$home/.ssh"
ak="$home/.ssh/authorized_keys"
[ -f "$ak" ] || : > "$ak"
tmp="$ak.dockster"

: > "$tmp"
# Чужие ключи переносим как есть, свои заменяем целиком на актуальный набор.
grep -v "$MARK" "$ak" >> "$tmp" 2>/dev/null || true
printf '%%s' "$KEYS" | base64 -d >> "$tmp"

n=$(grep -c "$MARK" "$tmp" 2>/dev/null || true)
if [ "${n:-0}" -lt 1 ]; then
  rm -f "$tmp"
  say "ключи не записались — вход по паролю оставлен включённым"
  exit 1
fi
# Через cat, а не mv: у файла остаются прежние владелец и права.
cat "$tmp" > "$ak"
rm -f "$tmp"
chmod 600 "$ak"
chown "$DUSER" "$ak" 2>/dev/null || true
chown "$DUSER" "$home/.ssh" 2>/dev/null || true

n=$(grep -c "$MARK" "$ak" 2>/dev/null || true)
if [ "${n:-0}" -lt 1 ]; then
  say "в authorized_keys нет ни одного ключа Dockster — пароль не выключаем"
  exit 1
fi
say "ключей Dockster в $ak: $n"

[ -f /etc/ssh/sshd_config ] || { say "не найден /etc/ssh/sshd_config"; exit 1; }
cp /etc/ssh/sshd_config /etc/ssh/sshd_config.dockster.bak

if [ -d /etc/ssh/sshd_config.d ]; then
  printf '%%s\n' "# Файл создан Dockster: вход на машину только по ключам." > "$DROPIN"
  printf '%%s\n' '%s' >> "$DROPIN"
  chmod 644 "$DROPIN"
  say "конфигурация записана в $DROPIN"
else
  rm -f "$DROPIN" 2>/dev/null || true
  say "каталога sshd_config.d нет — правим основной конфиг"
fi

# Основной конфиг правим в любом случае: drop-in подключается не везде, а прежние
# директивы в начале файла всё равно перебили бы наши.
restore_main
comment_main
{
  echo "# BEGIN dockster"
  printf '%%s\n' '%s'
  echo "# END dockster"
} >> /etc/ssh/sshd_config

if ! check_config; then
  say "конфигурация sshd не прошла проверку — возвращаем прежнюю"
  cp /etc/ssh/sshd_config.dockster.bak /etc/ssh/sshd_config
  rm -f "$DROPIN" 2>/dev/null || true
  exit 1
fi
if reload_sshd; then
  say "sshd перезапущен: вход по паролю выключен"
else
  say "не удалось перезапустить sshd — перезапустите его вручную"
  exit 1
fi
`, user, encoded, dockerSSHMarker, sshdDropIn, sshCommon, sshdManagedConfig, sshdManagedConfig)
}

// disableSSHScript возвращает вход по паролю и убирает ключи, которые клал Dockster.
// Чужие ключи остаются: пользователь мог положить их сам, и стирать их мы не вправе.
func disableSSHScript(user string) string {
	return fmt.Sprintf(`#!/bin/sh
set -e
DUSER='%s'
MARK='%s'
DROPIN='%s'
%s

rm -f "$DROPIN" 2>/dev/null || true
if [ -f /etc/ssh/sshd_config ]; then
  cp /etc/ssh/sshd_config /etc/ssh/sshd_config.dockster.bak
  restore_main
  if ! check_config; then
    say "конфигурация sshd не прошла проверку — возвращаем прежнюю"
    cp /etc/ssh/sshd_config.dockster.bak /etc/ssh/sshd_config
    exit 1
  fi
fi

home=$(home_dir)
if [ -n "$home" ] && [ -f "$home/.ssh/authorized_keys" ]; then
  ak="$home/.ssh/authorized_keys"
  tmp="$ak.dockster"
  grep -v "$MARK" "$ak" > "$tmp" 2>/dev/null || : > "$tmp"
  cat "$tmp" > "$ak"
  rm -f "$tmp"
  say "ключи Dockster убраны из $ak, чужие оставлены"
fi

if reload_sshd; then
  say "sshd перезапущен: вход по паролю снова разрешён настройками системы"
else
  say "не удалось перезапустить sshd — перезапустите его вручную"
  exit 1
fi
`, user, dockerSSHMarker, sshdDropIn, sshCommon)
}
