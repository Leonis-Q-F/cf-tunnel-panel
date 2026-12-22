package runner

import (
	"context"
	"database/sql"
	"encoding/base64"
	"errors"
	"os"
	"os/exec"
	"strings"
	"sync"
	"syscall"
	"time"

	"cf-tunnel-panel/internal/config"
	"cf-tunnel-panel/internal/crypto"
	"cf-tunnel-panel/internal/store"

	cf "cf-tunnel-panel/internal/cloudflare"
)

type settings struct {
	key                 cf.Key
	mode, token, source string
	auto, allow         bool
}
type Manager struct {
	mu     sync.Mutex
	items  map[cf.Key]*Runner
	db     *store.DB
	cfg    config.Config
	red    *crypto.Redactor
	closed bool
}
type Runner struct {
	mu sync.Mutex
	m  *Manager
	settings
	Logs                  Logs
	status, started, last string
	cmd                   *exec.Cmd
	done                  chan struct{}
	restarts              int
	timer                 *time.Timer
	closed                bool
}

func New(d *store.DB, c config.Config, r *crypto.Redactor) (*Manager, error) {
	m := &Manager{items: map[cf.Key]*Runner{}, db: d, cfg: c, red: r}
	rows, e := store.List(d, func(row *sql.Rows, s *settings) error {
		if e := row.Scan(&s.key.Account, &s.key.Tunnel, &s.mode, &s.auto, &s.allow, &s.source, &s.token); e != nil {
			return e
		}
		if s.token == "" {
			return nil
		}
		token, e := d.Read("runner"+s.key.Path(), s.token)
		if e != nil {
			return e
		}
		r.Add(token)
		s.token = token
		return nil
	}, "SELECT * FROM tunnel_runners")
	if e != nil {
		return nil, e
	}
	for _, s := range rows {
		x := m.Get(s.key)
		x.settings = s
		if s.auto && s.mode == "manage_and_run" {
			go func() { _, _ = x.Action(context.Background(), "start", false) }()
		}
	}
	return m, nil
}

func (m *Manager) Get(k cf.Key) *Runner {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.items[k] == nil {
		m.items[k] = &Runner{
			m:        m,
			settings: settings{key: k, mode: "manage_only", source: "none"},
			status:   "stopped",
			closed:   m.closed,
			Logs:     Logs{capacity: m.cfg.LogRingSize, listeners: map[chan Event]bool{}, red: m.red},
		}
	}
	return m.items[k]
}

func (m *Manager) Close() {
	m.mu.Lock()
	m.closed = true
	all := []*Runner{}
	for _, r := range m.items {
		all = append(all, r)
	}
	m.mu.Unlock()
	for _, r := range all {
		r.mu.Lock()
		r.closed = true
		r.stop()
		r.mu.Unlock()
	}
}

func (m *Manager) Active() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	n := 0
	for _, r := range m.items {
		if r.Summary()["pid"] != 0 {
			n++
		}
	}
	return n
}
func (r *Runner) Summary() cf.M { r.mu.Lock(); defer r.mu.Unlock(); return r.summary() }
func (r *Runner) summary() cf.M {
	pid := 0
	if r.cmd != nil {
		pid = r.cmd.Process.Pid
	}
	mask := ""
	if r.token != "" {
		mask = "********"
	}
	return cf.M{
		"mode":                       r.mode,
		"status":                     r.status,
		"auto_start":                 r.auto,
		"allow_duplicate_connectors": r.allow,
		"has_tunnel_token":           r.token != "",
		"token_mask":                 mask,
		"token_source":               r.source,
		"pid":                        pid,
		"started_at":                 r.started,
		"restart_count":              r.restarts,
		"last_error":                 r.last,
	}
}

func (r *Runner) change(state, msg string) {
	r.status, r.last = state, r.m.red.Clean(msg)
	r.Logs.mu.Lock()
	defer r.Logs.mu.Unlock()
	r.Logs.publish(Event{"status", r.summary()})
}

func TokenIdentity(token string) (cf.Key, bool) {
	b, e := base64.RawStdEncoding.DecodeString(strings.TrimRight(token, "="))
	v, err := cf.Decode(b)
	m := cf.Obj(v)
	key := cf.Key{Account: cf.Str(m, "a"), Tunnel: cf.Str(m, "t")}
	return key, e == nil && err == nil && key.Account != "" && key.Tunnel != "" && cf.Str(m, "s") != "" &&
		!strings.ContainsAny(token, "\r\n")
}

func validate(k cf.Key, token string) error {
	if identity, ok := TokenIdentity(token); !ok || identity != k {
		return &cf.Error{Status: 422, Code: "TUNNEL_TOKEN_MISMATCH", Message: "连接器令牌无效或与账号、隧道不匹配", Details: cf.M{}}
	}
	return nil
}

