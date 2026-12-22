package api_test

import (
	"bufio"
	"bytes"
	"database/sql"
	"encoding/pem"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"cf-tunnel-panel/internal/testutil/fakecloudflare"

	cf "cf-tunnel-panel/internal/cloudflare"
)

func TestRunnerAndStream(t *testing.T) {
	p := newPanel(t, true)
	path := tunnel + "/runner"
	marker := filepath.Join(p.c.DataDir, "runs")
	t.Setenv("PANEL_MASTER_KEY", "not-for-child")
	script := `#!/bin/sh
[ "$*" = "tunnel --no-autoupdate --metrics 127.0.0.1:0 run" ] || exit 2
[ -z "$PANEL_MASTER_KEY" ] && [ -n "$TUNNEL_TOKEN" ] && [ "$NO_AUTOUPDATE" = true ] || exit 3
echo run >> "%s"
echo "TUNNEL_TOKEN=$TUNNEL_TOKEN Bearer hidden-key --token arg-token fake-api-secret eyJabcdefghijklm.jwtpart.signature"
echo 'Updated to new configuration {"ingress":[{"secret":"private-config-value","service":"https://admin:topsecret@10.0.0.1"}]}'
echo '{"client_secret":"child-secret"}'
echo "https://admin:topsecret@10.0.0.1 https://svc:pa'ss@origin.test https://svc:pa','ss@origin.test" \
  "'https://svc:pass@origin.test' 'https://a.com','user@b.com' ['https://a.com'],['user@b.com']"
echo '{"access_token":"private-config-value"}'
echo '{"cookie":"private-config-value"}'
echo 'refresh_token=private-config-value set_cookie=child-secret'
echo "ready"
exec sleep 45
`
	check(t, os.WriteFile(p.c.CloudflaredBinary, []byte(fmt.Sprintf(script, marker)), 0o700))
	p.call("GET", "/system/info", nil, 200)
	p.call(
		"POST",
		profiles,
		M{"name": "bad", "api_token": fakecloudflare.Token("11111111111111111111111111111111", "tun1")},
		400,
	)
	equal(t, code(p.call("POST", path+"/start", nil, 409)), "MANAGE_ONLY_MODE")
	if _, e := os.Stat(marker); !os.IsNotExist(e) {
		t.Fatal("仅管理模式启动了进程")
	}
	for _, tok := range []string{fakecloudflare.Token("22222222222222222222222222222222", "tun1"), fakecloudflare.Token("11111111111111111111111111111111", "tun4"), "invalid"} {
		equal(
			t,
			code(p.call("PUT", path, M{"mode": "manage_and_run", "tunnel_token": tok}, 422)),
			"TUNNEL_TOKEN_MISMATCH",
		)
	}
	p.call("PUT", path, M{"mode": "manage_and_run", "fetch_token_from_cf": true}, 200)
	equal(t, code(p.call("POST", path+"/start", nil, 409)), "REMOTE_CONNECTOR_ACTIVE")
	p.call("PUT", profiles+"/"+p.id, M{"api_token": "no-connections"}, 200)
	p.call("POST", path+"/start", M{"force_duplicate": true}, 403)
	p.call("PUT", profiles+"/"+p.id, M{"api_token": token}, 200)
	resp, e := p.client.Get(p.base + path + "/logs/stream")
	check(t, e)
	defer func() { _ = resp.Body.Close() }()
	equal(t, resp.Header.Get("Content-Type"), "text/event-stream")
	started := p.call("POST", path+"/start", M{"force_duplicate": true}, 200)
	equal(t, cf.Obj(started["runner"])["status"], "running")
	scan := bufio.NewScanner(resp.Body)
	var stream strings.Builder
	for scan.Scan() {
		stream.WriteString(scan.Text())
		if strings.Contains(stream.String(), "ready") && strings.Contains(stream.String(), "CONFIG_PAYLOAD_REDACTED") {
			break
		}
	}
	check(t, scan.Err())
	logs := p.call("GET", path+"/logs", nil, 200)
	boot := cf.Str(logs, "boot_id")
	if boot == "" || !strings.Contains(stream.String(), boot) ||
		!bytes.Contains(cf.JSON(logs), []byte("CONFIG_PAYLOAD_REDACTED")) {
		t.Fatal("日志缺少启动标识或脱敏摘要")
	}
	equal(t, cf.Obj(started["runner"])["boot_id"], boot)
	const masked = "https://[REDACTED]@origin.test"
	const expected = masked + " " + masked + " '" + masked + "' " +
		"'https://a.com','user@b.com' ['https://a.com'],['user@b.com']"
	for _, output := range []string{stream.String(), string(cf.JSON(logs))} {
		if strings.Contains(output, "svc:") || !strings.Contains(output, expected) {
			t.Fatal("日志 URL 凭据脱敏或引号边界错误")
		}
	}
	for _, v := range []string{fakecloudflare.Token("11111111111111111111111111111111", "tun1"), "hidden-key", "arg-token", token, "eyJabcde", "topsecret", "child-secret", "private-config-value"} {
		if strings.Contains(stream.String(), v) || bytes.Contains(cf.JSON(logs), []byte(v)) {
			t.Fatal("日志包含明文令牌")
		}
	}
	if !strings.Contains(stream.String(), "event: log") || !strings.Contains(stream.String(), "event: status") {
		t.Fatal("未收到 SSE 事件")
	}
	stop := p.call("POST", path+"/stop", nil, 200)
	equal(t, cf.Obj(stop["runner"])["pid"], 0)
	p.call("POST", path+"/start", nil, 409)
	p.call("PUT", path, M{"mode": "manage_only"}, 200)
	p.call("POST", path+"/restart", M{"force_duplicate": true}, 409)
	b, e := os.ReadFile(marker)
	check(t, e)
	equal(t, string(b), "run\n")
}

