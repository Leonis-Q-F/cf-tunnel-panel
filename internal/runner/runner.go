package runner

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"errors"
	"maps"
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
	key                          cf.Key
	mode, token, source, profile string
	auto, allow                  bool
}
type Manager struct {
	ctx    context.Context
	cancel context.CancelFunc
	bootID string
	mu     sync.Mutex
	items  map[cf.Key]*Runner
	db     *store.DB
	cfg    config.Config
	red    *crypto.Redactor
	closed bool
}
type Runner struct {
	opMu      sync.Mutex
	stateMu   sync.RWMutex
	published cf.M
	m         *Manager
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
		if e := row.Scan(
			&s.key.Account,
			&s.key.Tunnel,
			&s.mode,
			&s.auto,
			&s.allow,
			&s.source,
			&s.token,
			&s.profile,
		); e != nil {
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
	}, "SELECT account_id,tunnel_id,mode,auto_start,allow_duplicate,token_source,tunnel_token,profile_id FROM tunnel_runners")
	if e != nil {
		return nil, e
	}
	m.ctx, m.cancel = context.WithCancel(context.Background())
	m.bootID = rand.Text()
	for _, s := range rows {
		x := m.Get(s.key)
		x.settings = s
		if !s.auto || s.mode != "manage_and_run" {
			x.change("stopped", "")
			continue
		}
		x.change("starting", "")
		go func() {
			x.opMu.Lock()
			defer x.opMu.Unlock()
			if x.auto && x.status == "starting" {
				_ = x.start(m.ctx, false, nil)
			}
		}()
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
			Logs:     Logs{BootID: m.bootID, capacity: m.cfg.LogRingSize, listeners: map[chan Event]bool{}, red: m.red},
		}
		m.items[k].published = m.items[k].summary()
	}
	return m.items[k]
}

func (m *Manager) Close() {
	m.cancel()
	m.mu.Lock()
	m.closed = true
	all := []*Runner{}
	for _, r := range m.items {
		all = append(all, r)
	}
	m.mu.Unlock()
	for _, r := range all {
		r.opMu.Lock()
		r.closed = true
		r.stop()
		r.opMu.Unlock()
	}
}

func (m *Manager) Active() int {
	m.mu.Lock()
	all := make([]*Runner, 0, len(m.items))
	for _, r := range m.items {
		all = append(all, r)
	}
	m.mu.Unlock()
	n := 0
	for _, r := range all {
		if r.Summary()["pid"] != 0 {
			n++
		}
	}
	return n
}

func (r *Runner) Summary() cf.M {
	r.stateMu.RLock()
	defer r.stateMu.RUnlock()
	return maps.Clone(r.published)
}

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
		"boot_id":                    r.Logs.BootID,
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
	snapshot := r.summary()
	r.stateMu.Lock()
	r.published = snapshot
	r.stateMu.Unlock()
	r.Logs.mu.Lock()
	defer r.Logs.mu.Unlock()
	r.Logs.publish(Event{"status", snapshot})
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
	r.opMu.Lock()
	defer r.opMu.Unlock()
	s := r.settings
	if c != nil {
		s.profile = c.ProfileID
	}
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
		"INSERT OR REPLACE INTO tunnel_runners(account_id,tunnel_id,mode,auto_start,allow_duplicate,token_source,tunnel_token,profile_id) VALUES(?,?,?,?,?,?,?,?)",
		s.key.Account,
		s.key.Tunnel,
		s.mode,
		s.auto,
		s.allow,
		s.source,
		encrypted,
		s.profile,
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

