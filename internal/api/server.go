package api

import (
	"database/sql"
	"debug/buildinfo"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"os/exec"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"cf-tunnel-panel/internal/config"
	"cf-tunnel-panel/internal/crypto"
	"cf-tunnel-panel/internal/runner"
	"cf-tunnel-panel/internal/store"

	cf "cf-tunnel-panel/internal/cloudflare"
)

type (
	M      = cf.M
	Server struct {
		mux                         *http.ServeMux
		cfg                         config.Config
		db                          *store.DB
		red                         *crypto.Redactor
		runners                     *runner.Manager
		transport                   *http.Transport
		cache                       *readCache
		setupMu, profilesMu, rateMu sync.Mutex
		limits                      map[string]attempt
		locks                       sync.Map
	}
)

type request struct {
	*http.Request
	w             http.ResponseWriter
	body          M
	user, session string
	key           cf.Key
	status        int
}
type handler func(*request) (any, error)

func NewServer(c config.Config, staticFS fs.FS) (*Server, error) {
	d, e := store.Open(c.DataDir, c.MasterKey)
	if e != nil {
		return nil, e
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.MaxIdleConns = 64
	transport.MaxIdleConnsPerHost = 32
	transport.IdleConnTimeout = 90 * time.Second
	transport.ForceAttemptHTTP2 = true
	s := &Server{
		mux:       http.NewServeMux(),
		cfg:       c,
		db:        d,
		red:       &crypto.Redactor{},
		transport: transport,
		cache:     newReadCache(c.ReadCacheTTL),
		limits:    map[string]attempt{},
	}
	if e = s.init(); e != nil {
		_ = d.Close()
		return nil, e
	}
	s.routes(staticFS)
	return s, nil
}

func (s *Server) init() error {
	profiles, e := s.db.Profiles()
	if e != nil {
		return e
	}
	for _, p := range profiles {
		s.red.SetProfile(p.ID, p.Token)
	}
	s.red.Add(s.cfg.MasterKey, s.cfg.AdminPassword)
	if e = s.bootstrap(); e != nil {
		return e
	}
	s.runners, e = runner.New(s.db, s.cfg, s.red)
	return e
}

func (s *Server) Close() error {
	s.runners.Close()
	if s.transport != nil {
		s.transport.CloseIdleConnections()
	}
	return s.db.Close()
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("X-Frame-Options", "DENY")
	s.mux.ServeHTTP(w, r)
}

func (s *Server) routes(static fs.FS) {
	s.mux.HandleFunc(
		"GET /healthz",
		func(w http.ResponseWriter, _ *http.Request) { respond(w, 200, M{"status": "ok"}) },
	)
	const base = "/api/v1"
	const tunnel = "/accounts/{account}/tunnels/{tunnel}"
	endpoints := map[string]handler{
		"GET /auth/status":                              s.authStatus,
		"POST /auth/setup":                              s.setup,
		"POST /auth/login":                              s.login,
		"POST /auth/logout":                             s.logout,
		"POST /auth/password":                           s.password,
		"GET /system/info":                              s.info,
		"GET /audit":                                    s.audit,
		"GET /cloudflare/profiles":                      s.profiles,
		"POST /cloudflare/profiles":                     s.profiles,
		"PUT /cloudflare/profiles/{id}":                 s.profiles,
		"DELETE /cloudflare/profiles/{id}":              s.profiles,
		"POST /cloudflare/profiles/{id}/verify":         s.verify,
		"GET /cloudflare/accounts":                      s.accounts,
		"GET /cloudflare/zones":                         s.zones,
		"GET /accounts/{account}/tunnels":               s.tunnels,
		"POST /accounts/{account}/tunnels":              s.tunnels,
		"GET " + tunnel:                                 s.tunnel,
		"DELETE " + tunnel:                              s.tunnel,
		"GET " + tunnel + "/config":                     s.readConfig,
		"POST " + tunnel + "/config/preview":            s.mutate,
		"PUT " + tunnel + "/config":                     s.mutate,
		"GET " + tunnel + "/backups":                    s.backups,
		"POST " + tunnel + "/backups/{backup}/preview":  s.previewBackup,
		"POST " + tunnel + "/backups/{backup}/rollback": s.mutate,
		"POST " + tunnel + "/dns/check":                 s.dns,
		"POST " + tunnel + "/dns/cname":                 s.dns,
		"POST " + tunnel + "/probe":                     s.probe,
		"PUT " + tunnel + "/runner":                     s.run,
		"POST " + tunnel + "/runner/start":              s.run,
		"POST " + tunnel + "/runner/stop":               s.run,
		"POST " + tunnel + "/runner/restart":            s.run,
		"GET " + tunnel + "/runner/logs":                s.run,
		"GET " + tunnel + "/runner/logs/stream":         s.stream,
	}
	for spec, h := range endpoints {
		method, p, _ := strings.Cut(spec, " ")
		s.mux.HandleFunc(method+" "+base+p, s.wrap(h))
	}
	missing := func(w http.ResponseWriter, _ *http.Request) { fail(w, sql.ErrNoRows) }
	s.mux.HandleFunc("/api", missing)
	s.mux.HandleFunc("/api/", missing)
	s.mux.HandleFunc("/healthz", missing)
	s.mux.HandleFunc("/", frontend(static))
}

func respond(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write(cf.JSON(v))
}

func problem(status int, code, msg string) error {
	return &cf.Error{Status: status, Code: code, Message: msg, Details: M{}}
}

func fail(w http.ResponseWriter, e error) {
	var p *cf.Error
	if errors.Is(e, sql.ErrNoRows) {
		e = problem(404, "NOT_FOUND", "资源不存在")
	}
	if !errors.As(e, &p) {
		p = &cf.Error{Status: 500, Code: "INTERNAL_ERROR", Message: "服务器内部错误", Details: M{}}
	}
	respond(w, p.Status, M{"error": M{"code": p.Code, "message": p.Message, "details": p.Details}})
}

func (s *Server) wrap(h handler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		q := &request{
			Request: r,
			w:       w,
			status:  200,
			body:    M{},
			key:     cf.Key{Account: r.PathValue("account"), Tunnel: r.PathValue("tunnel")},
		}
		out, e := s.dispatch(q, h)
		if r.Method != "GET" && r.Method != "HEAD" {
			action := strings.Replace(r.Pattern, "/api/v1/", "", 1)
			resource, id := "panel", ""
			if q.key.Account != "" {
				resource, id = "account", q.key.Account
			}
			if q.key.Tunnel != "" {
				resource, id = "tunnel", q.key.Tunnel
			}
			if r.PathValue("id") != "" {
				resource, id = "profile", r.PathValue("id")
			}
			detail := M{"success": e == nil}
			result := cf.Obj(out)
			var problem *cf.Error
			if errors.As(e, &problem) {
				result = cf.Obj(problem.Details)
			}
			if warnings, ok := result["warnings"].([]string); ok && len(warnings) > 0 {
				detail["warnings"] = warnings
			}
			if q.body["force_duplicate"] == true {
				detail["force_duplicate"] = true
			}
			_, err := s.db.Exec(
				"INSERT INTO audit_logs(actor,action,resource_type,resource_id,detail,created_at) VALUES(?,?,?,?,?,?)",
				q.user,
				action,
				resource,
				s.red.Clean(id),
				string(cf.JSON(detail)),
				store.Now(),
			)
			if err != nil && e == nil {
				e = err
			}
		}
		if e != nil {
			fail(w, e)
			return
		}
		if out != nil {
			respond(w, q.status, out)
		}
	}
}

