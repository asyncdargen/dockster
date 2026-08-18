package nodes

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/dargen/dockster/internal/dockerx"
)

// Remote исполняет операции на удалённом узле через HTTP-агент.
// Соединение всегда инициирует мастер: агент наружу не стучится.
type Remote struct {
	base   string
	token  string
	client *http.Client
	// stream — отдельный клиент без общего таймаута: логи и деплой живут долго.
	stream *http.Client
}

func NewRemote(endpoint, token string) *Remote {
	base := strings.TrimSuffix(strings.TrimSpace(endpoint), "/")
	return &Remote{
		base:   base,
		token:  token,
		client: &http.Client{Timeout: 30 * time.Second},
		stream: &http.Client{},
	}
}

func networkSpec(name, driver, subnet, gateway string, internal, attachable bool) dockerx.NetworkSpec {
	return dockerx.NetworkSpec{
		Name: name, Driver: driver, Subnet: subnet, Gateway: gateway,
		Internal: internal, Attachable: attachable,
	}
}

func (r *Remote) url(path string, q url.Values) string {
	u := r.base + agentPrefix + path
	if len(q) > 0 {
		u += "?" + q.Encode()
	}
	return u
}

func (r *Remote) do(ctx context.Context, method, path string, q url.Values, body, out any, streaming bool) (*http.Response, error) {
	var rdr io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		rdr = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, r.url(path, q), rdr)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+r.token)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}

	cli := r.client
	if streaming {
		cli = r.stream
	}
	resp, err := cli.Do(req)
	if err != nil {
		return nil, fmt.Errorf("узел недоступен: %w", err)
	}
	if resp.StatusCode >= 400 {
		defer resp.Body.Close()
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 32<<10))
		var e struct {
			Error string `json:"error"`
		}
		msg := strings.TrimSpace(string(raw))
		if json.Unmarshal(raw, &e) == nil && e.Error != "" {
			msg = e.Error
		}
		return nil, fmt.Errorf("узел ответил %d: %s", resp.StatusCode, msg)
	}
	if streaming {
		return resp, nil
	}
	defer resp.Body.Close()
	if out != nil {
		if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
			return nil, fmt.Errorf("некорректный ответ узла: %w", err)
		}
	} else {
		_, _ = io.Copy(io.Discard, resp.Body)
	}
	return nil, nil
}

func (r *Remote) Info(ctx context.Context) (*Info, error) {
	var out Info
	_, err := r.do(ctx, http.MethodGet, "/info", nil, nil, &out, false)
	return &out, err
}

func (r *Remote) HostStats(ctx context.Context) (*HostStats, error) {
	var out HostStats
	_, err := r.do(ctx, http.MethodGet, "/stats", nil, nil, &out, false)
	return &out, err
}

// Deploy стримит лог операции с узла построчно.
func (r *Remote) Deploy(ctx context.Context, req DeployRequest, onLog func(string)) error {
	resp, err := r.do(ctx, http.MethodPost, "/deploy", nil, req, nil, true)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	sc := bufio.NewScanner(resp.Body)
	sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	var failure string
	finished := false
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var ev struct {
			Type string `json:"type"`
			Text string `json:"text"`
		}
		if json.Unmarshal([]byte(line), &ev) != nil {
			continue
		}
		switch ev.Type {
		case "log":
			if onLog != nil {
				onLog(ev.Text)
			}
		case "error":
			failure = ev.Text
			finished = true
		case "done":
			finished = true
		}
	}
	if err := sc.Err(); err != nil {
		return fmt.Errorf("связь с узлом прервалась: %w", err)
	}
	if failure != "" {
		return fmt.Errorf("%s", failure)
	}
	if !finished {
		return fmt.Errorf("узел закрыл соединение, не завершив операцию")
	}
	return nil
}

func (r *Remote) RemoveProject(ctx context.Context, spaceSlug, stackSlug string) error {
	body := map[string]string{"space_slug": spaceSlug, "stack_slug": stackSlug}
	_, err := r.do(ctx, http.MethodPost, "/project/remove", nil, body, nil, false)
	return err
}

func (r *Remote) Containers(ctx context.Context, project string, all bool) ([]dockerx.Container, error) {
	q := url.Values{}
	if project != "" {
		q.Set("project", project)
	}
	if all {
		q.Set("all", "1")
	}
	var out []dockerx.Container
	_, err := r.do(ctx, http.MethodGet, "/containers", q, nil, &out, false)
	return out, err
}

func (r *Remote) Inspect(ctx context.Context, id string) (*dockerx.InspectResult, error) {
	var out dockerx.InspectResult
	_, err := r.do(ctx, http.MethodGet, "/containers/"+url.PathEscape(id), nil, nil, &out, false)
	return &out, err
}

func (r *Remote) ContainerAction(ctx context.Context, id, action string) error {
	_, err := r.do(ctx, http.MethodPost, "/containers/"+url.PathEscape(id)+"/"+action, nil, nil, nil, false)
	return err
}

