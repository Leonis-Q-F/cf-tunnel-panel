package api

import (
	"fmt"
	"net/http"
	"net/url"
	"path"
	"strings"
	"time"

	"cf-tunnel-panel/internal/probe"
	"cf-tunnel-panel/internal/store"

	cf "cf-tunnel-panel/internal/cloudflare"
)

func (s *Server) summary(q *request, c *cf.Client, t M) (M, string) {
	k := cf.Key{Account: q.key.Account, Tunnel: cf.Str(t, "id")}
	conn, e := c.Connections(q.Context(), k)
	warning := ""
	if e != nil {
		conn = []M{}
		warning = "连接器状态未知（查询失败）"
		if cf.Denied(e) {
			warning = "连接器状态未知（权限不足）"
		}
	}
	m := M{
		"id":                      k.Tunnel,
		"account_id":              k.Account,
		"connectors":              conn,
		"connections_unknown":     e != nil,
		"connections_warning":     warning,
		"active_connection_count": len(conn),
		"runner":                  s.runners.Get(k).Summary(),
		"remote_config":           t["config_src"] == "cloudflare",
	}
	for _, field := range []string{"name", "status", "config_src", "created_at", "conns_active_at", "conns_inactive_at"} {
		m[field] = s.red.Clean(cf.Str(t, field))
	}
	return m, warning
}

func (s *Server) tunnels(q *request) (any, error) {
	c, _, e := s.client("")
	if e != nil {
		return nil, e
	}
	base := "/accounts/" + q.key.Account + "/cfd_tunnel"
	if q.Method != "POST" {
		ts, e := c.List(q.Context(), base, url.Values{"is_deleted": {"false"}})
		if e != nil {
			return nil, e
		}
		items, warnings := []M{}, []string{}
		for _, t := range ts {
			if !cf.Valid(cf.Str(t, "id")) {
				return nil, cf.Upstream("隧道 ID 无效")
			}
			m, w := s.summary(q, c, t)
			items = append(items, m)
			if w != "" {
				warnings = append(warnings, cf.Str(m, "name")+" · "+w)
			}
		}
		return M{"items": items, "warnings": warnings}, nil
	}
	mode := cf.Str(q.body, "mode")
	if mode == "" {
		mode = "manage_only"
	}
	name := strings.TrimSpace(cf.Str(q.body, "name"))
	if name == "" || mode != "manage_only" && mode != "manage_and_run" {
		return nil, cf.Invalid("名称或模式无效")
	}
	var t M
	if e = c.Do(q.Context(), "POST", base, M{"name": name, "config_src": "cloudflare"}, &t); e != nil {
		return nil, e
	}
	q.key.Tunnel = cf.Str(t, "id")
	if !cf.Valid(q.key.Tunnel) {
		return nil, cf.Upstream("隧道 ID 无效")
	}
	save := q.body["save_tunnel_token"] == true
	r := s.runners.Get(q.key)
	_, e = r.Configure(q.Context(), c, M{"mode": mode, "auto_start": q.body["auto_start"], "fetch_token_from_cf": save})
	warnings := []string{}
	if e != nil {
		warnings = append(warnings, "隧道已创建，本机连接器设置和 Tunnel Token 未保存，请检查权限后重新配置。")
	}
	m, _ := s.summary(q, c, t)
	q.status = 201
	return M{"tunnel": m, "tunnel_token_saved": save && e == nil, "warnings": warnings}, nil
}

func (s *Server) tunnel(q *request) (any, error) {
	c, _, e := s.client("")
	if e != nil {
		return nil, e
	}
	ctx := q.Context()
	k := q.key
	if q.Method == "DELETE" {
		defer s.lock(k)()
		return s.runners.Get(k).Delete(ctx, c, q.URL.Query().Get("cleanup_connections") == "true")
	}
	t, e := c.Get(ctx, k.Path())
	if e != nil {
		return nil, e
	}
	m, _ := s.summary(q, c, t)
	var n int
	if e = s.db.QueryRow("SELECT count(*) FROM config_backups WHERE account_id=? AND tunnel_id=?", k.Account, k.Tunnel).
		Scan(&n); e != nil {
		return nil, e
	}
	state, e := s.readConfig(q)
	if e != nil {
		state = cf.Config{Source: "unknown"}.View(k, "", s.red)
	}
	return M{"tunnel": m, "config_state": state, "runner": m["runner"], "backup_count": n}, nil
}

