package fakecloudflare

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	cf "cf-tunnel-panel/internal/cloudflare"
)

type (
	M      = cf.M
	tunnel struct {
		Info    M
		Version int
		Config  M
		Active  bool
	}
)

type (
	Request struct{ Method, Path, Page, Size, Deleted string }
	Server  struct {
		statsMu      sync.Mutex
		requests     []Request
		active, peak int

		SlowConnections    chan struct{}
		ReleaseConnections chan struct{}
		mu                 sync.Mutex
		tunnels            map[cf.Key]*tunnel
		records            map[string][]M
		next               int
	}
)

func New() *Server {
	s := &Server{
		SlowConnections:    make(chan struct{}, 1),
		ReleaseConnections: make(chan struct{}),
		tunnels:            map[cf.Key]*tunnel{},
		records:            map[string][]M{},
		next:               10,
	}
	s.add("11111111111111111111111111111111", "tun1", "nas-prod", "cloudflare", true, M{
		"warp-routing": M{
			"enabled": true,
		},
		"future": M{"large": json.Number("9223372036854775809"), "secret": "private-config-value"},
		"ingress": []M{
			{
				"hostname": "app.example.com",
				"service":  "http://127.0.0.1:8081",
				"extra":    M{"nullable": nil},
				"originRequest": M{
					"tlsTimeout":       0,
					"connectTimeout":   15,
					"keepAliveTimeout": "90s",
					"custom":           M{"tags": []string{"one", "two"}},
				},
			},
			{"hostname": "ssh.example.com", "path": "/admin", "service": "ssh://localhost:22", "other": false},
			{"hostname": "*", "service": "http_status:404", "catchExtra": true},
		},
	})
	s.add("11111111111111111111111111111111", "tun2", "local-demo", "local", false, nil)
	s.add("11111111111111111111111111111111", "tun3", "empty", "cloudflare", false, nil)
	s.add(
		"22222222222222222222222222222222",
		"tun4",
		"other",
		"cloudflare",
		false,
		M{"ingress": []M{{"service": "hello_world"}}},
	)
	s.records["z1"] = []M{
		{"id": "r1", "type": "A", "name": "conflict.example.com", "content": "192.0.2.1", "proxied": false, "ttl": 60},
		{
			"id":      "r2",
			"type":    "CNAME",
			"name":    "other.example.com",
			"content": "tun4.cfargotunnel.com",
			"proxied": true,
			"ttl":     1,
		},
		{
			"id":      "r3",
			"type":    "CNAME",
			"name":    "app.example.com",
			"content": "tun1.cfargotunnel.com",
			"proxied": true,
			"ttl":     1,
		},
		{
			"id":      "r4",
			"type":    "CNAME",
			"name":    "plain.example.com",
			"content": "tun1.cfargotunnel.com",
			"proxied": false,
			"ttl":     1,
		},
		{
			"id":      "r5",
			"type":    "CNAME",
			"name":    "mixed.example.com",
			"content": "tun1.cfargotunnel.com",
			"proxied": true,
			"ttl":     1,
		},
		{"id": "r6", "type": "TXT", "name": "mixed.example.com", "content": "existing", "proxied": false, "ttl": 1},
	}
	return s
}

func (s *Server) add(a, id, name, src string, active bool, data M) *tunnel {
	status := "inactive"
	if active {
		status = "healthy"
	}
	t := &tunnel{
		Info: M{
			"id":          id,
			"name":        name,
			"account_tag": a,
			"config_src":  src,
			"status":      status,
			"created_at":  time.Now().UTC().Format(time.RFC3339),
		},
		Active: active,
		Config: data,
	}
	s.tunnels[cf.Key{Account: a, Tunnel: id}] = t
	return t
}

func Token(a, t string) string {
	return base64.StdEncoding.EncodeToString(cf.JSON(M{"a": a, "t": t, "s": "ZmFrZS1zZWNyZXQ="}))
}

func send(w http.ResponseWriter, status int, m M) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write(cf.JSON(m))
}

