package api_test

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"cf-tunnel-panel/internal/crypto"

	cf "cf-tunnel-panel/internal/cloudflare"
)

func (p *panel) rotate(key string) M {
	p.t.Helper()
	return cf.Obj(p.call("PUT", profiles+"/"+p.id, M{"api_token": key}, 200)["profile"])
}

func TestListDiagnostics(t *testing.T) {
	p := newPanel(t, true)
	for _, test := range []struct {
		key      string
		n        int
		complete bool
	}{
		{"no-dns", 3, true},
		{"no-pages", 3, true},
		{"no-totals", 3, true},
		{"inflated", 3, false},
		{"early-end", 3, false},
		{"null-list", 0, false},
		{"repeated", 1, false},
		{"malformed", 2, false},
		{"warp", 0, true},
	} {
		p.rotate(test.key)
		r := p.call("GET", tunnels, nil, 200)
		equal(t, r["profile_id"], p.id)
		equal(t, r["profile_name"], "main")
		equal(t, r["account_id"], account)
		equal(t, r["list_complete"], test.complete)
		rows := cf.Array(r["items"])
		equal(t, len(rows), test.n)
		if !test.complete || test.key == "warp" {
			equal(t, len(cf.Array(r["warnings"])) > 0, true)
		}
		if test.key == "malformed" {
			equal(t, cf.Obj(rows[0])["remote_config"], true)
		}
		if test.key == "warp" {
			equal(t, r["other_tunnel_types_count"], 1)
		}
	}
	p.rotate("wrong-page")
	equal(t, code(p.call("GET", tunnels, nil, 502)), "UPSTREAM_ERROR")
	calls, _ := p.service.Requests()
	general := 0
	for _, r := range calls {
		if strings.HasPrefix(r.Path, "/zones") || strings.Contains(r.Path, "invalid") {
			t.Fatal(r)
		}
		if strings.HasSuffix(r.Path, "/tunnels") {
			general++
			equal(t, r.Size, "20")
			equal(t, r.Deleted, "false")
		}
	}
	equal(t, general, 1)
}

func TestStrictGuards(t *testing.T) {
	p := newPanel(t, true)
	marker := filepath.Join(p.c.DataDir, "started")
	check(t, os.WriteFile(p.c.CloudflaredBinary, []byte("#!/bin/sh\ntouch "+marker+"\n"), 0o700))
	p.call("PUT", tunnel+"/runner", M{"mode": "manage_and_run", "fetch_token_from_cf": true}, 200)
	for _, key := range []string{"no-connections", "failed-connections", "null-connections", "null-conns", "missing-conns", "inflated"} {
		p.rotate(key)
		summary := cf.Obj(cf.Array(p.call("GET", tunnels, nil, 200)["items"])[0])
		equal(t, summary["connections_unknown"], true)
		equal(t, cf.Str(summary, "connections_warning") != "", true)
		equal(t, cf.Obj(p.call("GET", tunnel, nil, 200)["tunnel"])["connections_unknown"], true)
		status := 502
		if key == "no-connections" {
			status = 403
		}
		p.call("POST", tunnel+"/runner/start", M{"force_duplicate": true}, status)
		p.call("DELETE", tunnel, nil, status)
		p.call("DELETE", tunnel+"?cleanup_connections=true", nil, status)
	}
	for _, key := range []string{"null-dns", "inflated", "wrong-page", "repeated"} {
		p.rotate(key)
		equal(
			t,
			code(p.call("POST", tunnel+"/dns/cname", M{"hostname": "new.example.com", "zone_id": "z1"}, 502)),
			"UPSTREAM_ERROR",
		)
	}
	if _, e := os.Stat(marker); !os.IsNotExist(e) {
		t.Fatal("状态未知时启动了连接器")
	}
	calls, _ := p.service.Requests()
	for _, r := range calls {
		equal(t, r.Method, "GET")
	}
}

func TestConnectionBudget(t *testing.T) {
	t.Parallel()
	p := newPanel(t, true)
	p.rotate("timeout-connections")
	p.client.Timeout = 12 * time.Second
	start := time.Now()
	rows := cf.Array(p.call("GET", tunnels, nil, 200)["items"])
	equal(t, len(rows), 15)
	for _, row := range rows {
		equal(t, cf.Obj(row)["connections_unknown"], true)
	}
	calls, peak := p.service.Requests()
	equal(t, peak, 6)
	equal(t, len(calls), 21)
	if time.Since(start) > 10*time.Second {
		t.Fatal("连接检查超出总时限")
	}
}

