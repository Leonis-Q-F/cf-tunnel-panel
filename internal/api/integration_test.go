package api_test

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"cf-tunnel-panel/internal/api"
	"cf-tunnel-panel/internal/config"
	"cf-tunnel-panel/internal/testutil/fakecloudflare"
	"cf-tunnel-panel/internal/webassets"

	cf "cf-tunnel-panel/internal/cloudflare"
)

type M = cf.M

const (
	account  = "11111111111111111111111111111111"
	tunnels  = "/accounts/" + account + "/tunnels"
	tunnel   = "/accounts/11111111111111111111111111111111/tunnels/tun1"
	profiles = "/cloudflare/profiles"
	token    = "fake-api-secret"
)

type panel struct {
	service       *fakecloudflare.Server
	expected      string
	t             *testing.T
	c             config.Config
	base, url, id string
	client        *http.Client
	close         func()
	slow          <-chan struct{}
}

func check(t *testing.T, e error) {
	t.Helper()
	if e != nil {
		t.Fatal(e)
	}
}

func equal(t *testing.T, a, b any) {
	t.Helper()
	if string(cf.JSON(a)) != string(cf.JSON(b)) {
		t.Fatalf("实际 %s，预期 %s", cf.JSON(a), cf.JSON(b))
	}
}

func newPanel(t *testing.T, bootstrap bool) *panel {
	t.Helper()
	service := fakecloudflare.New()
	fake := httptest.NewServer(service)
	t.Cleanup(fake.Close)
	dir := t.TempDir()
	c := config.Config{
		DataDir:              dir,
		CACertDir:            dir,
		CloudflaredBinary:    filepath.Join(dir, "cloudflared"),
		CloudflareAPIBaseURL: fake.URL + "/client/v4",
		SessionTTL:           time.Hour,
		ProbeTimeout:         2 * time.Second,
		LogRingSize:          8,
		AllowLoopbackProbe:   true,
	}
	if bootstrap {
		c.AdminUser = "admin"
		c.AdminPassword = "strong-password"
	}
	server, e := api.NewServer(c, webassets.FS)
	check(t, e)
	web := httptest.NewServer(server)
	closePanel := sync.OnceFunc(func() { web.Close(); check(t, server.Close()) })
	t.Cleanup(closePanel)
	jar, e := cookiejar.New(nil)
	check(t, e)
	p := &panel{
		service: service, slow: service.SlowConnections,
		t: t, close: closePanel,
		c:      c,
		url:    web.URL,
		base:   web.URL + "/api/v1",
		client: &http.Client{Jar: jar, Timeout: 8 * time.Second},
	}
	if bootstrap {
		p.call("POST", "/auth/login", M{"username": c.AdminUser, "password": c.AdminPassword}, 200)
		m := p.call(
			"POST",
			profiles,
			M{"name": "main", "api_token": token, "default_account_id": "11111111111111111111111111111111"},
			201,
		)
		p.id = cf.Str(cf.Obj(m["profile"]), "id")
	}
	return p
}

func (p *panel) restart() {
	p.t.Helper()
	p.close()
	server, e := api.NewServer(p.c, webassets.FS)
	check(p.t, e)
	web := httptest.NewServer(server)
	p.close = sync.OnceFunc(func() { web.Close(); check(p.t, server.Close()) })
	p.t.Cleanup(p.close)
	p.url = web.URL
	p.base = web.URL + "/api/v1"
}

func (p *panel) call(method, path string, data any, want int) M {
	p.t.Helper()
	var body []byte
	if data != nil {
		body = cf.JSON(data)
	}
	return p.raw(method, p.base+path, body, "1", p.url, want)
}

