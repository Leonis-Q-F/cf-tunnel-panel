package probe

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"cf-tunnel-panel/internal/config"

	cf "cf-tunnel-panel/internal/cloudflare"
)

func Run(ctx context.Context, c config.Config, rule cf.M) cf.M {
	service := cf.Str(rule, "service")
	proto, _, _ := strings.Cut(service, ":")
	out := cf.M{
		"hostname":     cf.Str(rule, "hostname"),
		"path":         cf.Str(rule, "path"),
		"service":      service,
		"protocol":     proto,
		"reachable":    false,
		"status_code":  0,
		"tls_verified": false,
		"resolved_ip":  "",
		"error":        "",
	}
	start := time.Now()
	err := connect(ctx, c, out, cf.Obj(rule["origin_request"]))
	out["latency_ms"] = time.Since(start).Milliseconds()
	if err != nil {
		out["error"] = err.Error()
	} else {
		out["reachable"] = true
	}
	return out
}

func roots(dir, path string) (*x509.CertPool, error) {
	invalid := errors.New("CA 文件无效或超出允许目录")
	if dir == "" {
		return nil, invalid
	}
	if filepath.IsAbs(path) {
		var e error
		path, e = filepath.Rel(dir, path)
		if e != nil {
			return nil, invalid
		}
	}
	root, e := os.OpenRoot(dir)
	if e != nil {
		return nil, invalid
	}
	defer func() { _ = root.Close() }()
	f, e := root.Open(path)
	if e != nil {
		return nil, invalid
	}
	defer func() { _ = f.Close() }()
	st, e := f.Stat()
	if e != nil || !st.Mode().IsRegular() || st.Size() > 2<<20 {
		return nil, invalid
	}
	b, e := io.ReadAll(io.LimitReader(f, 2<<20))
	pool := x509.NewCertPool()
	if e != nil || !pool.AppendCertsFromPEM(b) {
		return nil, invalid
	}
	return pool, nil
}

func failure(ctx context.Context, e error, stage string) error {
	var n net.Error
	if errors.Is(ctx.Err(), context.DeadlineExceeded) || errors.Is(e, context.DeadlineExceeded) ||
		errors.As(e, &n) && n.Timeout() {
		return errors.New(stage + "超时")
	}
	return errors.New(stage + "失败")
}

func connect(parent context.Context, c config.Config, out, o cf.M) error {
	s := cf.Str(out, "service")
	if s == "hello_world" {
		out["status_code"] = 200
		return nil
	}
	if n, ok := strings.CutPrefix(s, "http_status:"); ok {
		v, e := strconv.Atoi(n)
		if e != nil || v < 100 || v > 599 {
			return errors.New("状态码无效")
		}
		out["status_code"] = v
		return nil
	}
	u, e := url.Parse(s)
	if e != nil || u.User != nil || u.Hostname() == "" {
		return errors.New("源站地址无效")
	}
	ports := map[string]string{"http": "80", "https": "443", "ssh": "22", "rdp": "3389", "smb": "445", "tcp": ""}
	port, ok := ports[u.Scheme]
	if !ok {
		return errors.New("不支持该协议")
	}
	if u.Port() != "" {
		port = u.Port()
	}
	if port == "" {
		return errors.New("缺少端口")
	}
	timeout := c.ProbeTimeout
	if n, ok := cf.Integer(o["connect_timeout"]); ok && n > 0 {
		timeout = min(timeout, time.Duration(n)*time.Second)
	}
	ctx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()
	ips, e := net.DefaultResolver.LookupNetIP(ctx, "ip", u.Hostname())
	if e != nil || len(ips) == 0 {
		return failure(ctx, e, "DNS 解析")
	}
	for _, addr := range ips {
		ip := addr.Unmap().WithZone("")
		if ip.String() == "100.100.100.200" || ip.IsLinkLocalUnicast() || ip.IsUnspecified() ||
			ip.String() == "fd00:ec2::254" ||
			!c.AllowLoopbackProbe && ip.IsLoopback() {
			return errors.New("禁止访问该地址")
		}
	}
	var resolved atomic.Value
	defer func() {
		if v := resolved.Load(); v != nil {
			out["resolved_ip"] = v
		}
	}()
	dial := func(ctx context.Context, _, _ string) (net.Conn, error) {
		var d net.Dialer
		var last error
		for _, ip := range ips {
			conn, err := d.DialContext(ctx, "tcp", net.JoinHostPort(ip.String(), port))
			last = err
			if err == nil {
				resolved.Store(ip.String())
				return conn, nil
			}
		}
		return nil, failure(ctx, last, "连接")
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		conn, e := dial(ctx, "", "")
		if e != nil {
			return e
		}
		return conn.Close()
	}
	cfg := &tls.Config{
		ServerName:         cf.Str(o, "origin_server_name"),
		InsecureSkipVerify: o["no_tls_verify"] == true,
		MinVersion:         tls.VersionTLS12,
	}
	if path := cf.Str(o, "ca_pool"); path != "" {
		cfg.RootCAs, e = roots(c.CACertDir, path)
		if e != nil {
			return e
		}
	}
	tr := &http.Transport{DialContext: dial, Proxy: nil, TLSClientConfig: cfg, DisableKeepAlives: true}
	defer tr.CloseIdleConnections()
	req, e := http.NewRequestWithContext(ctx, "GET", s, nil)
	if e != nil {
		return errors.New("请求无效")
	}
	if host := cf.Str(o, "http_host_header"); host != "" {
		req.Host = host
	}
	resp, e := tr.RoundTrip(req)
	if e != nil {
		return failure(ctx, e, "HTTP 响应或 TLS 握手")
	}
	defer func() { _ = resp.Body.Close() }()
	out["status_code"] = resp.StatusCode
	out["tls_verified"] = resp.TLS != nil && len(resp.TLS.VerifiedChains) > 0
	return nil
}