func TestPermissions(t *testing.T) {
	p := newPanel(t, true)
	const pending = "read_write_unconfirmed"
	for _, test := range []struct{ key, accounts, zones, tunnel, dns string }{
		{"real-write", "readable", "readable", "read_write", "read_write"},
		{"tunnel-missing-scope", "readable", "readable", pending, pending},
		{"dns-missing-scope", "readable", "readable", pending, pending},
		{"real-read", "readable", "readable", "read_only", "read_only"},
		{"user-only", "readable", "readable", "read_only", "read_only"},
		{"null-list", "readable", "readable", pending, pending},
		{"null-inconsistent", "readable", "readable", "error", pending},
		{"null-dns", "readable", "readable", pending, pending},
		{"no-dns", "readable", "readable", pending, "denied"},
		{"no-tunnels", "readable", "readable", "denied", pending},
		{"no-accounts", "denied", "readable", pending, pending},
		{"fail-accounts", "error", "readable", pending, pending},
		{"empty-accounts", "readable", "readable", pending, pending},
		{"no-zones", "readable", "denied", pending, "untested"},
		{"account-token", "readable", "readable", "read_write", "read_write"},
		{"allow", "readable", "readable", "read_write", "read_write"},
		{"readonly", "readable", "readable", "read_only", "read_only"},
		{"deny", "readable", "readable", "read_only", pending},
		{"cross", "readable", "readable", "partial", "read_write"},
		{"zone-specific", "readable", "readable", "read_write", "partial"},
		{"nested", "readable", "readable", "read_write", "read_write"},
		{"nested-account", "readable", "readable", "read_write", "partial"},
		{"nested-other-account", "readable", "readable", "read_write", "partial"},
		{"nested-unrelated-account", "readable", "readable", "read_write", "read_only"},
		{"account-only", "readable", "readable", "read_write", "read_only"},
		{"partial", "readable", "readable", "partial", "partial"},
		{"many", "readable", "readable", "partial", "partial"},
	} {
		t.Run(test.key, func(t *testing.T) {
			local := *p
			local.t = t
			local.rotate(test.key)
			v := local.call("POST", profiles+"/"+p.id+"/verify", nil, 200)
			equal(t, v["is_active"], true)
			equal(t, v["profile_id"], p.id)
			if strings.HasSuffix(test.key, "-missing-scope") {
				equal(t, v["policy_inspected"], true)
			}
			if test.key == "account-token" {
				equal(t, v["token_type"], "account")
			}
			permissions := cf.Array(v["permissions"])
			equal(t, len(permissions), 4)
			for i, status := range []string{test.accounts, test.zones, test.tunnel, test.dns} {
				m := cf.Obj(permissions[i])
				feature := []string{"accounts", "zones", "tunnels", "dns"}[i]
				equal(t, m["feature"], feature)
				equal(t, m["status"], status)
				equal(
					t,
					cf.Obj(v["capabilities"])[feature+"_readable"],
					m["read"] == "allowed" || m["read"] == "partial",
				)
			}
			tunnels, dns := cf.Obj(permissions[2]), cf.Obj(permissions[3])
			if test.key == "nested-account" {
				equal(t, dns["detail"], "已确认 2/3 项可写。")
			}
			if test.key == "nested-other-account" {
				equal(t, dns["detail"], "已确认 1/3 项可写。")
			}
			if test.key == "partial" {
				equal(t, tunnels["scope"], "1/2 个账号可读")
				equal(t, tunnels["write"], "unconfirmed")
				equal(t, dns["denied"], 1)
				equal(t, dns["errors"], 1)
			}
			if test.key == "many" {
				equal(t, tunnels["tested"], 5)
				equal(t, tunnels["total_candidates"], 8)
				equal(t, dns["tested"], 10)
				equal(t, dns["total_candidates"], 13)
			}
		})
	}
	for _, key := range []string{
		"forbidden-detail", "no-groups", "wrong-name", "bad-effect", "condition", "conditional", "nested-invalid", "mismatch",
		"unknown-group", "inactive", "disabled", "bad-id", "tunnel-meta", "dns-meta", "extra-constraint",
		"catalog-tunnel-meta", "catalog-dns-meta", "catalog-extra", "empty-groups", "malformed-groups",
		"unknown-resource", "malformed-condition",
		"tunnel-user-scope", "tunnel-empty-scope", "tunnel-unknown-scope",
		"dns-user-scope", "dns-empty-scope", "dns-unknown-scope",
	} {
		p.rotate(key)
		v := p.call("POST", profiles+"/"+p.id+"/verify", nil, 200)
		equal(t, v["warnings"], []string{})
		for _, m := range cf.Array(v["permissions"])[2:] {
			equal(t, cf.Obj(m)["status"], pending)
			if key == "forbidden-detail" {
				equal(t, strings.Contains(cf.Str(cf.Obj(m), "detail"), "API Tokens: Read"), true)
			}
		}
		if key == "forbidden-detail" {
			equal(t, v["policy_inspected"], false)
		}
	}
	p.call("GET", "/audit?limit=100", nil, 200)
	calls, _ := p.service.Requests()
	for _, r := range calls {
		equal(t, r.Method, "GET")
		if strings.HasSuffix(r.Path, "/token") || strings.Contains(r.Path, "policy-secret") {
			t.Fatal(r)
		}
		if strings.HasSuffix(r.Path, "/cfd_tunnel") || strings.HasSuffix(r.Path, "/dns_records") {
			equal(t, r.Page, "1")
			equal(t, r.Size, "1")
		}
	}
}

