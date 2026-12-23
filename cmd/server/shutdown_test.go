package main

import (
	"bytes"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"cf-tunnel-panel/internal/testutil/fakecloudflare"

	cf "cf-tunnel-panel/internal/cloudflare"
)

func TestShutdownWithSSE(t *testing.T) {
	if os.Getenv("PANEL_SHUTDOWN_TEST") == "child" {
		if e := run(); e != nil {
			t.Fatal(e)
		}
		return
	}
	must := func(e error) {
		t.Helper()
		if e != nil {
			t.Fatal(e)
		}
	}
	upstream := httptest.NewServer(fakecloudflare.New())
	defer upstream.Close()
	dir := t.TempDir()
	listener, e := net.Listen("tcp", "127.0.0.1:0")
	must(e)
	addr := listener.Addr().String()
	must(listener.Close())
	executable, e := os.Executable()
	must(e)
	cmd := exec.Command(executable, "-test.run=^TestShutdownWithSSE$")
	cmd.Env = []string{
		"PANEL_SHUTDOWN_TEST=child",
		"PANEL_CF_API_BASE_URL=" + upstream.URL + "/client/v4",
		"PANEL_LISTEN_ADDR=" + addr,
		"PANEL_DATA_DIR=" + dir,
		"GORACE=atexit_sleep_ms=0",
	}
	var logs bytes.Buffer
	cmd.Stdout, cmd.Stderr = &logs, &logs
	must(cmd.Start())
	defer func() {
		if cmd.ProcessState == nil {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
		}
	}()
	deadline := time.Now().Add(6 * time.Second)
	for healthcheck(addr) != nil {
		if time.Now().After(deadline) {
			t.Fatal("服务未启动")
		}
		time.Sleep(25 * time.Millisecond)
	}
	token, e := os.ReadFile(filepath.Join(dir, "setup.token"))
	must(e)
	jar, e := cookiejar.New(nil)
	must(e)
	client := http.Client{Jar: jar, Timeout: 5 * time.Second}
	url := "http://" + addr + "/api/v1"
	data := cf.JSON(cf.M{"username": "admin", "password": "setup-pass", "setup_token": string(token)})
	req, e := http.NewRequest("POST", url+"/auth/setup", bytes.NewReader(data))
	must(e)
	req.Header.Set("X-CF-Panel-Request", "1")
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", "http://"+addr)
	resp, e := client.Do(req)
	if e != nil {
		t.Fatal(e)
	}
	must(resp.Body.Close())
	if resp.StatusCode != 201 {
		t.Fatalf("初始化失败 %d", resp.StatusCode)
	}
	base := url + "/cloudflare/profiles"
	req, e = http.NewRequest("POST", base, bytes.NewReader(cf.JSON(cf.M{"name": "test", "api_token": "no-dns"})))
	must(e)
	req.Header.Set("X-CF-Panel-Request", "1")
	req.Header.Set("Content-Type", "application/json")
	created, e := client.Do(req)
	if e != nil {
		t.Fatal(e)
	}
	must(created.Body.Close())
	if created.StatusCode != 201 {
		t.Fatal(created.StatusCode)
	}
	list, e := client.Get(url + "/accounts/11111111111111111111111111111111/tunnels")
	if e != nil {
		t.Fatal(e)
	}
	must(list.Body.Close())
	if list.StatusCode != 200 {
		t.Fatal(list.StatusCode)
	}
	stream, e := client.Get(url + "/accounts/11111111111111111111111111111111/tunnels/tun1/runner/logs/stream")
	if e != nil {
		t.Fatal(e)
	}
	defer func() { _ = stream.Body.Close() }()
	if stream.Header.Get("Content-Type") != "text/event-stream" {
		t.Fatalf("SSE 连接失败 %d", stream.StatusCode)
	}
	start := time.Now()
	must(cmd.Process.Signal(syscall.SIGTERM))
	must(cmd.Wait())
	if time.Since(start) >= 2*time.Second {
		t.Fatal("SSE 阻塞服务停机")
	}
	if bytes.Contains(logs.Bytes(), token) || !bytes.Contains(logs.Bytes(), []byte("setup.token")) {
		t.Fatal("初始化日志未仅提示文件路径")
	}
}