func reject(w http.ResponseWriter, n int) {
	send(w, n, M{"success": false, "errors": []M{{"code": n, "message": "fake request denied"}}})
}
func ok(w http.ResponseWriter, v any) { send(w, 200, M{"success": true, "result": v}) }
func page(w http.ResponseWriter, r *http.Request, rows []M) {
	p, _ := strconv.Atoi(r.URL.Query().Get("page"))
	p = max(p, 1)
	n := len(rows)
	start := min(n, p-1)
	out := append([]M{}, rows[start:min(n, start+1)]...)
	info := M{"page": p, "per_page": 1, "total_pages": n, "total_count": n, "count": len(out)}
	switch r.Header.Get("Authorization") {
	case "Bearer no-pages":
		delete(info, "total_pages")
	case "Bearer no-totals":
		delete(info, "total_pages")
		delete(info, "total_count")
	case "Bearer early-end":
		delete(info, "total_pages")
		info["total_count"] = n + 1
	case "Bearer inflated":
		info["total_count"] = n + 1
	case "Bearer wrong-page":
		info["page"] = p + 1
	case "Bearer repeated":
		if n > 0 {
			out = rows[:1]
		}
	}
	send(w, 200, M{"success": true, "result": out, "result_info": info})
}

func (s *Server) Requests() ([]Request, int) {
	s.statsMu.Lock()
	defer s.statsMu.Unlock()
	return append([]Request{}, s.requests...), s.peak
}

