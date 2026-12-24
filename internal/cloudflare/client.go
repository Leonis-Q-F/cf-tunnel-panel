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
	"slices"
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
	red         *crypto.Redactor
}

func New(base, token string, r *crypto.Redactor) *Client {
	return NewWithTransport(base, token, r, nil)
}

func NewWithTransport(base, token string, r *crypto.Redactor, transport http.RoundTripper) *Client {
	return &Client{
		base: strings.TrimRight(base, "/"), token: token,
		http: &http.Client{
			Timeout:       15 * time.Second,
			Transport:     transport,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
		red: r,
	}
}

func (c *Client) Clean(s string) string { return c.red.CleanWith(s, c.token) }

func (c *Client) IsSecret(s string) bool {
	return s != "" && (s == c.token || c.red.IsSecret(s))
}

func (c *Client) ValidID(id string) bool { return Valid(id) && !c.IsSecret(id) }

func (c *Client) displayID(id string) string {
	if !c.ValidID(id) {
		return ""
	}
	return id
}

func (c *Client) Enum(value string, allowed ...string) string {
	if slices.Contains(allowed, value) && !c.IsSecret(value) {
		return value
	}
	return "unknown"
}

type envelope struct {
	Success bool
	Result  json.RawMessage
	Errors  []struct {
		Code int
	}
	Info struct {
		Page    int
		Count   *int
		PerPage int `json:"per_page"`
		Pages   int `json:"total_pages"`
		Total   int `json:"total_count"`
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

type ListResult struct {
	Items    []M
	Complete bool
	Warning  string
}

func (c *Client) listPage(
	ctx context.Context,
	path string,
	query url.Values,
	page, perPage int,
) ([]M, envelope, error) {
	q := make(url.Values, len(query)+2)
	for k, v := range query {
		q[k] = v
	}
	q.Set("page", fmt.Sprint(page))
	q.Set("per_page", fmt.Sprint(perPage))
	r, e := c.request(ctx, "GET", path+"?"+q.Encode(), nil)
	if e != nil {
		return nil, r, e
	}
	var chunk []M
	d := json.NewDecoder(bytes.NewReader(r.Result))
	d.UseNumber()
	i := r.Info
	if d.Decode(&chunk) != nil || i.Page != 0 && i.Page != page || i.Pages < 0 || i.Total < 0 || i.PerPage < 0 {
		return nil, r, Upstream("分页响应无效")
	}
	return chunk, r, nil
}

func (c *Client) ListPage(ctx context.Context, path string, q url.Values, perPage int) ([]M, error) {
	rows, r, e := c.listPage(ctx, path, q, 1, perPage)
	if e != nil {
		return nil, e
	}
	if rows == nil {
		rows = []M{}
	}
	if len(rows) == 0 && (r.Info.Total > 0 || r.Info.Pages > 1) ||
		r.Info.Count != nil && *r.Info.Count != len(rows) {
		return nil, Upstream("分页响应无效")
	}
	return rows, nil
}

func (c *Client) List(ctx context.Context, path string, q url.Values) ([]M, error) {
	result, e := c.list(ctx, path, q, strictPages)
	if e != nil {
		return nil, e
	}
	if !result.Complete {
		return nil, Upstream("分页响应不完整")
	}
	return result.Items, nil
}

func (c *Client) ListTolerant(ctx context.Context, path string, q url.Values) (ListResult, error) {
	return c.list(ctx, path, q, displayPages)
}

type paginationMode uint8

const (
	strictPages paginationMode = iota
	displayPages
)

func (c *Client) list(ctx context.Context, path string, q url.Values, mode paginationMode) (ListResult, error) {
	const perPage = 50
	result := ListResult{Items: []M{}, Warning: "隧道列表响应不完整，请稍后刷新。"}
	seen := map[string]bool{}
	total, pages := 0, 0
	duplicate := false
	for page := 1; page <= 10000; page++ {
		chunk, r, e := c.listPage(ctx, path, q, page, perPage)
		if e != nil {
			return ListResult{}, e
		}
		i := r.Info
		total, pages = max(total, i.Total), max(pages, i.Pages)
		if chunk == nil {
			return result, nil
		}
		before := len(result.Items)
		for _, row := range chunk {
			key := Str(row, "id")
			if key == "" {
				key = string(JSON(row))
			}
			if seen[key] {
				duplicate = true
				continue
			}
			seen[key] = true
			result.Items = append(result.Items, row)
		}
		if i.Count != nil && *i.Count != len(chunk) {
			return result, nil
		}
		if duplicate && mode == strictPages || len(chunk) > 0 && len(result.Items) == before {
			return result, nil
		}
		effectivePerPage := perPage
		if i.PerPage > 0 {
			effectivePerPage = i.PerPage
		}
		more := page < i.Pages ||
			i.Pages == 0 && (len(result.Items) < i.Total || i.Total == 0 && len(chunk) >= effectivePerPage)
		if len(chunk) > 0 && more {
			continue
		}
		if duplicate || page < pages || len(result.Items) < total || len(chunk) == 0 && page > 1 && page == pages {
			return result, nil
		}
		result.Complete = true
		result.Warning = ""
		return result, nil
	}
	return result, nil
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
					"id":                   c.displayID(Str(v, "id")),
					"client_id":            c.displayID(Str(r, "id")),
					"client_version":       c.Clean(Str(r, "version")),
					"origin_ip":            c.Clean(Str(v, "origin_ip")),
					"colo_name":            c.Clean(Str(v, "colo_name")),
					"opened_at":            c.Clean(Str(v, "opened_at")),
					"is_pending_reconnect": v["is_pending_reconnect"] == true,
				},
			)
		}
	}
	return out, nil
}