func (r *Runner) Delete(ctx context.Context, c *cf.Client, cleanup bool) (cf.M, error) {
	r.opMu.Lock()
	defer r.opMu.Unlock()
	if e := c.Remote(ctx, r.key); e != nil {
		return nil, e
	}
	conns, e := c.Connections(ctx, r.key)
	if e != nil {
		return nil, e
	}
	if cleanup {
		if e := c.Do(ctx, "DELETE", r.key.Path()+"/connections", nil, nil); e != nil {
			return nil, e
		}
	} else if len(conns) > 0 {
		return nil, &cf.Error{
			Status:  409,
			Code:    "REMOTE_CONNECTOR_ACTIVE",
			Message: "仍有活跃连接器",
			Details: cf.M{"active_connection_count": len(conns), "connectors": conns},
		}
	}
	if e := c.Do(ctx, "DELETE", r.key.Path(), nil, nil); e != nil {
		var problem *cf.Error
		if cleanup && errors.As(e, &problem) {
			return nil, &cf.Error{
				Status:  problem.Status,
				Code:    problem.Code,
				Message: "远端连接已清理，但删除隧道失败：" + problem.Message,
				Details: cf.M{"connections_cleaned": true},
			}
		}
		return nil, e
	}
	running := r.cmd != nil
	r.stop()
	r.settings = settings{key: r.key, mode: "manage_only", source: "none"}
	r.restarts = 0
	r.change("stopped", "")
	_, e = r.m.db.Exec("DELETE FROM tunnel_runners WHERE account_id=? AND tunnel_id=?", r.key.Account, r.key.Tunnel)
	return cf.M{"deleted": true, "stopped_local_runner": running}, e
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

func (r *Runner) Action(ctx context.Context, action string, force bool, profile *store.Profile) (cf.M, error) {
	r.opMu.Lock()
	defer r.opMu.Unlock()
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
	e := r.start(ctx, force, profile)
	return r.summary(), e
}

func (r *Runner) start(ctx context.Context, force bool, profile *store.Profile) error {
	if r.closed || r.mode != "manage_and_run" {
		return &cf.Error{Status: 409, Code: "MANAGE_ONLY_MODE", Message: "仅管理模式禁止启动", Details: cf.M{}}
	}
	r.change("starting", "")
	e := r.launch(ctx, force, profile)
	if e != nil && r.status == "starting" {
		r.change("error", e.Error())
	}
	return e
}

func (r *Runner) candidates(automatic bool) ([]store.Profile, error) {
	all, e := r.m.db.Profiles()
	if e != nil {
		return nil, e
	}
	var ordered []store.Profile
	for _, p := range all {
		if automatic && r.profile == p.ID {
			return []store.Profile{p}, nil
		}
		if p.Active {
			ordered = append(ordered, p)
		}
	}
	if automatic && r.profile == "" {
		for _, p := range all {
			if !p.Active {
				ordered = append(ordered, p)
			}
		}
	}
	return ordered, nil
}

func (r *Runner) checkConnections(ctx context.Context, profile *store.Profile) ([]cf.M, error) {
	var candidates []store.Profile
	var e error
	if profile != nil {
		candidates = []store.Profile{*profile}
	} else {
		candidates, e = r.candidates(true)
		if e != nil {
			return nil, e
		}
	}
	last := cf.Invalid("请先配置 API 凭据")
	for _, p := range candidates {
		if e = ctx.Err(); e != nil {
			return nil, e
		}
		c := cf.New(r.m.cfg.CloudflareAPIBaseURL, p.Token, r.m.red)
		if e = c.Remote(ctx, r.key); e != nil {
			last = e
			continue
		}
		conns, e := c.Connections(ctx, r.key)
		if e != nil {
			last = e
			continue
		}
		if r.profile != p.ID {
			if _, e = r.m.db.ExecContext(
				ctx,
				"UPDATE tunnel_runners SET profile_id=? WHERE account_id=? AND tunnel_id=?",
				p.ID,
				r.key.Account,
				r.key.Tunnel,
			); e != nil {
				return nil, e
			}
			r.profile = p.ID
		}
		return conns, nil
	}
	return nil, last
}

func (r *Runner) launch(ctx context.Context, force bool, profile *store.Profile) error {
	if e := validate(r.key, r.token); e != nil {
		return e
	}
	conns, e := r.checkConnections(ctx, profile)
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
	if err := ctx.Err(); err != nil {
		return err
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
		r.opMu.Lock()
		defer r.opMu.Unlock()
		if r.cmd != cmd {
			return
		}
		r.cmd = nil
		r.started = ""
		r.restarts++
		r.change("backing_off", "连接器意外退出")
		var retry *time.Timer
		retry = time.AfterFunc(time.Second<<min(r.restarts-1, 5), func() {
			r.opMu.Lock()
			defer r.opMu.Unlock()
			if r.timer != retry {
				return
			}
			r.timer = nil
			_ = r.start(r.m.ctx, false, nil)
		})
		r.timer = retry
	}()
	return nil
}