func (r *Runner) Configure(ctx context.Context, c *cf.Client, p cf.M) (cf.M, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	s := r.settings
	s.mode = cf.Str(p, "mode")
	if s.mode != "manage_only" && s.mode != "manage_and_run" {
		return nil, cf.Invalid("运行模式无效")
	}
	if v, ok := p["auto_start"].(bool); ok {
		s.auto = v
	}
	if v, ok := p["allow_duplicate_connectors"].(bool); ok {
		s.allow = v
	}
	token := cf.Str(p, "tunnel_token")
	fetch, clearToken := p["fetch_token_from_cf"] == true, p["clear_tunnel_token"] == true
	if fetch && token != "" || clearToken && (fetch || token != "") {
		return nil, cf.Invalid("令牌操作冲突")
	}
	if s.mode == "manage_and_run" || fetch || token != "" {
		if e := c.Remote(ctx, s.key); e != nil {
			return nil, e
		}
	}
	if clearToken {
		s.token, s.source = "", "none"
	}
	if fetch {
		if e := c.Do(ctx, "GET", s.key.Path()+"/token", nil, &token); e != nil {
			return nil, e
		}
	}
	if token != "" || fetch {
		if e := validate(s.key, token); e != nil {
			return nil, e
		}
		s.token, s.source = token, "manual"
		if fetch {
			s.source = "api"
		}
		r.m.red.Add(token)
	}
	encrypted := ""
	if s.token != "" {
		encrypted = r.m.db.Seal("runner"+s.key.Path(), s.token)
	}
	_, e := r.m.db.Exec(
		"INSERT OR REPLACE INTO tunnel_runners VALUES(?,?,?,?,?,?,?)",
		s.key.Account,
		s.key.Tunnel,
		s.mode,
		s.auto,
		s.allow,
		s.source,
		encrypted,
	)
	if e != nil {
		return nil, e
	}
	if s.mode == "manage_only" || s.token != r.token {
		r.stop()
	}
	r.settings = s
	r.change(r.status, r.last)
	return r.summary(), nil
}

func (r *Runner) stop() {
	if r.timer != nil {
		r.timer.Stop()
		r.timer = nil
	}
	if r.cmd != nil {
		pid := r.cmd.Process.Pid
		_ = syscall.Kill(-pid, syscall.SIGTERM)
		select {
		case <-r.done:
		case <-time.After(3 * time.Second):
			_ = syscall.Kill(-pid, syscall.SIGKILL)
			<-r.done
		}
		r.cmd = nil
	}
	r.started = ""
	r.change("stopped", "")
}

func (r *Runner) Action(ctx context.Context, action string, force bool) (cf.M, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if action == "stop" || action == "restart" {
		r.stop()
	}
	if action == "stop" || r.cmd != nil {
		return r.summary(), nil
	}
	if r.timer != nil {
		r.timer.Stop()
		r.timer = nil
	}
	e := r.start(ctx, force)
	return r.summary(), e
}

func (r *Runner) start(ctx context.Context, force bool) error {
	if r.closed || r.mode != "manage_and_run" {
		return &cf.Error{Status: 409, Code: "MANAGE_ONLY_MODE", Message: "仅管理模式禁止启动", Details: cf.M{}}
	}
	r.change("starting", "")
	e := r.launch(ctx, force)
	if e != nil && r.status == "starting" {
		r.change("error", e.Error())
	}
	return e
}

func (r *Runner) launch(ctx context.Context, force bool) error {
	if e := validate(r.key, r.token); e != nil {
		return e
	}
	p, e := r.m.db.Profile("")
	if e != nil {
		return cf.Invalid("请先配置 API 凭据")
	}
	c := cf.New(r.m.cfg.CloudflareAPIBaseURL, p.Token, r.m.red)
	if e = c.Remote(ctx, r.key); e != nil {
		return e
	}
	conns, e := c.Connections(ctx, r.key)
	if e != nil {
		return e
	}
	if len(conns) > 0 && !r.allow && !force {
		r.change("skipped_remote_active", "已有活跃连接器")
		return &cf.Error{
			Status:  409,
			Code:    "REMOTE_CONNECTOR_ACTIVE",
			Message: r.last,
			Details: cf.M{"active_connection_count": len(conns), "connectors": conns},
		}
	}
	cmd := exec.Command(r.m.cfg.CloudflaredBinary, "tunnel", "--no-autoupdate", "--metrics", "127.0.0.1:0", "run")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Env = []string{
		"PATH=" + os.Getenv("PATH"),
		"HOME=" + os.Getenv("HOME"),
		"TUNNEL_TOKEN=" + r.token,
		"NO_AUTOUPDATE=true",
	}
	stdout, stderr := &writer{logs: &r.Logs, stream: "stdout"}, &writer{logs: &r.Logs, stream: "stderr"}
	cmd.Stdout, cmd.Stderr = stdout, stderr
	cmd.WaitDelay = 2 * time.Second
	if e = cmd.Start(); e != nil {
		return errors.New("启动 cloudflared 失败")
	}
	done := make(chan struct{})
	r.cmd, r.done, r.started = cmd, done, store.Now()
	r.change("running", "")
	go func() {
		_ = cmd.Wait()
		stdout.flush()
		stderr.flush()
		close(done)
		r.mu.Lock()
		defer r.mu.Unlock()
		if r.cmd != cmd {
			return
		}
		r.cmd = nil
		r.started = ""
		r.restarts++
		r.change("backing_off", "连接器意外退出")
		var retry *time.Timer
		retry = time.AfterFunc(time.Second<<min(r.restarts-1, 5), func() {
			r.mu.Lock()
			defer r.mu.Unlock()
			if r.timer != retry {
				return
			}
			r.timer = nil
			_ = r.start(context.Background(), false)
		})
		r.timer = retry
	}()
	return nil
}