func (s *Server) dispatch(q *request, h handler) (any, error) {
	if q.Method != "GET" && q.Method != "HEAD" {
		scheme := "http"
		if s.secure(q) {
			scheme = "https"
		}
		origin := q.Header.Get("Origin")
		if len(q.Header.Values("Origin")) > 1 || len(q.Header.Values("X-CF-Panel-Request")) != 1 ||
			q.Header.Get("X-CF-Panel-Request") != "1" ||
			origin != "" && !strings.EqualFold(origin, scheme+"://"+q.Host) {
			return nil, problem(403, "CSRF_REJECTED", "请求来源无效")
		}
	}
	if cookie, e := q.Cookie(cookieName); e == nil {
		q.session = crypto.Hash([]byte(cookie.Value))
		err := s.db.QueryRow("SELECT username FROM admin_users JOIN sessions ON user_id=admin_users.id WHERE sessions.id=? AND expires>unixepoch()", q.session).
			Scan(&q.user)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return nil, err
		}
	}
	switch q.URL.Path {
	case "/api/v1/auth/login", "/api/v1/auth/setup", "/api/v1/auth/status":
	default:
		if q.user == "" {
			return nil, problem(401, "UNAUTHORIZED", "请登录")
		}
	}
	for _, id := range []string{q.key.Account, q.key.Tunnel, q.PathValue("id")} {
		if id != "" && !cf.Valid(id) {
			return nil, cf.Invalid("标识无效")
		}
	}
	if q.Method != "GET" && q.Method != "HEAD" {
		b, e := io.ReadAll(http.MaxBytesReader(q.w, q.Body, 2<<20))
		if e != nil {
			return nil, cf.Invalid("请求体过大")
		}
		if len(b) > 0 {
			x, e := cf.Decode(b)
			if e != nil || cf.Obj(x) == nil {
				return nil, cf.Invalid("JSON 请求无效")
			}
			q.body = cf.Obj(x)
		}
	}
	return h(q)
}