func TestPinnedProfile(t *testing.T) {
	p := newPanel(t, true)
	first := p.rotate("no-connections")
	second := p.rotate("no-config")
	if first["updated_at"] == second["updated_at"] {
		t.Fatal("轮换后时间戳未更新")
	}
	other := cf.Obj(
		p.call("POST", profiles, M{"name": "second", "api_token": "no-tunnels", "set_active": true}, 201)["profile"],
	)
	p.call("GET", tunnels, nil, 403)
	equal(t, p.call("GET", tunnels+"?profile_id="+p.id, nil, 200)["profile_id"], p.id)
	p.expected = p.id
	equal(t, p.call("GET", tunnels+"?profile_id="+cf.Str(other, "id"), nil, 200)["profile_id"], p.id)
	p.call("GET", tunnel+"/config", nil, 403)
	equal(t, cf.Obj(p.call("GET", tunnel, nil, 200)["config_state"])["source"], "unknown")
	before, _ := p.service.Requests()
	for _, r := range [][2]string{
		{"POST", tunnels},
		{"DELETE", tunnel},
		{"PUT", tunnel + "/config"},
		{"POST", tunnel + "/backups/1/rollback"},
		{"POST", tunnel + "/dns/cname"},
		{"PUT", tunnel + "/runner"},
		{"POST", tunnel + "/runner/start"},
		{"POST", tunnel + "/runner/restart"},
	} {
		equal(t, code(p.call(r[0], r[1], M{"fetch_token_from_cf": true}, 409)), "PROFILE_MISMATCH")
	}
	after, _ := p.service.Requests()
	equal(t, len(after), len(before))
	p.expected = "../bad"
	p.call("GET", tunnels, nil, 400)
	p.call("GET", tunnel+"/runner/logs", nil, 200)
	p.call("GET", tunnel+"/backups", nil, 200)
	p.call("POST", tunnel+"/runner/stop", nil, 200)
}

func TestStrictTimeout(t *testing.T) {
	for _, op := range []struct {
		method, path string
		body         M
	}{
		{"POST", tunnel + "/runner/start", M{"force_duplicate": true}},
		{"DELETE", tunnel + "?cleanup_connections=true", M{}},
		{"POST", tunnel + "/dns/cname", M{"hostname": "new.example.com", "zone_id": "z1"}},
	} {
		t.Run(op.path, func(t *testing.T) {
			t.Parallel()
			p := newPanel(t, true)
			p.client.Timeout = 22 * time.Second
			p.call("PUT", tunnel+"/runner", M{"mode": "manage_and_run", "fetch_token_from_cf": true}, 200)
			p.rotate("timeout-connections")
			equal(t, code(p.call(op.method, op.path, op.body, 502)), "UPSTREAM_ERROR")
			equal(t, p.call("GET", "/system/info", nil, 200)["active_local_runners"], 0)
			calls, _ := p.service.Requests()
			for _, r := range calls {
				equal(t, r.Method, "GET")
			}
		})
	}
}

