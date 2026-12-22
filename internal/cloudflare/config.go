package cloudflare

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"regexp"
	"sort"
	"strings"

	"cf-tunnel-panel/internal/crypto"
)

func Decode(b []byte) (any, error) {
	d := json.NewDecoder(bytes.NewReader(b))
	d.UseNumber()
	v, e := value(d, 0)
	if e != nil {
		return nil, e
	}
	if _, e = d.Token(); e != io.EOF {
		return nil, Invalid("JSON 尾部无效")
	}
	return v, nil
}

func value(d *json.Decoder, depth int) (any, error) {
	if depth > 128 {
		return nil, Invalid("JSON 层级过深")
	}
	t, e := d.Token()
	if e != nil {
		return nil, e
	}
	switch t {
	case json.Delim('{'):
		m := M{}
		for d.More() {
			k, e := d.Token()
			if e != nil {
				return nil, e
			}
			s, ok := k.(string)
			if _, dup := m[s]; dup || !ok {
				return nil, Invalid("JSON 字段重复")
			}
			m[s], e = value(d, depth+1)
			if e != nil {
				return nil, e
			}
		}
		_, e = d.Token()
		return m, e
	case json.Delim('['):
		a := []any{}
		for d.More() {
			v, e := value(d, depth+1)
			if e != nil {
				return nil, e
			}
			a = append(a, v)
		}
		_, e = d.Token()
		return a, e
	}
	return t, nil
}

var (
	sensitive = regexp.MustCompile(`(?i)password|secret|token|authorization|credential|private.?key|api.?key|cookie`)
	userinfo  = regexp.MustCompile(`(://)[^/@\s]+@`)
)

func Safe(r *crypto.Redactor, v any) any {
	switch x := v.(type) {
	case M:
		out := M{}
		for k, a := range x {
			key := r.Clean(k)
			if sensitive.MatchString(k) {
				out[key] = "[REDACTED]"
				continue
			}
			out[key] = Safe(r, a)
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, a := range x {
			out[i] = Safe(r, a)
		}
		return out
	case string:
		return userinfo.ReplaceAllString(r.Clean(x), "$1[REDACTED]@")
	}
	return v
}

type Config struct {
	move            *[2]int
	editBase        string
	editKind        string
	editIndex       int
	Data            M
	Version         *int
	Source, Created string
}

func (c Config) Hash() string { return crypto.Hash(JSON(c.Data)) }
func (c Config) Rules() []any { return Array(c.Data["ingress"]) }
func (c Config) Empty() bool  { return len(c.Rules()) == 0 }
func catch(m M) bool {
	return (Str(m, "hostname") == "" || m["hostname"] == "*") && Str(m, "path") == ""
}

func (c Config) Writable() bool {
	if c.Source != "cloudflare" || c.Version == nil || *c.Version < 0 {
		return false
	}
	if v := c.Data["ingress"]; v != nil && Array(v) == nil {
		return false
	}
	for i, v := range c.Rules() {
		m := Obj(v)
		if Str(m, "service") == "" || catch(m) != (i == len(c.Rules())-1) {
			return false
		}
		for _, k := range []string{"hostname", "path"} {
			if _, ok := m[k].(string); !ok && m[k] != nil {
				return false
			}
		}
		if v := m["originRequest"]; v != nil && Obj(v) == nil {
			return false
		}
	}
	return true
}

func (c *Client) Config(ctx context.Context, k Key) (Config, error) {
	var out Config
	t, e := c.Get(ctx, k.Path())
	if e != nil {
		return out, e
	}
	if t["config_src"] != "cloudflare" {
		out.Source = "unknown"
		if t["config_src"] == "local" {
			out.Source = "local"
		}
		return out, nil
	}
	var wire struct {
		Source  string
		Version *int
		Created string          `json:"created_at"`
		Data    json.RawMessage `json:"config"`
	}
	if e = c.Do(ctx, "GET", k.Path()+"/configurations", nil, &wire); e != nil {
		return out, e
	}
	out.Source, out.Version, out.Created = wire.Source, wire.Version, wire.Created
	if out.Source != "local" && out.Source != "cloudflare" {
		out.Source = "unknown"
	}
	if len(wire.Data) == 0 {
		return out, nil
	}
	x, e := Decode(wire.Data)
	if e != nil || x != nil && Obj(x) == nil {
		return out, Upstream("远端配置无效")
	}
	out.Data = Obj(x)
	return out, nil
}

var fields = map[string]string{
	"no_tls_verify":            "noTLSVerify",
	"http_host_header":         "httpHostHeader",
	"origin_server_name":       "originServerName",
	"connect_timeout":          "connectTimeout",
	"tls_timeout":              "tlsTimeout",
	"keep_alive_timeout":       "keepAliveTimeout",
	"tcp_keep_alive":           "tcpKeepAlive",
	"keep_alive_connections":   "keepAliveConnections",
	"disable_chunked_encoding": "disableChunkedEncoding",
	"http2_origin":             "http2Origin",
	"ca_pool":                  "caPool",
	"no_happy_eyeballs":        "noHappyEyeballs",
	"proxy_type":               "proxyType",
}

func Origin(m M) M {
	out, u := M{}, M{}
	warnings := []string{}
	for k, v := range m {
		u[k] = v
	}
	for k, key := range fields {
		v, ok := m[key]
		if !ok {
			continue
		}
		delete(u, key)
		if _, str := v.(string); str && (strings.HasSuffix(k, "_timeout") || k == "tcp_keep_alive") {
			warnings = append(warnings, key+" 为字符串，未编辑时保留原值")
			continue
		}
		out[k] = v
	}
	sort.Strings(warnings)
	out["unknown_fields"] = u
	out["raw_duration_warnings"] = warnings
	return out
}

func (c Config) View(k Key, id string, r *crypto.Redactor) M {
	data := Obj(Safe(r, c.Data))
	rules := []M{}
	var last M
	extra := []string{}
	for key := range data {
		if key != "ingress" {
			extra = append(extra, key)
		}
	}
	sort.Strings(extra)
	for i, v := range Array(data["ingress"]) {
		m, u := Obj(v), M{}
		for key, a := range m {
			switch key {
			case "service", "hostname", "path", "originRequest":
				continue
			}
			u[key] = a
		}
		row := M{
			"hostname":       Str(m, "hostname"),
			"service":        Str(m, "service"),
			"origin_request": Origin(Obj(m["originRequest"])),
			"unknown_fields": u,
		}
		if catch(m) && i == len(c.Rules())-1 {
			last = row
			continue
		}
		row["index"] = i
		row["path"] = Str(m, "path")
		rules = append(rules, row)
	}
	reason := ""
	if !c.Writable() {
		reason = "隧道为本地托管，或远端配置来源、版本、规则无效"
	}
	return M{
		"account_id":               k.Account,
		"tunnel_id":                k.Tunnel,
		"source":                   c.Source,
		"readonly":                 !c.Writable(),
		"readonly_reason":          reason,
		"version":                  c.Version,
		"created_at":               c.Created,
		"config_hash":              c.Hash(),
		"base_snapshot_id":         id,
		"is_empty_config":          c.Empty(),
		"rules":                    rules,
		"catch_all":                last,
		"top_level_unknown_fields": extra,
		"raw_config_redacted":      data,
	}
}