func (q *request) limit(n int) int {
	i, e := strconv.Atoi(q.URL.Query().Get("limit"))
	if e == nil && i > 0 {
		return min(i, 2000)
	}
	return n
}

func (s *Server) lock(k cf.Key) func() {
	v, _ := s.locks.LoadOrStore(k, &sync.Mutex{})
	m := v.(*sync.Mutex)
	m.Lock()
	return m.Unlock
}

var releaseVersion = regexp.MustCompile(`\bmain\.Version=([0-9]+\.[0-9]+\.[0-9]+)`)

func cloudflaredVersion(binary string) string {
	build, err := buildinfo.ReadFile(binary)
	if err != nil {
		return ""
	}
	for _, setting := range build.Settings {
		if setting.Key != "-ldflags" {
			continue
		}
		if found := releaseVersion.FindStringSubmatch(setting.Value); len(found) == 2 {
			return "cloudflared version " + found[1]
		}
	}
	if build.Main.Version == "" || build.Main.Version == "(devel)" {
		return ""
	}
	return "cloudflared version " + build.Main.Version
}

func (s *Server) info(_ *request) (any, error) {
	var count int
	if e := s.db.QueryRow("SELECT count(*) FROM tunnel_runners").Scan(&count); e != nil {
		return nil, e
	}
	binary, e := exec.LookPath(s.cfg.CloudflaredBinary)
	version := ""
	if e == nil {
		version = cloudflaredVersion(binary)
	}
	return M{
		"version":                  "1.0.0",
		"os":                       runtime.GOOS,
		"arch":                     runtime.GOARCH,
		"go_version":               runtime.Version(),
		"cloudflared_available":    e == nil,
		"cloudflared_version":      s.red.Clean(version),
		"data_dir":                 s.cfg.DataDir,
		"active_local_runners":     s.runners.Active(),
		"total_configured_runners": count,
		"cloudflare_api_base_url":  s.cfg.CloudflareAPIBaseURL,
	}, nil
}

func (s *Server) audit(q *request) (any, error) {
	items, e := store.List(s.db, func(row *sql.Rows, m *M) error {
		var id int
		var actor, action, kind, resource, details, at string
		if err := row.Scan(&id, &actor, &action, &kind, &resource, &details, &at); err != nil {
			return err
		}
		detail, err := cf.Decode([]byte(details))
		*m = M{
			"id":            id,
			"actor":         actor,
			"action":        action,
			"resource_type": kind,
			"resource_id":   resource,
			"detail":        detail,
			"created_at":    at,
		}
		return err
	}, "SELECT * FROM audit_logs ORDER BY id DESC LIMIT ?", q.limit(50))
	return M{"items": items}, e
}