func TestMixedTunnelPages(t *testing.T) {
	p := newPanel(t, true)
	p.rotate("mixed-page")
	r := p.call("GET", tunnels, nil, 200)
	items := cf.Array(r["items"])
	equal(t, len(items), 2)
	equal(t, cf.Obj(items[0])["id"], "tun1")
	equal(t, cf.Obj(items[1])["id"], "tun2")
	equal(t, r["list_complete"], false)
	if !strings.Contains(string(cf.JSON(r["warnings"])), "已跳过标识无效的隧道") {
		t.Fatal("未报告跳过无效隧道")
	}
}

func TestMalformedTunnelAccounts(t *testing.T) {
	p := newPanel(t, true)
	p.rotate("malformed")
	for _, digit := range []string{"2", "3"} {
		result := p.call("GET", "/accounts/"+strings.Repeat(digit, 32)+"/tunnels", nil, 200)
		equal(t, len(cf.Array(result["items"])), 0)
		equal(t, result["list_complete"], digit == "3")
	}
	v := p.call("POST", profiles+"/"+p.id+"/verify", nil, 200)
	equal(t, cf.Obj(cf.Array(v["permissions"])[2])["readable"], 2)
}

func TestProfileTokenDoesNotChangeResourceIDs(t *testing.T) {
	p := newPanel(t, true)
	create := p.call("POST", profiles, M{"name": "inactive", "api_token": "tun", "set_active": false}, 201)
	path := profiles + "/" + cf.Str(cf.Obj(create["profile"]), "id")
	verify := func() {
		t.Helper()
		items := cf.Array(p.call("GET", tunnels, nil, 200)["items"])
		ids := map[string]bool{}
		for _, item := range items {
			ids[cf.Str(cf.Obj(item), "id")] = true
		}
		for _, id := range []string{"tun1", "tun2", "tun3"} {
			if !ids[id] {
				t.Fatalf("隧道 %s 丢失", id)
			}
		}
		detail := cf.Obj(p.call("GET", tunnel, nil, 200)["tunnel"])
		equal(t, detail["id"], "tun1")
		equal(t, cf.Obj(cf.Array(detail["connectors"])[0])["id"], "conn1")
		created := p.call("POST", tunnels, M{"name": "new"}, 201)
		equal(t, strings.HasPrefix(cf.Str(cf.Obj(created["tunnel"]), "id"), "tun"), true)
		v := p.call("POST", profiles+"/"+p.id+"/verify", nil, 200)
		equal(t, v["token_id"], "fake-token-id")
		equal(t, cf.Obj(cf.Array(v["accounts"])[0])["id"], account)
		equal(t, cf.Obj(cf.Array(v["zones"])[0])["id"], "z1")
		equal(t, cf.Obj(v["capabilities"])["tunnels_readable"], true)
	}
	verify()
	for _, key := range []string{"conn", "111", "fake", "z", "tun"} {
		p.call("PUT", path, M{"api_token": key}, 200)
		verify()
	}
	p.call("DELETE", path, nil, 200)
	verify()
	v := p.call("PUT", profiles+"/"+p.id, M{"name": "tun-conn-111-fake-z1"}, 200)
	equal(t, cf.Obj(v["profile"])["name"], "tun-conn-111-fake-z1")
}

func TestProbeNullPagination(t *testing.T) {
	p := newPanel(t, true)
	client := cf.New(p.c.CloudflareAPIBaseURL, "null-inconsistent", &crypto.Redactor{})
	_, err := client.ListPage(t.Context(), "/accounts/"+account+"/cfd_tunnel", nil, 1)
	var upstream *cf.Error
	if !errors.As(err, &upstream) || upstream.Status != 502 {
		t.Fatal("空响应与分页计数不符时应返回上游错误")
	}
}