func (s *Server) dns(q *request) (any, error) {
	c, _, e := s.client("")
	if e != nil {
		return nil, e
	}
	if path.Base(q.URL.Path) == "cname" {
		defer s.lock(q.key)()
		result, e := c.CreateDNS(q.Context(), q.key, cf.Str(q.body, "hostname"), cf.Str(q.body, "zone_id"))
		if result["created"] == true {
			q.status = 201
		}
		return result, e
	}
	names := []string{}
	if q.body["hostnames"] == nil {
		cfg, e := c.Config(q.Context(), q.key)
		if e != nil {
			return nil, e
		}
		for _, v := range cfg.Rules() {
			n := cf.Str(cf.Obj(v), "hostname")
			if n != "" && n != "*" {
				names = append(names, n)
			}
		}
	} else {
		for _, v := range cf.Array(q.body["hostnames"]) {
			n, _ := v.(string)
			names = append(names, n)
		}
	}
	results, e := c.Check(q.Context(), q.key, names)
	return M{"target_cname": strings.ToLower(q.key.Tunnel) + ".cfargotunnel.com", "results": results}, e
}

func (s *Server) probe(q *request) (any, error) {
	rules := []M{q.body}
	if q.body["probe_all_rules"] == true {
		c, _, e := s.client("")
		if e != nil {
			return nil, e
		}
		cfg, e := c.Config(q.Context(), q.key)
		if e != nil {
			return nil, e
		}
		if !cfg.Writable() {
			return nil, cf.Readonly()
		}
		rules = []M{}
		ingress := cfg.Rules()
		for i, v := range ingress {
			m := cf.Obj(v)
			service := cf.Str(m, "service")
			if i == len(ingress)-1 && (service == "hello_world" || strings.HasPrefix(service, "http_status:")) {
				continue
			}
			m["is_catch_all"] = i == len(ingress)-1
			m["origin_request"] = cf.Origin(cf.Obj(m["originRequest"]))
			rules = append(rules, m)
		}
	} else if cf.Str(q.body, "service") == "" {
		return nil, cf.Invalid("缺少源站地址")
	}
	results := []any{}
	for _, v := range rules {
		result := probe.Run(q.Context(), s.cfg, v)
		if v["is_catch_all"] == true {
			result["is_catch_all"] = true
		}
		results = append(results, cf.Safe(s.red, result))
	}
	return M{"probe_location": "container", "note": "探测在面板运行环境中执行，localhost/127.0.0.1 指向容器自身。", "results": results}, nil
}

func (s *Server) run(q *request) (any, error) {
	r := s.runners.Get(q.key)
	action := path.Base(q.URL.Path)
	if action == "logs" {
		return M{"boot_id": r.Logs.BootID, "items": r.Logs.Tail(q.limit(200))}, nil
	}
	defer s.lock(q.key)()
	if action == "runner" {
		var c *cf.Client
		if q.body["mode"] != "manage_only" || q.body["fetch_token_from_cf"] == true ||
			cf.Str(q.body, "tunnel_token") != "" {
			var e error
			c, _, e = s.client("")
			if e != nil {
				return nil, e
			}
		}
		v, e := r.Configure(q.Context(), c, q.body)
		return M{"runner": v}, e
	}
	v, e := r.Action(q.Context(), action, q.body["force_duplicate"] == true)
	return M{"runner": v}, e
}

func (s *Server) stream(q *request) (any, error) {
	r := s.runners.Get(q.key)
	ch, cancel := r.Logs.Subscribe()
	defer cancel()
	q.w.Header().Set("Content-Type", "text/event-stream")
	q.w.Header().Set("X-Accel-Buffering", "no")
	ctrl := http.NewResponseController(q.w)
	send := func(kind string, data M) bool {
		if ctrl.SetWriteDeadline(time.Now().Add(10*time.Second)) != nil {
			return false
		}
		_, e := fmt.Fprintf(q.w, "event: %s\ndata: %s\n\n", kind, cf.JSON(data))
		return e == nil && ctrl.Flush() == nil && ctrl.SetWriteDeadline(time.Time{}) == nil
	}
	if !send("status", r.Summary()) {
		return nil, nil
	}
	ticker := time.NewTicker(15 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-q.Context().Done():
			return nil, nil
		case v, ok := <-ch:
			if !ok || !send(v.Kind, v.Data) {
				return nil, nil
			}
		case <-ticker.C:
			var ok bool
			if e := s.db.QueryRow("SELECT EXISTS(SELECT 1 FROM sessions WHERE id=? AND expires>unixepoch())", q.session).
				Scan(&ok); e != nil ||
				!ok ||
				!send("ping", M{"ts": store.Now()}) {
				return nil, nil
			}
		}
	}
}