func TestRetryGuardAndCancellation(t *testing.T) {
	p := newPanel(t, true)
	file := filepath.Join(p.c.DataDir, "runs")
	check(t, os.WriteFile(p.c.CloudflaredBinary, []byte("#!/bin/sh\necho run >> "+file+"\nexit 1\n"), 0o700))
	path := tunnel + "/runner"
	p.call("PUT", path, M{"mode": "manage_and_run", "fetch_token_from_cf": true}, 200)
	wait := func(status string) {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			m := p.call("GET", tunnel, nil, 200)
			if cf.Obj(m["runner"])["status"] == status {
				return
			}
			time.Sleep(40 * time.Millisecond)
		}
		t.Fatalf("未进入 %s 状态", status)
	}
	p.call("POST", path+"/start", M{"force_duplicate": true}, 200)
	wait("skipped_remote_active")
	p.call("PUT", path, M{"mode": "manage_and_run", "allow_duplicate_connectors": true}, 200)
	p.call("POST", path+"/start", nil, 200)
	wait("backing_off")
	p.call("POST", path+"/stop", nil, 200)
	time.Sleep(2200 * time.Millisecond)
	b, e := os.ReadFile(file)
	check(t, e)
	equal(t, string(b), "run\nrun\n")
}

func TestOriginProbes(t *testing.T) {
	p := newPanel(t, true)
	probe := func(service string, origin M) M {
		t.Helper()
		v := p.call("POST", tunnel+"/probe", M{"service": service, "origin_request": origin}, 200)
		return cf.Obj(cf.Array(v["results"])[0])
	}
	httpServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Host != "app.internal" {
			w.WriteHeader(400)
			return
		}
		http.Redirect(w, r, "/next", http.StatusTemporaryRedirect)
	}))
	defer httpServer.Close()
	equal(t, probe(httpServer.URL, M{"http_host_header": "app.internal"})["status_code"], 307)
	tlsServer := httptest.NewTLSServer(
		http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(204) }),
	)
	defer tlsServer.Close()
	check(
		t,
		os.WriteFile(
			filepath.Join(p.c.CACertDir, "ca.pem"),
			pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: tlsServer.Certificate().Raw}),
			0o600,
		),
	)
	equal(t, probe(tlsServer.URL, M{"ca_pool": "ca.pem", "origin_server_name": "example.com"})["tls_verified"], true)
	equal(t, probe(tlsServer.URL, M{"no_tls_verify": true})["status_code"], 204)
	equal(t, probe(tlsServer.URL, M{"ca_pool": "../outside.pem"})["reachable"], false)
	l, e := net.Listen("tcp", "127.0.0.1:0")
	check(t, e)
	defer func() { _ = l.Close() }()
	for _, proto := range []string{"tcp", "ssh", "rdp", "smb"} {
		equal(t, probe(proto+"://"+l.Addr().String(), nil)["reachable"], true)
		conn, e := l.Accept()
		check(t, e)
		check(t, conn.Close())
	}
	if !strings.Contains(cf.Str(probe("https://"+l.Addr().String(), M{"connect_timeout": 1}), "error"), "超时") {
		t.Fatal("未识别 TLS 握手超时")
	}
	slow := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { <-r.Context().Done() }))
	defer slow.Close()
	if !strings.Contains(cf.Str(probe(slow.URL, M{"connect_timeout": 1}), "error"), "超时") {
		t.Fatal("未识别 HTTP 响应超时")
	}
	all := p.call("POST", tunnel+"/probe", M{"probe_all_rules": true}, 200)
	equal(t, len(cf.Array(all["results"])), 2)
	for _, service := range []string{"hello_world", tlsServer.URL} {
		state := p.call("GET", tunnel+"/config", nil, 200)
		op := M{
			"kind":      "update_catch_all",
			"catch_all": M{"service": service, "origin_request_patch": M{"no_tls_verify": true}},
		}
		p.call("PUT", tunnel+"/config", mutation(state, op), 200)
		results := cf.Array(p.call("POST", tunnel+"/probe", M{"probe_all_rules": true}, 200)["results"])
		if service == "hello_world" {
			equal(t, len(results), 2)
			continue
		}
		equal(t, len(results), 3)
		equal(t, cf.Obj(results[2])["is_catch_all"], true)
		equal(t, cf.Obj(results[2])["status_code"], 204)
	}
	equal(t, probe("hello_world", nil)["reachable"], true)
	equal(t, probe("http_status:404", nil)["status_code"], 404)
	for _, host := range []string{"169.254.10.1", "100.100.100.200", "[fe80::1]", "[febf::ff]", "169.254.169.254", "169.254.170.2", "[fd00:ec2::254]", "[::ffff:169.254.169.254]"} {
		equal(t, probe("http://"+host, nil)["error"], "禁止访问该地址")
	}
}