func TestSecretIdentifiers(t *testing.T) {
	p := newPanel(t, true)
	verify := profiles + "/" + p.id + "/verify"
	p.rotate("fake-token-id")
	result := p.call("POST", verify, nil, 200)
	equal(t, result["token_id"], "")
	equal(t, result["policy_inspected"], false)
	for _, permission := range cf.Array(result["permissions"])[2:] {
		equal(t, cf.Obj(permission)["status"], "read_write_unconfirmed")
	}
	calls, _ := p.service.Requests()
	for _, call := range calls {
		if strings.Contains(call.Path, "fake-token-id") {
			t.Fatal("令牌进入了策略查询路径")
		}
	}

	p.rotate("echo-account")
	p.call("GET", "/cloudflare/accounts", nil, 502)
	equal(t, p.call("POST", verify, nil, 200)["accounts"], []M{})
	p.rotate("real-write")
	p.call("POST", profiles, M{"name": "other", "api_token": "z1", "set_active": false}, 201)
	p.call("GET", "/cloudflare/zones", nil, 502)
	equal(t, p.call("POST", verify, nil, 200)["zones"], []M{})
	p.rotate("tun1")
	rows := cf.Array(p.call("GET", tunnels, nil, 200)["items"])
	equal(t, len(rows), 2)
	p.call("GET", tunnel, nil, 400)
	p.rotate("tun11")
	p.call("POST", tunnels, M{"name": "test"}, 502)
	calls, _ = p.service.Requests()
	for _, call := range calls {
		if strings.Contains(call.Path, "/echo-account/") || strings.Contains(call.Path, "/cfd_tunnel/tun1") {
			t.Fatal("敏感资源标识进入了请求路径")
		}
	}
}

func TestSecretDisplayFields(t *testing.T) {
	p := newPanel(t, true)
	p.rotate("echo-text")
	for _, result := range []M{
		p.call("POST", profiles+"/"+p.id+"/verify", nil, 200),
		p.call("GET", "/cloudflare/zones", nil, 200),
		p.call("GET", tunnels, nil, 200),
	} {
		body := string(cf.JSON(result))
		if strings.Contains(body, "secret-leak") || strings.Contains(body, "echo-text") {
			t.Fatal("响应包含未脱敏的显示字段")
		}
		rows := cf.Array(result["items"])
		if rows == nil {
			rows = cf.Array(result["zones"])
		}
		equal(t, cf.Obj(rows[0])["status"], "unknown")
	}
}

func TestSecretDNSHostnames(t *testing.T) {
	p := newPanel(t, true)
	const secret = "secret.example.com"
	upstream := p.c.CloudflareAPIBaseURL + "/accounts/" + account + "/cfd_tunnel/tun1/configurations"
	rules := []M{{"hostname": secret, "service": "hello_world"}, {"service": "http_status:404"}}
	p.raw("PUT", upstream, cf.JSON(M{"config": M{"ingress": rules}}), "1", p.url, 200)
	p.rotate(secret)

	checkInvalid := func(row M) {
		t.Helper()
		equal(t, row["status"], "invalid_hostname")
		equal(t, row["hostname"], "[REDACTED]")
		equal(t, row["normalized_hostname"], "")
		equal(t, row["zone_id"], "")
		equal(t, row["records"], []M{})
		equal(t, row["can_create_cname"], false)
	}
	ingress := p.call("POST", tunnel+"/dns/check", nil, 200)
	rows := cf.Array(ingress["results"])
	equal(t, len(rows), 1)
	checkInvalid(cf.Obj(rows[0]))
	calls, _ := p.service.Requests()
	for _, call := range calls {
		if strings.HasPrefix(call.Path, "/zones") {
			t.Fatal("敏感入口域名触发了上游 DNS 请求")
		}
	}

	for _, name := range []string{
		secret, "SECRET.EXAMPLE.COM.", "nested." + secret, "Bearer hidden", "eyJabcdefghijklm.example.com",
	} {
		result := p.call("POST", tunnel+"/dns/check", M{"hostnames": []string{name}}, 200)
		checkInvalid(cf.Obj(cf.Array(result["results"])[0]))
		rejected := p.call("POST", tunnel+"/dns/cname", M{"hostname": name}, 400)
		equal(t, code(rejected), "VALIDATION_ERROR")
		equal(t, cf.Obj(rejected["error"])["message"], "域名无效")
	}
	p.call("GET", "/cloudflare/zones?account_id=bad.account", nil, 400)
	after, _ := p.service.Requests()
	equal(t, len(after), len(calls))

	mixed := p.call("POST", tunnel+"/dns/check", M{"hostnames": []string{"app.example.com", secret}}, 200)
	rows = cf.Array(mixed["results"])
	equal(t, len(rows), 2)
	equal(t, cf.Obj(rows[0])["status"], "matched")
	checkInvalid(cf.Obj(rows[1]))
	after, _ = p.service.Requests()
	lookups := 0
	for _, call := range after {
		if strings.HasSuffix(call.Path, "/dns_records") {
			equal(t, call.Method, "GET")
			lookups++
		}
	}
	equal(t, lookups, 1)
}

