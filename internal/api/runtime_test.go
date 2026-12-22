package api_test

import (
	"bufio"
	"bytes"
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
echo "TUNNEL_TOKEN=$TUNNEL_TOKEN Bearer hidden-key --token arg-token fake-api-secret eyJabcde"
echo "ready" >&2
exec sleep 45
`
	check(t, os.WriteFile(p.c.CloudflaredBinary, []byte(fmt.Sprintf(script, marker)), 0o700))
	p.call("GET", "/system/info", nil, 200)
	p.call("POST", profiles, M{"name": "bad", "api_token": fakecloudflare.Token("acc1", "tun1")}, 400)
	equal(t, code(p.call("POST", path+"/start", nil, 409)), "MANAGE_ONLY_MODE")
	if _, e := os.Stat(marker); !os.IsNotExist(e) {
		t.Fatal("仅管理模式启动了进程")
	}
	for _, tok := range []string{fakecloudflare.Token("acc2", "tun1"), fakecloudflare.Token("acc1", "tun4"), "invalid"} {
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
		if strings.Contains(stream.String(), "ready") && strings.Contains(stream.String(), "REDACTED") {
			break
		}
	}
	check(t, scan.Err())
	logs := p.call("GET", path+"/logs", nil, 200)
	for _, v := range []string{fakecloudflare.Token("acc1", "tun1"), "hidden-key", "arg-token", token, "eyJabcde"} {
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
	equal(t, probe("hello_world", nil)["reachable"], true)
	equal(t, probe("http_status:404", nil)["status_code"], 404)
	for _, host := range []string{"169.254.169.254", "169.254.170.2", "[fd00:ec2::254]", "[::ffff:169.254.169.254]"} {
		equal(t, probe("http://"+host, nil)["error"], "禁止访问该地址")
	}
}
