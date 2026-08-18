package core

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/dargen/dockster/internal/config"
)

// Проверка актуальной версии Dockster.
//
// Образ и репозиторий могут быть закрытыми, поэтому источников два: релизы GitHub и
// теги реестра. Учётные данные берутся из уже настроенных реестров — отдельного места
// для токена заводить незачем. Ответ кэшируется: узнавать версию чаще раза в полчаса
// смысла нет, а список узлов не должен ждать сети вовсе.

const (
	versionRepo     = "asyncdargen/dockster"
	versionImage    = "asyncdargen/dockster"
	versionRegistry = "ghcr.io"
	versionTTL      = 30 * time.Minute
	versionTimeout  = 10 * time.Second
)

// VersionInfo — что известно о версиях: своя, последняя доступная и откуда она взялась.
type VersionInfo struct {
	Current   string     `json:"current"`
	Latest    string     `json:"latest"`
	Outdated  bool       `json:"outdated"`
	Source    string     `json:"source,omitempty"`
	Error     string     `json:"error,omitempty"`
	CheckedAt *time.Time `json:"checked_at,omitempty"`
}

type versionCache struct {
	mu        sync.Mutex
	latest    string
	source    string
	err       string
	checkedAt time.Time
	fetching  bool
}

var latestVersion versionCache

// VersionInfo отдаёт состояние по кэшу и, если он протух, поднимает обновление в фоне.
// Так список узлов никогда не ждёт сети: в худшем случае он покажет прошлый ответ.
func (e *Engine) VersionInfo(ctx context.Context, refresh bool) VersionInfo {
	latest, source, errMsg, checked := latestVersion.read()
	if refresh || checked.IsZero() || time.Since(checked) > versionTTL {
		if refresh {
			e.refreshLatestVersion(ctx)
			latest, source, errMsg, checked = latestVersion.read()
		} else {
			e.refreshLatestVersionAsync()
		}
	}

	info := VersionInfo{
		Current: config.Version, Latest: latest, Source: source, Error: errMsg,
		Outdated: versionNewer(latest, config.Version),
	}
	if !checked.IsZero() {
		t := checked
		info.CheckedAt = &t
	}
	return info
}

func (c *versionCache) read() (latest, source, errMsg string, checked time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.latest, c.source, c.err, c.checkedAt
}

func (c *versionCache) write(latest, source, errMsg string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	// Неудачную попытку кэшируем тоже: недоступный реестр не должен превращаться
	// в поток запросов из каждого открытия списка узлов.
	if latest != "" || errMsg != "" {
		c.latest, c.source, c.err = latest, source, errMsg
		c.checkedAt = time.Now()
	}
}

func (e *Engine) refreshLatestVersionAsync() {
	latestVersion.mu.Lock()
	if latestVersion.fetching {
		latestVersion.mu.Unlock()
		return
	}
	latestVersion.fetching = true
	latestVersion.mu.Unlock()

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), versionTimeout*3)
		defer cancel()
		e.refreshLatestVersion(ctx)
		latestVersion.mu.Lock()
		latestVersion.fetching = false
		latestVersion.mu.Unlock()
	}()
}

// refreshLatestVersion опрашивает источники по очереди: первый ответивший выигрывает.
func (e *Engine) refreshLatestVersion(ctx context.Context) {
	user, pass := e.registryCreds(versionRegistry)

	if v, err := githubLatestRelease(ctx, pass); err == nil && v != "" {
		latestVersion.write(v, "github", "")
		return
	} else if err != nil {
		e.log.Printf("проверка версии (github): %v", err)
	}

	v, err := registryLatestTag(ctx, user, pass)
	if err != nil {
		latestVersion.write("", "", err.Error())
		e.log.Printf("проверка версии (ghcr): %v", err)
		return
	}
	latestVersion.write(v, "ghcr", "")
}

// registryCreds достаёт логин и пароль реестра из настроек: для ghcr это токен GitHub,
// он же годится и для API релизов.
func (e *Engine) registryCreds(host string) (string, string) {
	for _, r := range e.db.Registries() {
		u := strings.ToLower(strings.TrimSpace(r.URL))
		u = strings.TrimPrefix(strings.TrimPrefix(u, "https://"), "http://")
		if strings.HasPrefix(u, host) {
			return r.Username, r.Password
		}
	}
	return "", ""
}

func versionHTTPClient() *http.Client {
	return &http.Client{Timeout: versionTimeout}
}