func TestInFlightProfileChanges(t *testing.T) {
	for _, method := range []string{"PUT", "DELETE"} {
		t.Run(method, func(t *testing.T) {
			checkInFlightRedaction(t, method)
		})
	}
}

func checkInFlightRedaction(t *testing.T, method string) {
	t.Helper()
	p := newPanel(t, true)
	const secret = "slow-connections"
	p.call("POST", tunnels, M{"name": "prefix-" + secret}, 201)
	p.rotate(secret)
	done := make(chan struct{})
	var body []byte
	var err error
	go func() {
		defer close(done)
		resp, e := p.client.Get(p.base + tunnels)
		if e != nil {
			err = e
			return
		}
		defer func() { _ = resp.Body.Close() }()
		body, err = io.ReadAll(resp.Body)
	}()
	select {
	case <-p.slow:
	case <-time.After(5 * time.Second):
		t.Fatal("未进入连接器查询")
	}
	if method == "PUT" {
		p.rotate("real-write")
	} else {
		p.call("DELETE", profiles+"/"+p.id, nil, 200)
	}
	close(p.service.ReleaseConnections)
	<-done
	check(t, err)
	if strings.Contains(string(body), secret) || !strings.Contains(string(body), "prefix-[REDACTED]") {
		t.Fatal("在途响应未使用原凭据脱敏")
	}
}

func TestReadCache(t *testing.T) {
	p := newPanel(t, true)
	p.c.ReadCacheTTL = 30 * time.Second
	p.restart()
	p.call("POST", "/auth/login", M{"username": p.c.AdminUser, "password": p.c.AdminPassword}, 200)

	p.call("GET", "/cloudflare/accounts", nil, 200)
	p.call("GET", "/cloudflare/zones?account_id="+account, nil, 200)
	p.call("GET", tunnels, nil, 200)
	detail := p.call("GET", tunnel, nil, 200)
	p.call("GET", tunnel+"/config", nil, 200)
	p.call("POST", tunnel+"/dns/check", M{"hostnames": []string{"app.example.com"}}, 200)

	before, _ := p.service.Requests()
	p.call("GET", "/cloudflare/accounts", nil, 200)
	p.call("GET", "/cloudflare/zones?account_id="+account, nil, 200)
	p.call("GET", tunnels, nil, 200)
	p.call("GET", tunnel, nil, 200)
	p.call("GET", tunnel+"/config", nil, 200)
	p.call("POST", tunnel+"/dns/check", M{"hostnames": []string{"app.example.com"}}, 200)
	after, _ := p.service.Requests()
	equal(t, len(after), len(before))

	p.call("GET", tunnel+"?refresh=1", nil, 200)
	afterRefresh, _ := p.service.Requests()
	if len(afterRefresh) <= len(after) {
		t.Fatal("强制刷新未穿透读缓存")
	}

	state := cf.Obj(detail["config_state"])
	p.call(
		"PUT",
		tunnel+"/config",
		M{
			"base_snapshot_id": state["base_snapshot_id"],
			"base_version":     state["version"],
			"base_config_hash": state["config_hash"],
			"operation": M{
				"kind":      "add_rule",
				"insert_at": 0,
				"rule":      M{"hostname": "cached.example.com", "service": "http://127.0.0.1:9001"},
			},
			"summary": "cache invalidation",
		},
		200,
	)
	updated := cf.Obj(p.call("GET", tunnel, nil, 200)["config_state"])
	equal(t, len(cf.Array(updated["rules"])), 3)
}
