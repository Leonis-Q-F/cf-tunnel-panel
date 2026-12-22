package api_test

import (
	"io"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"cf-tunnel-panel/internal/api"
	"cf-tunnel-panel/internal/config"
)

func TestFrontendFallback(t *testing.T) {
	dir := t.TempDir()
	check(t, os.Mkdir(filepath.Join(dir, "assets"), 0o700))
	for name, data := range map[string]string{"index.html": "<!doctype html><title>panel</title>", "assets/app.js": "export default 1", "assets/style.css": "body {}", "assets/icon.svg": "<svg/>"} {
		check(t, os.WriteFile(filepath.Join(dir, name), []byte(data), 0o600))
	}
	cfg := config.Config{
		DataDir:       t.TempDir(),
		SessionTTL:    time.Hour,
		LogRingSize:   20,
		AdminUser:     "admin",
		AdminPassword: "test-password",
	}
	panel, e := api.NewServer(cfg, os.DirFS(dir))
	check(t, e)
	defer func() { check(t, panel.Close()) }()
	server := httptest.NewServer(panel)
	defer server.Close()
	for _, tt := range []struct {
		path                 string
		status               int
		mime, cache, content string
	}{
		{"/", 200, "text/html", "no-cache", "<title>panel</title>"},
		{"/tunnels/tun1", 200, "text/html", "no-cache", "<title>panel</title>"},
		{"/assets/app.js", 200, "javascript", "immutable", "export default"},
		{"/assets/style.css", 200, "text/css", "immutable", "body"},
		{"/assets/icon.svg", 200, "image/svg+xml", "immutable", "<svg"},
		{"/assets/missing.js", 404, "text/plain", "", "404"},
		{"/assets/", 404, "text/plain", "", "404"},
		{"/api/v1/missing", 404, "application/json", "", "NOT_FOUND"},
		{"/api", 404, "application/json", "", "NOT_FOUND"},
		{"/healthz", 200, "application/json", "", "ok"},
	} {
		t.Run(tt.path, func(t *testing.T) {
			resp, err := server.Client().Get(server.URL + tt.path)
			check(t, err)
			defer func() { _ = resp.Body.Close() }()
			b, err := io.ReadAll(resp.Body)
			check(t, err)
			if resp.StatusCode != tt.status || !strings.Contains(resp.Header.Get("Content-Type"), tt.mime) ||
				!strings.Contains(resp.Header.Get("Cache-Control"), tt.cache) ||
				!strings.Contains(string(b), tt.content) {
				t.Fatalf("响应错误 %d %v %s", resp.StatusCode, resp.Header, b)
			}
		})
	}
}