func (s *Server) track(r *http.Request, path string) func() {
	s.statsMu.Lock()
	defer s.statsMu.Unlock()
	q := r.URL.Query()
	s.requests = append(s.requests, Request{r.Method, path, q.Get("page"), q.Get("per_page"), q.Get("is_deleted")})
	if !strings.HasSuffix(path, "/connections") {
		return func() {}
	}
	s.active++
	s.peak = max(s.active, s.peak)
	return func() { s.statsMu.Lock(); s.active--; s.statsMu.Unlock() }
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	path := strings.TrimPrefix(r.URL.Path, "/client/v4")
	if path == "/healthz" {
		ok(w, true)
		return
	}
	defer s.track(r, path)()
	auth := r.Header.Get("Authorization")
	token := strings.TrimPrefix(auth, "Bearer ")
	if token == "timeout-connections" &&
		(strings.HasSuffix(path, "/connections") || strings.HasSuffix(path, "/dns_records")) {
		<-r.Context().Done()
		return
	}
	if token == "slow-connections" && strings.HasSuffix(path, "/connections") {
		select {
		case s.SlowConnections <- struct{}{}:
		default:
		}
		select {
		case <-r.Context().Done():
			return
		case <-s.ReleaseConnections:
		case <-time.After(8 * time.Second):
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if auth == token || token == "" || token == "invalid" {
		reject(w, 403)
		return
	}
	if token == "redirect" {
		http.Redirect(w, r, "/accounts", http.StatusFound)
		return
	}
	if token == "no-accounts" && path == "/accounts" || token == "no-zones" && path == "/zones" ||
		token == "no-dns" && strings.Contains(path, "dns_records") ||
		token == "no-connections" && strings.HasSuffix(path, "/connections") ||
		token == "no-config" && strings.HasSuffix(path, "/configurations") {
		reject(w, 403)
		return
	}
	if r.Method == "GET" && scenario(w, r, path, token) {
		return
	}
	switch path {
	case "/user/tokens/verify":
		ok(w, M{"status": "active", "id": "fake-token-id"})
		return
	case "/accounts":
		items := []M{
			{"id": "11111111111111111111111111111111", "name": "Main"},
			{"id": "22222222222222222222222222222222", "name": "Secondary"},
		}
		if token == "empty-accounts" {
			items = []M{}
		}
		page(w, r, items)
		return
	case "/zones":
		zones := []M{}
		for i, name := range []string{"example.com", "sub.example.com", "example.net"} {
			acct := "11111111111111111111111111111111"
			if i == 2 {
				acct = "22222222222222222222222222222222"
			}
			if a := r.URL.Query().Get("account.id"); a != "" && a != acct {
				continue
			}
			zones = append(
				zones,
				M{"id": fmt.Sprint("z", i+1), "name": name, "status": "active", "account": M{"id": acct}},
			)
		}
		page(w, r, zones)
		return
	}
	parts := strings.Split(strings.Trim(path, "/"), "/")
	if len(parts) < 3 {
		reject(w, 404)
		return
	}
	var body M
	if r.ContentLength != 0 {
		d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<20))
		d.UseNumber()
		if d.Decode(&body) != nil {
			reject(w, 400)
			return
		}
	}
	if parts[0] == "zones" && parts[2] == "dns_records" {
		s.dns(w, r, parts[1], body)
		return
	}
	if parts[0] != "accounts" || parts[2] != "cfd_tunnel" {
		reject(w, 404)
		return
	}
	a := parts[1]
	if len(parts) == 3 {
		if r.Method == "POST" {
			s.next++
			t := s.add(a, fmt.Sprint("tun", s.next), cf.Str(body, "name"), "cloudflare", false, nil)
			ok(w, t.Info)
			return
		}
		all := []M{}
		for k, t := range s.tunnels {
			if k.Account == a {
				all = append(all, t.Info)
			}
		}
		sort.Slice(all, func(i, j int) bool { return cf.Str(all[i], "id") < cf.Str(all[j], "id") })
		switch token {
		case "malformed":
			if len(all) > 0 {
				all[0] = M{"id": "../invalid", "name": "policy-secret"}
			}
			if len(all) > 1 {
				all[1] = M{
					"id":            "tun2",
					"name":          "legacy",
					"remote_config": true,
					"connections":   M{"secret": "policy-secret"},
				}
			}
		case "timeout-connections":
			for i := range 12 {
				all = append(all, M{"id": fmt.Sprint("extra", i)})
			}
		}
		page(w, r, all)
		return
	}
	k := cf.Key{Account: a, Tunnel: parts[3]}
	t := s.tunnels[k]
	if t == nil {
		reject(w, 404)
		return
	}
	if len(parts) == 4 {
		if r.Method == "DELETE" {
			if t.Active || token == "deny-delete" {
				reject(w, 409)
				return
			}
			delete(s.tunnels, k)
		}
		ok(w, t.Info)
		return
	}
	switch parts[4] {
	case "token":
		if token == "deny-token" {
			reject(w, 403)
			return
		}
		ok(w, Token(a, k.Tunnel))
	case "connections":
		if r.Method == "DELETE" {
			t.Active = false
			ok(w, nil)
			return
		}
		rows := []M{}
		if t.Active {
			rows = append(
				rows,
				M{
					"id":      "client1",
					"version": "2026.1.0",
					"conns": []M{
						{
							"id":                   "conn1",
							"origin_ip":            "192.0.2.25",
							"colo_name":            "HKG",
							"opened_at":            t.Info["created_at"],
							"is_pending_reconnect": false,
						},
					},
				},
			)
		}
		page(w, r, rows)
	case "configurations":
		if t.Info["config_src"] != "cloudflare" {
			reject(w, 404)
			return
		}
		if r.Method == "GET" && t.Config == nil && t.Version == 0 && k.Tunnel != "tun3" {
			ok(w, nil)
			return
		}
		if r.Method == "PUT" {
			t.Version++
			t.Config = cf.Obj(body["config"])
			if token == "drop-top" {
				delete(t.Config, "future")
			}
			if token == "normalize-write" {
				t.Config["warp-routing"] = M{"enabled": false}
				t.Version++
			}
			if token == "lost-write-response" {
				reject(w, 502)
				return
			}
		}
		result := M{
			"source":     "cloudflare",
			"version":    t.Version,
			"config":     t.Config,
			"created_at": t.Info["created_at"],
		}
		switch token {
		case "empty-object":
			result["config"] = M{}
		case "empty-ingress":
			result["config"] = M{"ingress": []M{}}
		case "bad-empty":
			result["version"] = 1
			result["config"] = M{}
		case "bad-null":
			result["version"] = 1
			result["config"] = nil
		case "missing-config":
			delete(result, "config")
		case "deny-config":
			reject(w, 200)
			return
		case "not-found-config":
			reject(w, 404)
			return
		case "duplicate-config":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write(
				[]byte(
					`{"success":true,"result":{"source":"cloudflare","version":0,"config":{"ingress":[],"ingress":[]}}}`,
				),
			)
			return
		}
		if token == "unknown-source" {
			result["source"] = "unknown"
		}
		if token == "missing-version" {
			delete(result, "version")
		}
		ok(w, result)
	case "external-edit":
		if r.Method != "POST" {
			reject(w, 405)
			return
		}
		if t.Config == nil {
			t.Config = M{}
		}
		t.Config["external"] = time.Now().UnixNano()
		if body["same_version"] != true {
			t.Version++
		}
		ok(w, t.Config)
	default:
		reject(w, 404)
	}
}

func (s *Server) dns(w http.ResponseWriter, r *http.Request, z string, body M) {
	name := r.URL.Query().Get("name")
	if r.Method == "POST" {
		name = cf.Str(body, "name")
	}
	rows := []M{}
	for _, rec := range s.records[z] {
		if name == "" || rec["name"] == name {
			rows = append(rows, rec)
		}
	}
	if r.Method != "POST" {
		page(w, r, rows)
		return
	}
	if len(rows) > 0 || body == nil {
		reject(w, 409)
		return
	}
	s.next++
	body["id"] = fmt.Sprint("r", s.next)
	s.records[z] = append(s.records[z], body)
	if name == "race.example.com" {
		reject(w, 409)
		return
	}
	ok(w, body)
}