func (r *Remote) RemoveContainer(ctx context.Context, id string, volumes bool) error {
	q := url.Values{}
	if volumes {
		q.Set("volumes", "1")
	}
	_, err := r.do(ctx, http.MethodDelete, "/containers/"+url.PathEscape(id), q, nil, nil, false)
	return err
}

func (r *Remote) Logs(ctx context.Context, id string, tail int, follow bool) (io.ReadCloser, error) {
	q := url.Values{"tail": {strconv.Itoa(tail)}}
	if follow {
		q.Set("follow", "1")
	}
	resp, err := r.do(ctx, http.MethodGet, "/containers/"+url.PathEscape(id)+"/logs", q, nil, nil, true)
	if err != nil {
		return nil, err
	}
	return resp.Body, nil
}

func (r *Remote) Stats(ctx context.Context, id string) (io.ReadCloser, error) {
	resp, err := r.do(ctx, http.MethodGet, "/containers/"+url.PathEscape(id)+"/stats", nil, nil, nil, true)
	if err != nil {
		return nil, err
	}
	return resp.Body, nil
}

func (r *Remote) Networks(ctx context.Context) ([]dockerx.Network, error) {
	var out []dockerx.Network
	_, err := r.do(ctx, http.MethodGet, "/networks", nil, nil, &out, false)
	return out, err
}

func (r *Remote) CreateNetwork(ctx context.Context, spec dockerx.NetworkSpec) error {
	body := map[string]any{
		"name": spec.Name, "driver": spec.Driver, "subnet": spec.Subnet,
		"gateway": spec.Gateway, "internal": spec.Internal, "attachable": spec.Attachable,
	}
	_, err := r.do(ctx, http.MethodPost, "/networks", nil, body, nil, false)
	return err
}

func (r *Remote) RemoveNetwork(ctx context.Context, name string) error {
	_, err := r.do(ctx, http.MethodDelete, "/networks/"+url.PathEscape(name), nil, nil, nil, false)
	return err
}

func (r *Remote) EnsureNetworks(ctx context.Context, names []string) error {
	if len(names) == 0 {
		return nil
	}
	_, err := r.do(ctx, http.MethodPost, "/networks/ensure", nil, map[string][]string{"names": names}, nil, false)
	return err
}

func (r *Remote) EnsureClusterNetworks(ctx context.Context, specs []ClusterNetSpec) ([]ClusterNetState, error) {
	if len(specs) == 0 {
		return nil, nil
	}
	var out []ClusterNetState
	_, err := r.do(ctx, http.MethodPost, "/networks/cluster",
		nil, map[string][]ClusterNetSpec{"networks": specs}, &out, false)
	return out, err
}

func (r *Remote) ApplyDNS(ctx context.Context, spec DNSSpec) error {
	_, err := r.do(ctx, http.MethodPost, "/dns", nil, spec, nil, false)
	return err
}

func (r *Remote) DNSEndpoints(ctx context.Context) ([]DNSEndpoint, error) {
	var out []DNSEndpoint
	_, err := r.do(ctx, http.MethodGet, "/dns/endpoints", nil, nil, &out, false)
	return out, err
}

func (r *Remote) DNSState(ctx context.Context) (*DNSState, error) {
	var out DNSState
	_, err := r.do(ctx, http.MethodGet, "/dns", nil, nil, &out, false)
	return &out, err
}

func (r *Remote) ApplyFirewall(ctx context.Context, spec FirewallSpec) error {
	_, err := r.do(ctx, http.MethodPost, "/firewall", nil, spec, nil, false)
	return err
}

func (r *Remote) FirewallStatus(ctx context.Context, backend string) (*FirewallState, error) {
	q := url.Values{}
	if backend != "" {
		q.Set("backend", backend)
	}
	var out FirewallState
	if _, err := r.do(ctx, http.MethodGet, "/firewall", q, nil, &out, false); err != nil {
		return nil, err
	}
	return &out, nil
}

func (r *Remote) InstallUFW(ctx context.Context) (string, error) {
	var out struct {
		Log string `json:"log"`
	}
	_, err := r.do(ctx, http.MethodPost, "/firewall/install-ufw", nil, nil, &out, true)
	return out.Log, err
}

// ExportVolume тянет tar-поток тома с удалённого узла; тело ответа закрывает вызывающий.
func (r *Remote) ExportVolume(ctx context.Context, name string) (io.ReadCloser, error) {
	resp, err := r.do(ctx, http.MethodGet, "/volumes/export", url.Values{"name": {name}}, nil, nil, true)
	if err != nil {
		return nil, err
	}
	return resp.Body, nil
}

