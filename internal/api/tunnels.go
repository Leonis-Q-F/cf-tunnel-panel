package api

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"path"
	"strings"
	"sync"
	"time"

	"cf-tunnel-panel/internal/probe"
	"cf-tunnel-panel/internal/store"

	cf "cf-tunnel-panel/internal/cloudflare"
)

const connectionTimeout = 7 * time.Second

type connections struct {
	rows []M
	err  error
}

func lookup(ctx context.Context, c *cf.Client, k cf.Key) connections {
	ctx, cancel := context.WithTimeout(ctx, connectionTimeout)
	defer cancel()
	rows, err := c.Connections(ctx, k)
	return connections{rows, err}
}

func (s *Server) summary(c *cf.Client, k cf.Key, t M, result connections) (M, string) {
	conn, e := result.rows, result.err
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
		"remote_config": t["config_src"] == "cloudflare" ||
			cf.Str(t, "config_src") == "" && t["remote_config"] == true,
	}
	m["status"] = c.Enum(cf.Str(t, "status"), "healthy", "degraded", "down", "inactive")
	m["config_src"] = c.Enum(cf.Str(t, "config_src"), "cloudflare", "local", "")
	for _, field := range []string{"name", "created_at", "conns_active_at", "conns_inactive_at"} {
		m[field] = c.Clean(cf.Str(t, field))
	}
	return m, warning
}

func loadConnections(ctx context.Context, c *cf.Client, keys []cf.Key) []connections {
	ctx, cancel := context.WithTimeout(ctx, connectionTimeout)
	defer cancel()
	results := make([]connections, len(keys))
	jobs := make(chan int)
	var wg sync.WaitGroup
	for range min(len(keys), 6) {
		wg.Go(func() {
			for i := range jobs {
				if ctx.Err() != nil {
					return
				}
				results[i] = lookup(ctx, c, keys[i])
			}
		})
	}
dispatch:
	for i := range keys {
		select {
		case <-ctx.Done():
			break dispatch
		case jobs <- i:
		}
	}
	close(jobs)
	wg.Wait()
	for i, v := range results {
		if v.rows == nil && v.err == nil {
			results[i].err = cf.Upstream("连接器查询超时")
		}
	}
	return results
}

func otherTunnels(ctx context.Context, c *cf.Client, account string) int {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	rows, _ := c.ListPage(ctx, "/accounts/"+account+"/tunnels", url.Values{"is_deleted": {"false"}}, 20)
	n := 0
	for _, t := range rows {
		kind := cf.Str(t, "tun_type")
		if kind == "" {
			kind = cf.Str(t, "type")
		}
		if kind != "" && kind != "cfd_tunnel" {
			n++
		}
	}
	return n
}

func (s *Server) listTunnels(q *request, c *cf.Client, p store.Profile, base string) (any, error) {
	cacheKey := profileScope(p) + "|tunnels|" + q.key.Account
	if !wantRefresh(q.Request) {
		if cached, ok := s.cache.getMap(cacheKey); ok {
			for _, raw := range cf.Array(cached["items"]) {
				if item := cf.Obj(raw); item != nil {
					k := cf.Key{Account: q.key.Account, Tunnel: cf.Str(item, "id")}
					item["runner"] = s.runners.Get(k).Summary()
				}
			}
			return cached, nil
		}
	}
	list, e := c.ListTolerant(q.Context(), base, url.Values{"is_deleted": {"false"}})
	if e != nil {
		return nil, e
	}
	items, warnings := []M{}, []string{}
	if !list.Complete {
		warnings = append(warnings, list.Warning)
	}
	keys := []cf.Key{}
	valid := []M{}
	for _, t := range list.Items {
		id := cf.Str(t, "id")
		if !c.ValidID(id) {
			continue
		}
		keys = append(keys, cf.Key{Account: q.key.Account, Tunnel: id})
		valid = append(valid, t)
	}
	if len(valid) != len(list.Items) {
		list.Complete = false
		warnings = append(warnings, "已跳过标识无效的隧道。")
	}
	results := loadConnections(q.Context(), c, keys)
	unknown := false
	for i, k := range keys {
		m, w := s.summary(c, k, valid[i], results[i])
		items = append(items, m)
		unknown = unknown || w != ""
	}
	if unknown {
		warnings = append(warnings, "部分隧道的连接器状态未知，请检查权限或稍后刷新。")
	}
	other := 0
	if len(items) == 0 && list.Complete {
		other = otherTunnels(q.Context(), c, q.key.Account)
		if other > 0 {
			warnings = append(warnings, "此账号存在其他类型的隧道，面板仅展示 cloudflared 隧道。")
		}
	}
	out := M{
		"items": items, "warnings": warnings, "profile_id": c.ProfileID, "profile_name": c.Clean(p.Name),
		"account_id": q.key.Account, "list_complete": list.Complete, "other_tunnel_types_count": other,
	}
	if list.Complete && !unknown {
		s.cache.set(cacheKey, q.key.Account, "", out)
	}
	return out, nil
}