func (p *panel) raw(method, url string, body []byte, csrf, origin string, want int) M {
	p.t.Helper()
	req, e := http.NewRequest(method, url, bytes.NewReader(body))
	check(p.t, e)
	req.Header.Set("X-CF-Panel-Request", csrf)
	if p.expected != "" {
		req.Header.Set("X-CF-Profile-ID", p.expected)
	}
	req.Header.Set("Origin", origin)
	req.Header.Set("Content-Type", "application/json")
	if strings.HasPrefix(url, p.c.CloudflareAPIBaseURL) {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, e := p.client.Do(req)
	check(p.t, e)
	defer func() { _ = resp.Body.Close() }()
	b, e := io.ReadAll(resp.Body)
	check(p.t, e)
	if resp.StatusCode != want {
		p.t.Fatalf("%s %s 得到 %d，预期 %d，响应 %s", method, url, resp.StatusCode, want, b)
	}
	if strings.HasPrefix(url, p.base) &&
		(bytes.Contains(b, []byte("policy-secret")) || bytes.Contains(b, []byte(token)) || bytes.Contains(b, []byte("private-config-value")) || bytes.Contains(b, []byte(fakecloudflare.Token("11111111111111111111111111111111", "tun1")))) {
		p.t.Fatal("响应包含明文凭据")
	}
	v, e := cf.Decode(b)
	check(p.t, e)
	return cf.Obj(v)
}
func code(m M) string { return cf.Str(cf.Obj(m["error"]), "code") }
func TestSetupAndSession(t *testing.T) {
	p := newPanel(t, false)
	equal(t, p.raw("GET", p.url+"/healthz", nil, "", "", 200)["status"], "ok")
	equal(t, p.call("GET", "/auth/status", nil, 200)["requires_setup_token"], true)
	p.call("GET", "/audit", nil, 401)
	p.raw("POST", p.base+"/auth/setup", nil, "", "", 403)
	p.raw("POST", p.base+"/auth/setup", nil, "1", "https://other.invalid", 403)
	p.call("POST", "/auth/setup", M{"setup_token": "bad"}, 403)
	path := filepath.Join(p.c.DataDir, "setup.token")
	st, e := os.Stat(path)
	check(t, e)
	equal(t, st.Mode().Perm(), 0o600)
	b, e := os.ReadFile(path)
	check(t, e)
	data := M{"username": "admin", "password": "setup-pass", "setup_token": string(b)}
	p.call("POST", "/auth/setup", data, 201)
	p.call("POST", "/auth/setup", data, 409)
	if _, e = os.Stat(path); !os.IsNotExist(e) {
		t.Fatal("初始化令牌仍存在")
	}
	other := *p
	jar, e := cookiejar.New(nil)
	check(t, e)
	other.client = &http.Client{Jar: jar}
	other.call("POST", "/auth/login", data, 200)
	p.call("POST", "/auth/password", M{"current_password": "setup-pass", "new_password": "changed-password"}, 200)
	other.call("GET", "/audit", nil, 401)
	other.call("POST", "/auth/password", nil, 401)
	other.call("POST", "/auth/logout", nil, 401)
	if len(cf.Array(p.call("GET", "/audit", nil, 200)["items"])) < 4 {
		t.Fatal("审计记录缺失")
	}
	p.call("POST", "/auth/logout", nil, 200)
	for range 7 {
		p.call("POST", "/auth/login", data, 401)
	}
	equal(t, code(p.call("POST", "/auth/login", data, 429)), "RATE_LIMITED")
}

func TestLogoutDeleteFailure(t *testing.T) {
	p := newPanel(t, true)
	db, e := sql.Open("sqlite", filepath.Join(p.c.DataDir, "panel.db"))
	check(t, e)
	defer func() { check(t, db.Close()) }()
	_, e = db.Exec(`CREATE TRIGGER reject_logout BEFORE DELETE ON sessions
		BEGIN SELECT RAISE(ABORT, 'session deletion failed'); END`)
	check(t, e)
	req, e := http.NewRequest("POST", p.base+"/auth/logout", nil)
	check(t, e)
	req.Header.Set("X-CF-Panel-Request", "1")
	resp, e := p.client.Do(req)
	check(t, e)
	defer func() { _ = resp.Body.Close() }()
	equal(t, resp.StatusCode, 500)
	equal(t, len(resp.Header.Values("Set-Cookie")), 0)
	p.call("GET", "/audit", nil, 200)
}

func TestKey(t *testing.T) {
	p := newPanel(t, true)
	path := filepath.Join(p.c.DataDir, "master.key")
	st, e := os.Stat(path)
	check(t, e)
	equal(t, st.Mode().Perm(), 0o600)
	c := p.c
	c.MasterKey = strings.Repeat("x", 32)
	if _, e = api.NewServer(c, nil); e == nil {
		t.Fatal("错误主密钥被接受")
	}
	check(t, os.Remove(path))
	if _, e = api.NewServer(p.c, nil); e == nil {
		t.Fatal("主密钥被自动替换")
	}
	if _, e = os.Stat(path); !os.IsNotExist(e) {
		t.Fatal("生成了新密钥")
	}
}

func mutation(state, op M) M {
	return M{
		"base_snapshot_id": state["base_snapshot_id"],
		"base_config_hash": state["config_hash"],
		"base_version":     state["version"],
		"operation":        op,
	}
}

func (p *panel) external(same bool) {
	p.t.Helper()
	p.raw(
		"POST",
		p.c.CloudflareAPIBaseURL+"/accounts/11111111111111111111111111111111/cfd_tunnel/tun1/external-edit",
		cf.JSON(M{"same_version": same}),
		"",
		"",
		200,
	)
}

func TestLosslessEditAndRollback(t *testing.T) {
	p := newPanel(t, true)
	url := tunnel + "/config"
	initial := p.call("GET", url, nil, 200)
	equal(t, initial["version"], 0)
	equal(t, initial["readonly"], false)
	original := cf.Obj(initial["raw_config_redacted"])
	rules := cf.Array(original["ingress"])
	op := M{
		"kind":      "update_rule",
		"index":     0,
		"insert_at": 1,
		"rule": M{
			"service":              "http://example.org:1234",
			"origin_request_patch": M{"connect_timeout": 0, "no_tls_verify": false},
		},
	}
	data := mutation(initial, op)
	preview := p.call("POST", url+"/preview", data, 200)
	equal(t, cf.Obj(cf.Array(cf.Obj(preview["diff"])["rule_changes"])[0])["kind"], "reordered")
	if len(cf.Array(preview["warnings"])) == 0 {
		t.Fatal("缺少超时格式警告")
	}
	result := p.call("PUT", url, data, 200)
	state := cf.Obj(result["new_config_state"])
	changed := cf.Array(cf.Obj(state["raw_config_redacted"])["ingress"])
	equal(t, changed[0], rules[1])
	equal(t, changed[2], rules[2])
	first := cf.Obj(rules[0])
	first["service"] = "http://example.org:1234"
	origin := cf.Obj(first["originRequest"])
	origin["connectTimeout"] = 0
	origin["noTLSVerify"] = false
	equal(t, first, changed[1])
	equal(t, cf.Obj(state["raw_config_redacted"])["future"], original["future"])
	equal(t, cf.Obj(original["future"])["large"], json.Number("9223372036854775809"))
	bpath := fmt.Sprintf("%s/backups/%v", tunnel, result["backup_id"])
	backup := p.call("POST", bpath+"/preview", nil, 200)
	equal(t, backup["current_version"], 1)
	rolled := p.call("POST", bpath+"/rollback", mutation(state, nil), 200)
	equal(t, cf.Obj(rolled["new_config_state"])["config_hash"], initial["config_hash"])
	equal(t, len(cf.Array(p.call("GET", tunnel+"/backups", nil, 200)["items"])), 2)
	for _, same := range []bool{true, false} {
		live := p.call("GET", url, nil, 200)
		p.external(same)
		conflict := p.call("PUT", url, mutation(live, op), 409)
		equal(t, code(conflict), "CONFIG_CONFLICT")
		details := cf.Obj(cf.Obj(conflict["error"])["details"])
		for _, key := range []string{"remote_drift_diff", "proposed_vs_remote_diff"} {
			equal(t, cf.Obj(details[key])["has_changes"], true)
		}
		p.call("POST", bpath+"/rollback", mutation(live, nil), 409)
	}
	equal(t, len(cf.Array(p.call("GET", tunnel+"/backups", nil, 200)["items"])), 2)
	for _, name := range []string{"panel.db", "panel.db-wal"} {
		b, e := os.ReadFile(filepath.Join(p.c.DataDir, name))
		check(t, e)
		if bytes.Contains(b, []byte("private-config-value")) || bytes.Contains(b, []byte(token)) {
			t.Fatal("数据库中存在明文敏感数据")
		}
	}
}

func TestWriteFailureAndInvalidConfigurations(t *testing.T) {
	p := newPanel(t, true)
	url := tunnel + "/config"
	state := p.call("GET", url, nil, 200)
	op := M{"kind": "update_rule", "index": 0, "rule": M{"origin_request_patch": M{"tls_timeout": "15s"}}}
	p.call("PUT", url, mutation(state, op), 400)
	p.raw("PUT", p.base+url, []byte(`{"operation":{"kind":"add_rule","kind":"delete_rule"}}`), "1", p.url, 400)
	p.call("PUT", "/accounts/11111111111111111111111111111111/tunnels/tun3/config", mutation(state, op), 400)
	p.call("PUT", "/accounts/11111111111111111111111111111111/tunnels/tun2/config", mutation(state, op), 422)
	valid := mutation(state, M{"kind": "delete_rule", "index": 1})
	for _, v := range []string{"deny-config", "not-found-config", "duplicate-config"} {
		p.call("PUT", profiles+"/"+p.id, M{"api_token": v}, 200)
		p.call("GET", url, nil, 502)
		p.call("PUT", url, valid, 502)
	}
	equal(t, len(cf.Array(p.call("GET", tunnel+"/backups", nil, 200)["items"])), 0)
	p.call("PUT", profiles+"/"+p.id, M{"api_token": "lost-write-response"}, 200)
	p.call("PUT", url, valid, 502)
	equal(t, p.call("GET", url, nil, 200)["version"], 1)
	backups := cf.Array(p.call("GET", tunnel+"/backups", nil, 200)["items"])
	equal(t, len(backups), 1)
	equal(t, cf.Obj(backups[0])["config_hash"], state["config_hash"])
}

func TestRuleOperations(t *testing.T) {
	p := newPanel(t, true)
	url := tunnel + "/config"
	state := p.call("GET", url, nil, 200)
	apply := func(op M) {
		t.Helper()
		state = cf.Obj(p.call("PUT", url, mutation(state, op), 200)["new_config_state"])
	}
	apply(M{"kind": "add_rule", "rule": M{"hostname": "new.example.com", "service": "hello_world"}, "insert_at": 1})
	apply(M{"kind": "reorder_rules", "order": []int{2, 0, 1}})
	apply(M{"kind": "update_rule", "index": 1, "rule": M{"clear_origin_request_fields": []string{"tls_timeout"}}})
	apply(M{"kind": "update_catch_all", "catch_all": M{"service": "http_status:403"}})
	apply(M{"kind": "delete_rule", "index": 2})
	rules := cf.Array(cf.Obj(state["raw_config_redacted"])["ingress"])
	equal(t, len(rules), 3)
	equal(t, cf.Obj(rules[0])["hostname"], "ssh.example.com")
	o := cf.Obj(cf.Obj(rules[1])["originRequest"])
	if _, ok := o["tlsTimeout"]; ok {
		t.Fatal("未清除指定字段")
	}
	equal(t, o["keepAliveTimeout"], "90s")
	equal(t, cf.Obj(rules[2]), M{"hostname": "*", "service": "http_status:403", "catchExtra": true})
}

func TestConcurrentWrite(t *testing.T) {
	p := newPanel(t, true)
	url := tunnel + "/config"
	state := p.call("GET", url, nil, 200)
	data := mutation(state, M{"kind": "delete_rule", "index": 1})
	var wg sync.WaitGroup
	codes := make(chan int, 2)
	for range 2 {
		req, e := http.NewRequest("PUT", p.base+url, bytes.NewReader(cf.JSON(data)))
		check(t, e)
		req.Header.Set("X-CF-Panel-Request", "1")
		wg.Go(func() {
			resp, e := p.client.Do(req)
			if e != nil {
				t.Error(e)
				return
			}
			_ = resp.Body.Close()
			codes <- resp.StatusCode
		})
	}
	wg.Wait()
	close(codes)
	got := map[int]int{}
	for n := range codes {
		got[n]++
	}
	equal(t, got, map[int]int{200: 1, 409: 1})
}

func TestDiscoveryDNSAndCreation(t *testing.T) {
	p := newPanel(t, true)
	verify := profiles + "/" + p.id + "/verify"
	equal(t, len(cf.Array(p.call("POST", verify, nil, 200)["accounts"])), 2)
	equal(
		t,
		len(
			cf.Array(p.call("GET", "/cloudflare/zones?account_id=11111111111111111111111111111111", nil, 200)["items"]),
		),
		2,
	)
	equal(t, len(cf.Array(p.call("GET", "/accounts/11111111111111111111111111111111/tunnels", nil, 200)["items"])), 3)
	local := "/accounts/11111111111111111111111111111111/tunnels/tun2"
	equal(t, p.call("GET", local+"/config", nil, 200)["readonly"], true)
	p.call("PUT", local+"/runner", M{"mode": "manage_and_run"}, 422)
	items := cf.Array(
		p.call("POST", tunnel+"/dns/check", M{"hostnames": []string{"APP.example.com.", "app.example.com", "mixed.example.com", "plain.example.com", "测试.sub.example.com", "badexample.com", "other.example.com", "a.example.net"}}, 200)["results"],
	)
	for i, want := range []string{"matched", "conflict_existing_record", "unproxied_match", "missing", "zone_not_found", "conflict_other_tunnel", "zone_not_found"} {
		equal(t, cf.Obj(items[i])["status"], want)
	}
	equal(t, len(items), 7)
	equal(t, cf.Obj(items[0])["hostname"], "APP.example.com.")
	equal(t, cf.Obj(items[3])["zone_id"], "z2")
	dns := tunnel + "/dns/cname"
	for _, name := range []string{"conflict", "mixed", "other"} {
		equal(t, code(p.call("POST", dns, M{"hostname": name + ".example.com"}, 409)), "DNS_CONFLICT")
	}
	race := p.call("POST", dns, M{"hostname": "race.example.com"}, 200)
	equal(t, race["created"], false)
	equal(t, race["already_matched"], true)
	equal(t, cf.Obj(race["record"])["proxied"], true)
	body := M{"hostname": "new.example.com"}
	equal(t, cf.Obj(p.call("POST", dns, body, 201)["record"])["proxied"], true)
	equal(t, p.call("POST", dns, body, 200)["already_matched"], true)
	equal(t, code(p.call("POST", dns, M{"hostname": "plain.example.com"}, 409)), "DNS_CONFLICT")
	create := p.call(
		"POST",
		"/accounts/11111111111111111111111111111111/tunnels",
		M{"name": "new", "save_tunnel_token": true},
		201,
	)
	equal(t, create["tunnel_token_saved"], true)
	path := "/accounts/11111111111111111111111111111111/tunnels/" + cf.Str(cf.Obj(create["tunnel"]), "id")
	empty := p.call("GET", path+"/config", nil, 200)
	equal(t, empty["is_empty_config"], true)
	equal(t, empty["version"], nil)
	equal(t, empty["source"], "cloudflare")
	equal(t, empty["readonly"], false)
	p.call(
		"PUT",
		path+"/config",
		mutation(empty, M{"kind": "add_rule", "rule": M{"hostname": "x.example.com", "service": "hello_world"}}),
		400,
	)
	p.call("PUT", path+"/config", mutation(empty, M{"kind": "initialize_empty"}), 200)
	p.call("DELETE", path, nil, 200)
	change := func(tok string) { p.call("PUT", profiles+"/"+p.id, M{"api_token": tok}, 200) }
	change("no-accounts")
	equal(
		t,
		cf.Obj(cf.Array(p.call("GET", "/cloudflare/accounts", nil, 200)["items"])[0])["id"],
		"11111111111111111111111111111111",
	)
	change("no-zones")
	equal(t, p.call("GET", "/cloudflare/zones", nil, 200)["complete"], false)
	change("no-config")
	p.call("GET", tunnel+"/config", nil, 403)
	for _, v := range []string{"missing-version", "unknown-source"} {
		change(v)
		equal(t, p.call("GET", tunnel+"/config", nil, 200)["readonly"], true)
	}
	change("redirect")
	p.call("POST", verify, nil, 502)
	p.call("DELETE", profiles+"/"+p.id, nil, 200)
}

func TestConfigBodyProtection(t *testing.T) {
	p := newPanel(t, true)
	url := tunnel + "/config"
	before := p.call("GET", url, nil, 200)
	for _, key := range []string{"missing-config", "bad-null", "bad-empty"} {
		p.call("PUT", profiles+"/"+p.id, M{"api_token": key}, 200)
		state := p.call("GET", url, nil, 200)
		equal(t, state["readonly"], true)
		equal(t, state["base_snapshot_id"], "")
		if key == "missing-config" && !strings.Contains(cf.Str(state, "readonly_reason"), "正文") {
			t.Fatal("缺少只读原因")
		}
		p.call("PUT", url, mutation(before, M{"kind": "delete_rule", "index": 0}), 422)
		p.call("PUT", url, mutation(state, M{"kind": "initialize_empty"}), 400)
	}
	p.call("PUT", profiles+"/"+p.id, M{"api_token": token}, 200)
	equal(t, p.call("GET", url, nil, 200)["config_hash"], before["config_hash"])
	emptyURL := tunnels + "/tun3/config"
	for _, key := range []string{"empty-object", "empty-ingress"} {
		p.call("PUT", profiles+"/"+p.id, M{"api_token": key}, 200)
		empty := p.call("GET", emptyURL, nil, 200)
		equal(t, empty["readonly"], false)
		p.call("POST", emptyURL+"/preview", mutation(empty, M{"kind": "initialize_empty"}), 200)
	}
	p.call("PUT", profiles+"/"+p.id, M{"api_token": token}, 200)
	state := p.call("GET", emptyURL, nil, 200)
	equal(t, state["version"], 0)
	equal(t, state["readonly"], false)
	p.call("PUT", emptyURL, mutation(state, M{"kind": "initialize_empty"}), 200)
}

func TestPartialPatchAndNormalizedResponse(t *testing.T) {
	p := newPanel(t, true)
	upstream := p.c.CloudflareAPIBaseURL + "/accounts/" + account + "/cfd_tunnel/tun1/configurations"
	service := "https://admin:private-config-value@origin.internal:8443"
	rules := []M{
		{"hostname": "测试.example.com", "path": "/keyjson", "service": service},
		{"hostname": "app.example.com", "path": "  /path  ", "service": service},
		{"service": service},
	}
	p.raw("PUT", upstream, cf.JSON(M{"config": M{"ingress": rules}}), "", "", 200)
	read := func() []any {
		data := cf.Obj(p.raw("GET", upstream, nil, "", "", 200)["result"])
		return cf.Array(cf.Obj(data["config"])["ingress"])
	}
	url := tunnel + "/config"
	state := p.call("GET", url, nil, 200)
	first := cf.Obj(cf.Array(state["rules"])[0])
	equal(t, first["path"], "/keyjson")
	equal(t, first["service"], "https://[REDACTED]@origin.internal:8443")
	for _, invalid := range []string{"https://x:0", "http://x:65536", "https://:80", "http://bad host", "http://bad:", "http://bad:-1", cf.Str(first, "service")} {
		p.call("PUT", url, mutation(state, M{"kind": "update_rule", "index": 0, "rule": M{"service": invalid}}), 400)
	}
	for i := range rules {
		patch := M{"origin_request_patch": M{"connect_timeout": 5}}
		op := M{"kind": "update_rule", "index": i, "rule": patch}
		if i == 2 {
			op = M{"kind": "update_catch_all", "catch_all": patch}
		}
		state = cf.Obj(p.call("PUT", url, mutation(state, op), 200)["new_config_state"])
		rules[i]["originRequest"] = M{"connectTimeout": 5}
		equal(t, read(), rules)
	}
	p.call("PUT", profiles+"/"+p.id, M{"api_token": "normalize-write"}, 200)
	patch := M{"path": "", "clear_origin_request_fields": []string{"connect_timeout"}}
	saved := p.call("PUT", url, mutation(state, M{"kind": "update_rule", "index": 0, "rule": patch}), 200)
	delete(rules[0], "originRequest")
	delete(rules[0], "path")
	equal(t, read(), rules)
	equal(t, cf.Obj(saved["new_config_state"])["version"], 6)
	equal(t, cf.Obj(saved["new_config_state"])["config_hash"], p.call("GET", url, nil, 200)["config_hash"])
	for _, data := range []any{saved["warnings"], p.call("GET", "/audit", nil, 200)} {
		if !bytes.Contains(cf.JSON(data), []byte("远端版本号跳跃")) {
			t.Fatal("未记录并发写入警告")
		}
	}
}

func TestAccountCredentialBoundary(t *testing.T) {
	p := newPanel(t, true)
	secret := strings.Repeat("a", 32)
	for _, v := range []any{secret, token, "ABC", strings.Repeat("g", 32), 123, " " + account} {
		p.call("POST", profiles, M{"name": "invalid", "api_token": secret, "default_account_id": v}, 400)
	}
	p.call(
		"POST",
		profiles,
		M{"name": "valid", "api_token": secret, "default_account_id": strings.Repeat("F", 32)},
		201,
	)
	p.call("PUT", profiles+"/"+p.id, M{"default_account_id": secret}, 400)
	equal(t, len(cf.Array(p.call("GET", profiles, nil, 200)["items"])), 2)
	for _, name := range []string{"panel.db", "panel.db-wal"} {
		data, e := os.ReadFile(filepath.Join(p.c.DataDir, name))
		check(t, e)
		if bytes.Contains(data, []byte(secret)) {
			t.Fatal("凭据以明文保存")
		}
	}
}

func TestCreationAndConnectionWarnings(t *testing.T) {
	p := newPanel(t, true)
	p.call("PUT", profiles+"/"+p.id, M{"api_token": "deny-token"}, 200)
	created := p.call(
		"POST",
		tunnels,
		M{"name": "partial", "mode": "manage_and_run", "save_tunnel_token": true, "auto_start": true},
		201,
	)
	equal(t, created["tunnel_token_saved"], false)
	equal(t, len(cf.Array(created["warnings"])), 1)
	equal(t, cf.Obj(cf.Obj(created["tunnel"])["runner"])["auto_start"], false)
	equal(t, len(cf.Array(p.call("GET", tunnels, nil, 200)["items"])), 4)
	p.call("PUT", profiles+"/"+p.id, M{"api_token": "no-connections"}, 200)
	summary := cf.Obj(p.call("GET", tunnel, nil, 200)["tunnel"])
	equal(t, summary["connections_unknown"], true)
	equal(t, summary["connections_warning"], "连接器状态未知（权限不足）")
	p.call("DELETE", tunnel, nil, 403)
}

func TestTrustedProxyChain(t *testing.T) {
	p := newPanel(t, true)
	p.c.TrustProxy = true
	p.restart()
	for i := range 10 {
		data := cf.JSON(M{"username": p.c.AdminUser, "password": p.c.AdminPassword})
		req, e := http.NewRequest("POST", p.base+"/auth/login", bytes.NewReader(data))
		check(t, e)
		req.Header.Set("X-CF-Panel-Request", "1")
		req.Header.Set("Origin", strings.Replace(p.url, "http:", "https:", 1))
		req.Header.Add("X-Forwarded-Proto", "http")
		req.Header.Add("X-Forwarded-Proto", "http, HTTPS")
		req.Header.Add("X-Forwarded-For", fmt.Sprintf("192.0.2.%d", i))
		ip := "203.0.113.1"
		if i == 9 {
			ip = "203.0.113.2"
		}
		req.Header.Add("X-Forwarded-For", "198.51.100.1, "+ip+", malformed")
		res, e := p.client.Do(req)
		if e != nil {
			t.Fatal(e)
		}
		check(t, res.Body.Close())
		if i == 8 {
			equal(t, res.StatusCode, 429)
			continue
		}
		equal(t, res.StatusCode, 200)
		equal(t, res.Cookies()[0].Secure, true)
	}
}

func TestTopLevelVerificationAndInitialJump(t *testing.T) {
	for _, key := range []string{"normalize-write", "drop-top"} {
		t.Run(key, func(t *testing.T) {
			p := newPanel(t, true)
			p.call("PUT", profiles+"/"+p.id, M{"api_token": key}, 200)
			path := tunnel + "/config"
			state := p.call("GET", path, nil, 200)
			result := p.call("PUT", path, mutation(state, M{"kind": "delete_rule", "index": 1}), 502)
			equal(t, code(result), "UPSTREAM_ERROR")
			if !strings.Contains(cf.Str(cf.Obj(result["error"]), "message"), "顶层") {
				t.Fatal("未说明顶层配置差异")
			}
			details := cf.Obj(cf.Obj(result["error"])["details"])
			equal(t, details["base_version"], 0)
			audit := cf.Array(p.call("GET", "/audit?limit=1", nil, 200)["items"])
			equal(t, len(audit), 1)
			entry := cf.Obj(cf.Obj(audit[0])["detail"])
			equal(t, entry["success"], false)
			if key == "normalize-write" {
				equal(t, details["remote_version"], 2)
				if !strings.Contains(string(cf.JSON(details["warnings"])), "远端版本号跳跃（v0") {
					t.Fatal("写后校验失败时未报告版本跳跃")
				}
				equal(t, entry["warnings"], details["warnings"])
			} else {
				equal(t, details["remote_version"], 1)
				equal(t, details["warnings"], []string{})
				equal(t, entry["warnings"], nil)
			}
			equal(t, len(cf.Array(p.call("GET", tunnel+"/backups", nil, 200)["items"])), 1)
		})
	}
	p := newPanel(t, true)
	p.call("PUT", profiles+"/"+p.id, M{"api_token": "normalize-write"}, 200)
	created := p.call("POST", tunnels, M{"name": "fresh"}, 201)
	path := tunnels + "/" + cf.Str(cf.Obj(created["tunnel"]), "id") + "/config"
	state := p.call("GET", path, nil, 200)
	equal(t, state["version"], nil)
	saved := p.call("PUT", path, mutation(state, M{"kind": "initialize_empty"}), 200)
	for _, data := range []any{saved["warnings"], p.call("GET", "/audit", nil, 200)} {
		warning := string(cf.JSON(data))
		if !strings.Contains(warning, "远端版本号跳跃（未初始化") ||
			!strings.Contains(warning, "仅供核对") || strings.Contains(warning, "回滚") {
			t.Fatal("初始化版本跳跃应说明空配置备份仅供核对")
		}
	}
}

func TestLegacyVolumeMigration(t *testing.T) {
	p := newPanel(t, true)
	secret := strings.Repeat("a", 32)
	p.call("POST", profiles, M{"name": "second", "api_token": secret}, 201)
	p.call("POST", profiles, M{"name": "third", "api_token": "other"}, 201)
	url := tunnel + "/config"
	first := p.call("GET", url, nil, 200)
	p.call("PUT", url, mutation(first, M{"kind": "delete_rule", "index": 1}), 200)
	p.close()
	db, e := sql.Open("sqlite", filepath.Join(p.c.DataDir, "panel.db"))
	check(t, e)
	defer func() { _ = db.Close() }()
	var schema string
	check(t, db.QueryRow("SELECT sql FROM sqlite_schema WHERE name='config_backups'").Scan(&schema))
	_, e = db.Exec(
		"ALTER TABLE config_backups RENAME TO prior;" + strings.Replace(
			schema,
			" AUTOINCREMENT",
			"",
			1,
		) + ";INSERT INTO config_backups SELECT * FROM prior;DROP TABLE prior;",
	)
	check(t, e)
	_, e = db.Exec(
		"UPDATE cf_credentials SET default_account_id=CASE WHEN name='third' THEN 'mistyped-token' ELSE ? END",
		secret,
	)
	check(t, e)
	p.restart()
	for _, item := range cf.Array(p.call("GET", profiles, nil, 200)["items"]) {
		equal(t, cf.Obj(item)["default_account_id"], "")
	}
	equal(t, p.call("GET", "/cloudflare/accounts", nil, 200)["fallback_account_id"], "")
	var count int
	check(t, db.QueryRow("SELECT count(*) FROM cf_credentials WHERE default_account_id<>''").Scan(&count))
	equal(t, count, 0)
	bpath := tunnel + "/backups/1/preview"
	preview := p.call("POST", bpath, nil, 200)
	equal(t, cf.Obj(preview["backup"])["config_hash"], first["config_hash"])
	_, e = db.Exec("DELETE FROM config_backups")
	check(t, e)
	state := p.call("GET", url, nil, 200)
	p.external(false)
	p.call("PUT", url, mutation(state, M{"kind": "delete_rule", "index": 0}), 409)
	check(t, db.QueryRow("SELECT seq FROM sqlite_sequence WHERE name='config_backups'").Scan(&count))
	equal(t, count, 1)
	state = p.call("GET", url, nil, 200)
	saved := p.call("PUT", url, mutation(state, M{"kind": "delete_rule", "index": 0}), 200)
	equal(t, saved["backup_id"], 2)
	p.call("POST", bpath, nil, 404)
}