func TestDeletePreservesProcessOnFailure(t *testing.T) {
	p := newPanel(t, true)
	check(t, os.WriteFile(p.c.CloudflaredBinary, []byte("#!/bin/sh\nexec sleep 40\n"), 0o700))
	path := tunnel + "/runner"
	p.call("PUT", path, M{"mode": "manage_and_run", "fetch_token_from_cf": true, "auto_start": true}, 200)
	started := p.call("POST", path+"/start", M{"force_duplicate": true}, 200)
	equal(t, code(p.call("DELETE", tunnel, nil, 409)), "REMOTE_CONNECTOR_ACTIVE")
	equal(t, p.call("GET", tunnel, nil, 200)["runner"], started["runner"])
	p.call("PUT", profiles+"/"+p.id, M{"api_token": "deny-delete"}, 200)
	response := p.call("DELETE", tunnel+"?cleanup_connections=true", nil, 502)
	problem := cf.Obj(response["error"])
	equal(t, cf.Obj(problem["details"])["connections_cleaned"], true)
	if !strings.Contains(cf.Str(problem, "message"), "远端连接已清理") {
		t.Fatal("未提示远端连接清理成功")
	}
	equal(t, p.call("GET", tunnel, nil, 200)["runner"], started["runner"])
	p.call("PUT", profiles+"/"+p.id, M{"api_token": token}, 200)
	equal(t, p.call("DELETE", tunnel, nil, 200)["stopped_local_runner"], true)
	info := p.call("GET", "/system/info", nil, 200)
	equal(t, info["active_local_runners"], 0)
	equal(t, info["total_configured_runners"], 0)
}

