package main

import (
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestLocalHealthcheck(t *testing.T) {
	t.Setenv("HTTP_PROXY", "http://127.0.0.1:1")
	for _, status := range []int{200, 302, 503} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != "GET" || r.URL.Path != "/healthz" {
				t.Errorf("请求错误 %s %s", r.Method, r.URL.Path)
			}
			if status == 302 {
				w.Header().Set("Location", "/other")
			}
			w.WriteHeader(status)
		}))
		_, port, err := net.SplitHostPort(srv.Listener.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		err = healthcheck("ignored.invalid:" + port)
		srv.Close()
		if (err == nil) != (status == 200) {
			t.Fatalf("状态 %d，错误 %v", status, err)
		}
	}
	for _, bad := range []string{"localhost", ":0", ":65536", ":invalid"} {
		if healthcheck(bad) == nil {
			t.Fatalf("接受无效地址 %s", bad)
		}
	}
}