func (s *Server) tunnels(q *request) (any, error) {
	c, p, e := s.resolve(q, q.Method == "POST")
	if e != nil {
		return nil, e
	}
	base := "/accounts/" + q.key.Account + "/cfd_tunnel"
	if q.Method != "POST" {
		return s.listTunnels(q, c, p, base)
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
	id := cf.Str(t, "id")
	if !c.ValidID(id) {
		return nil, cf.Upstream("隧道 ID 无效")
	}
	q.key.Tunnel = id
	save := q.body["save_tunnel_token"] == true
	r := s.runners.Get(q.key)
	_, e = r.Configure(q.Context(), c, M{"mode": mode, "auto_start": q.body["auto_start"], "fetch_token_from_cf": save})
	warnings := []string{}
	if e != nil {
		warnings = append(warnings, "隧道已创建，本机连接器设置和 Tunnel Token 未保存，请检查权限后重新配置。")
	}
	m, _ := s.summary(c, q.key, t, lookup(q.Context(), c, q.key))
	s.cache.invalidateAccount(q.key.Account)
	q.status = 201
	return M{"tunnel": m, "tunnel_token_saved": save && e == nil, "warnings": warnings}, nil
}

func (s *Server) tunnel(q *request) (any, error) {
	c, p, e := s.resolve(q, q.Method == "DELETE")
	if e != nil {
		return nil, e
	}
	ctx := q.Context()
	k := q.key
	if q.Method == "DELETE" {
		defer s.lock(k)()
		defer s.cache.invalidateTunnel(k.Account, k.Tunnel)
		return s.runners.Get(k).Delete(ctx, c, q.URL.Query().Get("cleanup_connections") == "true")
	}
	var n int
	if e = s.db.QueryRow("SELECT count(*) FROM config_backups WHERE account_id=? AND tunnel_id=?", k.Account, k.Tunnel).
		Scan(&n); e != nil {
		return nil, e
	}
	cacheKey := profileScope(p) + "|tunnel|" + k.Account + "|" + k.Tunnel
	if !wantRefresh(q.Request) {
		if cached, ok := s.cache.getMap(cacheKey); ok {
			runnerSummary := s.runners.Get(k).Summary()
			if tm := cf.Obj(cached["tunnel"]); tm != nil {
				tm["runner"] = runnerSummary
			}
			cached["runner"] = runnerSummary
			cached["backup_count"] = n
			return cached, nil
		}
	}
	var (
		t    M
		tErr error
		conn connections
		wg   sync.WaitGroup
	)
	wg.Go(func() { t, tErr = c.Get(ctx, k.Path()) })
	wg.Go(func() { conn = lookup(ctx, c, k) })
	wg.Wait()
	if tErr != nil {
		return nil, tErr
	}
	if cf.Str(t, "id") != k.Tunnel {
		return nil, cf.Upstream("隧道 ID 不匹配")
	}
	m, warn := s.summary(c, k, t, conn)
	live, cfgErr := c.ConfigFromTunnel(ctx, k, t)
	var state any
	if cfgErr == nil {
		state, cfgErr = s.state(k, live, c)
	}
	if cfgErr != nil {
		state = cf.Config{Source: "unknown"}.View(k, "", c)
	}
	out := M{"tunnel": m, "config_state": state, "runner": m["runner"], "backup_count": n}
	if warn == "" && cfgErr == nil {
		s.cache.set(cacheKey, k.Account, k.Tunnel, out)
		s.cache.set(profileScope(p)+"|config|"+k.Account+"|"+k.Tunnel, k.Account, k.Tunnel, state)
	}
	return out, nil
}

func (s *Server) dns(q *request) (any, error) {
	c, p, e := s.resolve(q, path.Base(q.URL.Path) == "cname")
	if e != nil {
		return nil, e
	}
	if path.Base(q.URL.Path) == "cname" {
		defer s.lock(q.key)()
		result, e := c.CreateDNS(q.Context(), q.key, cf.Str(q.body, "hostname"), cf.Str(q.body, "zone_id"))
		if result["created"] == true {
			q.status = 201
			s.cache.invalidateTunnel(q.key.Account, q.key.Tunnel)
		}
		return result, e
	}
	names := []string{}
	cacheScope := "all"
	if q.body["hostnames"] != nil {
		for _, v := range cf.Array(q.body["hostnames"]) {
			n, _ := v.(string)
			names = append(names, n)
		}
		cacheScope = string(cf.JSON(names))
	}
	cacheKey := profileScope(p) + "|dns|" + q.key.Account + "|" + q.key.Tunnel + "|" + cacheScope
	if !wantRefresh(q.Request) {
		if cached, ok := s.cache.getRaw(cacheKey); ok {
			return cached, nil
		}
	}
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
	}
	results, e := c.Check(q.Context(), q.key, names)
	if e != nil {
		return nil, e
	}
	out := M{"target_cname": strings.ToLower(q.key.Tunnel) + ".cfargotunnel.com", "results": results}
	s.cache.set(cacheKey, q.key.Account, q.key.Tunnel, out)
	return out, nil
}

func (s *Server) probe(q *request) (any, error) {
	c, _, e := s.resolve(q, false)
	if e != nil {
		return nil, e
	}
	rules := []M{q.body}
	if q.body["probe_all_rules"] == true {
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
		results = append(results, cf.Safe(c, result))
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
			c, _, e = s.resolve(q, true)
			if e != nil {
				return nil, e
			}
		}
		v, e := r.Configure(q.Context(), c, q.body)
		if e == nil {
			s.cache.invalidateTunnel(q.key.Account, q.key.Tunnel)
		}
		return M{"runner": v}, e
	}
	var profile *store.Profile
	if action != "stop" {
		_, p, e := s.resolve(q, true)
		if e != nil {
			return nil, e
		}
		profile = &p
	}
	v, e := r.Action(q.Context(), action, q.body["force_duplicate"] == true, profile)
	if e == nil {
		s.cache.invalidateTunnel(q.key.Account, q.key.Tunnel)
	}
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