// ImportVolume заливает tar-поток на узел. JSON-обёртка тут не годится: данные тома
// могут быть гигабайтами, поэтому шлём тело как есть.
func (r *Remote) ImportVolume(ctx context.Context, name string, data io.Reader) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		r.url("/volumes/import", url.Values{"name": {name}}), data)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+r.token)
	req.Header.Set("Content-Type", "application/octet-stream")
	resp, err := r.stream.Do(req)
	if err != nil {
		return fmt.Errorf("узел недоступен: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 32<<10))
		return fmt.Errorf("узел ответил %d: %s", resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	return nil
}

// ImportState заливает состояние мастера на узел. Как и тома, шлём тело потоком:
// архив с базой и стеками может быть большим.
func (r *Remote) ImportState(ctx context.Context, data io.Reader) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, r.url("/master/state", nil), data)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+r.token)
	req.Header.Set("Content-Type", "application/octet-stream")
	resp, err := r.stream.Do(req)
	if err != nil {
		return fmt.Errorf("узел недоступен: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 32<<10))
		return fmt.Errorf("узел ответил %d: %s", resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	return nil
}

func (r *Remote) ApplyRole(ctx context.Context, spec RoleSpec) error {
	_, err := r.do(ctx, http.MethodPost, "/self/role", nil, spec, nil, false)
	return err
}

// SelfUpdate идёт через клиент без общего таймаута: узел сначала тянет образ и только
// потом отвечает, а тридцати секунд на это не хватает.
func (r *Remote) SelfUpdate(ctx context.Context, spec UpdateSpec) (*UpdateResult, error) {
	resp, err := r.do(ctx, http.MethodPost, "/self/update", nil, spec, nil, true)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	var out UpdateResult
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return nil, fmt.Errorf("некорректный ответ узла: %w", err)
	}
	return &out, nil
}

func (r *Remote) NodeRole(ctx context.Context) (*RoleState, error) {
	var out RoleState
	_, err := r.do(ctx, http.MethodGet, "/self/role", nil, nil, &out, false)
	return &out, err
}

func (r *Remote) RegistryLogin(ctx context.Context, spec RegistrySpec) error {
	_, err := r.do(ctx, http.MethodPost, "/registries/login", nil, spec, nil, false)
	return err
}

func (r *Remote) Usage(ctx context.Context, project string) ([]dockerx.ContainerUsage, error) {
	q := url.Values{}
	if project != "" {
		q.Set("project", project)
	}
	var out []dockerx.ContainerUsage
	_, err := r.do(ctx, http.MethodGet, "/usage", q, nil, &out, false)
	return out, err
}

func (r *Remote) Volumes(ctx context.Context) ([]dockerx.Volume, error) {
	var out []dockerx.Volume
	_, err := r.do(ctx, http.MethodGet, "/volumes", nil, nil, &out, false)
	return out, err
}

func (r *Remote) CreateVolume(ctx context.Context, spec dockerx.VolumeSpec) error {
	body := map[string]any{"name": spec.Name, "driver": spec.Driver}
	_, err := r.do(ctx, http.MethodPost, "/volumes", nil, body, nil, false)
	return err
}

func (r *Remote) RemoveVolume(ctx context.Context, name string, force bool) error {
	q := url.Values{}
	if force {
		q.Set("force", "1")
	}
	_, err := r.do(ctx, http.MethodDelete, "/volumes/"+url.PathEscape(name), q, nil, nil, false)
	return err
}

func (r *Remote) Images(ctx context.Context) ([]dockerx.Image, error) {
	var out []dockerx.Image
	_, err := r.do(ctx, http.MethodGet, "/images", nil, nil, &out, false)
	return out, err
}

func (r *Remote) InspectImage(ctx context.Context, ref string) (*dockerx.ImageInfo, error) {
	var out dockerx.ImageInfo
	q := url.Values{"ref": {ref}}
	_, err := r.do(ctx, http.MethodGet, "/images/inspect", q, nil, &out, false)
	if err != nil {
		return nil, err
	}
	return &out, nil
}

func (r *Remote) PruneImages(ctx context.Context, dangling bool) (int64, error) {
	q := url.Values{}
	if !dangling {
		q.Set("all", "1")
	}
	var out struct {
		Reclaimed int64 `json:"reclaimed"`
	}
	_, err := r.do(ctx, http.MethodPost, "/images/prune", q, nil, &out, false)
	return out.Reclaimed, err
}

func (r *Remote) ApplyTunnel(ctx context.Context, spec TunnelSpec) error {
	_, err := r.do(ctx, http.MethodPost, "/tunnel", nil, spec, nil, false)
	return err
}

func (r *Remote) TunnelState(ctx context.Context) (*TunnelState, error) {
	var out TunnelState
	_, err := r.do(ctx, http.MethodGet, "/tunnel", nil, nil, &out, false)
	return &out, err
}

func (r *Remote) TunnelLogs(ctx context.Context, tail int, follow bool) (io.ReadCloser, error) {
	q := url.Values{"tail": {strconv.Itoa(tail)}}
	if follow {
		q.Set("follow", "1")
	}
	resp, err := r.do(ctx, http.MethodGet, "/tunnel/logs", q, nil, nil, true)
	if err != nil {
		return nil, err
	}
	return resp.Body, nil
}

func (r *Remote) ApplyWireGuard(ctx context.Context, spec WGSpec) error {
	_, err := r.do(ctx, http.MethodPost, "/wireguard", nil, spec, nil, false)
	return err
}

func (r *Remote) WireGuardState(ctx context.Context) (*WGState, error) {
	var out WGState
	_, err := r.do(ctx, http.MethodGet, "/wireguard", nil, nil, &out, false)
	return &out, err
}