func TestProfileBindingAndBootSequence(t *testing.T) {
	p := newPanel(t, true)
	path := tunnels + "/tun3/runner"
	marker := filepath.Join(p.c.DataDir, "crashed")
	script := "#!/bin/sh\necho started\nif [ ! -f " + marker + " ];then touch " + marker + ";exit 1;fi\nexec sleep 40\n"
	check(t, os.WriteFile(p.c.CloudflaredBinary, []byte(script), 0o700))
	p.call("PUT", path, M{"mode": "manage_and_run", "fetch_token_from_cf": true, "auto_start": true}, 200)
	other := p.call("POST", profiles, M{"name": "other", "api_token": "no-connections", "set_active": true}, 201)
	p.close()
	db, e := sql.Open("sqlite", filepath.Join(p.c.DataDir, "panel.db"))
	check(t, e)
	_, e = db.Exec("ALTER TABLE tunnel_runners DROP COLUMN profile_id")
	check(t, e)
	check(t, db.Close())
	wait := func(n int) string {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			logs := p.call("GET", path+"/logs", nil, 200)
			items := cf.Array(logs["items"])
			if len(items) == n {
				for i, v := range items {
					equal(t, cf.Obj(v)["seq"], i+1)
					equal(t, cf.Obj(v)["boot_id"], logs["boot_id"])
				}
				return cf.Str(logs, "boot_id")
			}
			time.Sleep(25 * time.Millisecond)
		}
		t.Fatal("未收到自启日志")
		return ""
	}
	p.restart()
	first := wait(1)
	db, e = sql.Open("sqlite", filepath.Join(p.c.DataDir, "panel.db"))
	check(t, e)
	var bound string
	check(t, db.QueryRow("SELECT profile_id FROM tunnel_runners").Scan(&bound))
	check(t, db.Close())
	equal(t, bound, p.id)
	equal(t, wait(2), first)
	p.restart()
	second := wait(1)
	if first == "" || second == "" || first == second {
		t.Fatal("重启时未重置启动标识")
	}
	equal(t, p.call("GET", "/system/info", nil, 200)["active_local_runners"], 1)
	p.call("PUT", profiles+"/"+cf.Str(cf.Obj(other["profile"]), "id"), M{"api_token": "fallback"}, 200)
	p.call("DELETE", profiles+"/"+p.id, nil, 200)
	p.restart()
	if wait(1) == second {
		t.Fatal("凭据回退后启动标识未变")
	}
}

func TestCancelAutoStartAndReadState(t *testing.T) {
	p := newPanel(t, true)
	path := tunnels + "/tun3/runner"
	p.call("PUT", path, M{"mode": "manage_and_run", "fetch_token_from_cf": true, "auto_start": true}, 200)
	p.call("PUT", profiles+"/"+p.id, M{"api_token": "slow-connections"}, 200)
	p.restart()
	select {
	case <-p.slow:
	case <-time.After(5 * time.Second):
		t.Fatal("未进入远端连接检查")
	}
	start := time.Now()
	for {
		resp, e := p.client.Get(p.base + path + "/logs/stream")
		check(t, e)
		scan := bufio.NewScanner(resp.Body)
		scan.Scan()
		scan.Scan()
		check(t, resp.Body.Close())
		if strings.Contains(scan.Text(), "starting") {
			break
		}
		if time.Since(start) > time.Second {
			t.Fatal("启动期间读取状态超时")
		}
		time.Sleep(10 * time.Millisecond)
	}
	equal(t, p.call("GET", "/system/info", nil, 200)["active_local_runners"], 0)
	p.close()
	if time.Since(start) > 2*time.Second {
		t.Fatal("在途连接查询阻塞停机")
	}
}
