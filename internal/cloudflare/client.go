package cloudflare

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"cf-tunnel-panel/internal/crypto"
)

type (
	M     = map[string]any
	Error struct {
		Status        int
		Code, Message string
		Details       any
	}
)

func (e *Error) Error() string  { return e.Message }
func Invalid(msg string) error  { return &Error{400, "VALIDATION_ERROR", msg, M{}} }
func Upstream(msg string) error { return &Error{502, "UPSTREAM_ERROR", msg, M{}} }
func Readonly() error {
	return &Error{422, "LOCAL_CONFIG_READONLY", "仅支持远程托管的可写配置", M{}}
}
func Str(m M, k string) string { s, _ := m[k].(string); return s }
func Obj(v any) M              { m, _ := v.(M); return m }
func Array(v any) []any        { a, _ := v.([]any); return a }
func JSON(v any) []byte        { b, _ := json.Marshal(v); return b }

var accountID = regexp.MustCompile("^[a-fA-F0-9]{32}$")

func ValidAccount(s string) bool { return accountID.MatchString(s) }

var validID = regexp.MustCompile("^[a-zA-Z0-9_-]{1,128}$")

func Valid(s string) bool { return validID.MatchString(s) }

type Key struct{ Account, Tunnel string }

func (k Key) Path() string { return "/accounts/" + k.Account + "/cfd_tunnel/" + k.Tunnel }

type Client struct {
	base, token string
	ProfileID   string
	http        *http.Client
	Red         *crypto.Redactor
}

func New(base, token string, r *crypto.Redactor) *Client {
	r.Add(token)
	return &Client{
		base: strings.TrimRight(base, "/"), token: token,
		http: &http.Client{
			Timeout:       15 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
		Red: r,
	}
}

type envelope struct {
	Success bool
	Result  json.RawMessage
	Errors  []struct {
		Code    int
		Message string
	}
	Info struct {
		Page, Count int
		Pages       int `json:"total_pages"`
		Total       int `json:"total_count"`
	} `json:"result_info"`
}

func (c *Client) request(ctx context.Context, method, path string, body any) (envelope, error) {
	var data []byte
	if raw, ok := body.(json.RawMessage); ok {
		data = raw
	} else if body != nil {
		data = JSON(body)
	}
	var res envelope
	req, e := http.NewRequestWithContext(ctx, method, c.base+path, bytes.NewReader(data))
	if e != nil {
		return res, Upstream("Cloudflare 地址无效")
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Content-Type", "application/json")
	resp, e := c.http.Do(req)
	if e != nil {
		return res, Upstream("Cloudflare 请求失败或超时")
	}
	defer func() { _ = resp.Body.Close() }()
	b, e := io.ReadAll(io.LimitReader(resp.Body, 16<<20+1))
	if e != nil || len(b) > 16<<20 {
		return res, Upstream("读取 Cloudflare 响应失败")
	}
	_, parse := Decode(b)
	if parse == nil {
		parse = json.Unmarshal(b, &res)
	}
	if resp.StatusCode >= 200 && resp.StatusCode < 300 && parse == nil && res.Success && len(res.Result) > 0 {
		return res, nil
	}
	code, status, msg := "UPSTREAM_ERROR", 502, "Cloudflare 请求失败"
	if resp.StatusCode == 403 || resp.StatusCode == 401 {
		code, status, msg = "UPSTREAM_PERMISSION_DENIED", 403, "Cloudflare 拒绝访问"
	}
	details := M{"upstream_status": resp.StatusCode}
	if len(res.Errors) > 0 {
		details["upstream_code"] = res.Errors[0].Code
		if method == "GET" {
			details["upstream_message"] = c.Red.Clean(res.Errors[0].Message)
		}
	}
	return res, &Error{status, code, msg, details}
}

func (c *Client) Do(ctx context.Context, method, path string, body, out any) error {
	res, e := c.request(ctx, method, path, body)
	if e != nil {
		return e
	}
	if out == nil {
		return nil
	}
	dec := json.NewDecoder(bytes.NewReader(res.Result))
	dec.UseNumber()
	if dec.Decode(out) != nil {
		return Upstream("Cloudflare 数据格式错误")
	}
	return nil
}

func (c *Client) Get(ctx context.Context, path string) (M, error) {
	var m M
	e := c.Do(ctx, "GET", path, nil, &m)
	if e == nil && m == nil {
		e = Upstream("Cloudflare 返回空对象")
	}
	return m, e
}

func (c *Client) List(ctx context.Context, path string, q url.Values) ([]M, error) {
	all := []M{}
	for page := 1; page <= 10000; page++ {
		q.Set("page", fmt.Sprint(page))
		q.Set("per_page", "50")
		r, e := c.request(ctx, "GET", path+"?"+q.Encode(), nil)
		if e != nil {
			return nil, e
		}
		var chunk []M
		d := json.NewDecoder(bytes.NewReader(r.Result))
		d.UseNumber()
		if d.Decode(&chunk) != nil || chunk == nil || r.Info.Page > 0 && r.Info.Page != page {
			return nil, Upstream("分页响应无效")
		}
		all = append(all, chunk...)
		if r.Info.Pages <= page && r.Info.Total <= len(all) {
			return all, nil
		}
		if len(chunk) == 0 {
			break
		}
	}
	return nil, Upstream("分页响应不完整")
}

func (c *Client) Remote(ctx context.Context, k Key) error {
	m, e := c.Get(ctx, k.Path())
	if e != nil {
		return e
	}
	if m["config_src"] != "cloudflare" {
		return Readonly()
	}
	return nil
}

func (c *Client) Connections(ctx context.Context, k Key) ([]M, error) {
	rows, e := c.List(ctx, k.Path()+"/connections", url.Values{})
	if e != nil {
		return nil, e
	}
	out := []M{}
	for _, r := range rows {
		conns, ok := r["conns"].([]any)
		if !ok {
			return nil, Upstream("连接器状态未知")
		}
		for _, item := range conns {
			v := Obj(item)
			if v == nil {
				return nil, Upstream("连接器信息无效")
			}
			out = append(
				out,
				M{
					"id":                   Str(v, "id"),
					"client_id":            Str(r, "id"),
					"client_version":       Str(r, "version"),
					"origin_ip":            Str(v, "origin_ip"),
					"colo_name":            Str(v, "colo_name"),
					"opened_at":            Str(v, "opened_at"),
					"is_pending_reconnect": v["is_pending_reconnect"] == true,
				},
			)
		}
	}
	return out, nil
}