// githubLatestRelease спрашивает последний релиз репозитория. Без токена работает
// только для публичного репозитория — это нормально, дальше есть реестр.
func githubLatestRelease(ctx context.Context, token string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet,
		"https://api.github.com/repos/"+versionRepo+"/releases/latest", nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := versionHTTPClient().Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("ответ %d", resp.StatusCode)
	}
	var body struct {
		TagName string `json:"tag_name"`
		Draft   bool   `json:"draft"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		return "", err
	}
	if body.Draft {
		return "", fmt.Errorf("последний релиз черновой")
	}
	return normalizeVersion(body.TagName), nil
}

// registryLatestTag берёт список тегов образа и выбирает старший по версии.
// Токен реестра выдаётся тем же эндпоинтом и для анонимного доступа, и по логину.
func registryLatestTag(ctx context.Context, user, pass string) (string, error) {
	tokenURL := fmt.Sprintf("https://%s/token?service=%s&scope=%s",
		versionRegistry, versionRegistry,
		url.QueryEscape("repository:"+versionImage+":pull"))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, tokenURL, nil)
	if err != nil {
		return "", err
	}
	if pass != "" {
		if user == "" {
			user = "dockster"
		}
		req.SetBasicAuth(user, pass)
	}
	client := versionHTTPClient()
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	var tok struct {
		Token string `json:"token"`
	}
	err = json.NewDecoder(resp.Body).Decode(&tok)
	resp.Body.Close()
	if err != nil {
		return "", err
	}
	if tok.Token == "" {
		return "", fmt.Errorf("реестр не выдал токен: образ закрыт, добавьте реестр %s в настройках", versionRegistry)
	}

	req, err = http.NewRequestWithContext(ctx, http.MethodGet,
		fmt.Sprintf("https://%s/v2/%s/tags/list?n=200", versionRegistry, versionImage), nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Authorization", "Bearer "+tok.Token)
	resp, err = client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("ответ реестра %d", resp.StatusCode)
	}
	var list struct {
		Tags []string `json:"tags"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&list); err != nil {
		return "", err
	}

	best := ""
	for _, t := range list.Tags {
		v := normalizeVersion(t)
		if !isVersionTag(v) {
			continue
		}
		if best == "" || versionNewer(v, best) {
			best = v
		}
	}
	if best == "" {
		return "", fmt.Errorf("среди тегов образа нет версий")
	}
	return best, nil
}

// ---------------------------------------------------------------- сравнение версий

func normalizeVersion(v string) string {
	v = strings.TrimSpace(v)
	v = strings.TrimPrefix(v, "v")
	return v
}

// isVersionTag отсеивает служебные теги реестра: latest, main, git-<sha> и подобные.
func isVersionTag(v string) bool {
	if v == "" {
		return false
	}
	head := strings.FieldsFunc(v, func(r rune) bool { return r == '-' || r == '+' })
	if len(head) == 0 {
		return false
	}
	for _, part := range strings.Split(head[0], ".") {
		if part == "" {
			return false
		}
		if _, err := strconv.Atoi(part); err != nil {
			return false
		}
	}
	return true
}

// versionNewer сообщает, что a строго новее b. Нечитаемые версии считаются равными:
// показывать «устарел» из-за неразобранной строки хуже, чем промолчать.
func versionNewer(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	an, aok := versionParts(a)
	bn, bok := versionParts(b)
	if !aok || !bok {
		return false
	}
	for i := 0; i < len(an) || i < len(bn); i++ {
		x, y := 0, 0
		if i < len(an) {
			x = an[i]
		}
		if i < len(bn) {
			y = bn[i]
		}
		if x != y {
			return x > y
		}
	}
	// Числа совпали: сборка без суффикса считается новее пред-релизной.
	return versionSuffix(a) == "" && versionSuffix(b) != ""
}

func versionParts(v string) ([]int, bool) {
	v = normalizeVersion(v)
	head := v
	if i := strings.IndexAny(head, "-+"); i >= 0 {
		head = head[:i]
	}
	if head == "" {
		return nil, false
	}
	var out []int
	for _, part := range strings.Split(head, ".") {
		n, err := strconv.Atoi(part)
		if err != nil {
			return nil, false
		}
		out = append(out, n)
	}
	return out, true
}

func versionSuffix(v string) string {
	v = normalizeVersion(v)
	if i := strings.IndexAny(v, "-+"); i >= 0 {
		return v[i+1:]
	}
	return ""
}
