package cloudflare

import (
	"encoding/json"
	"fmt"
	"maps"
	"net"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"cf-tunnel-panel/internal/crypto"

	"github.com/pmezard/go-difflib/difflib"
)

func Integer(v any) (int, bool) {
	n, ok := v.(json.Number)
	i, e := n.Int64()
	return int(i), ok && e == nil && i >= 0 && i <= 2147483647
}

type RulePatch struct {
	Hostname *string
	Path     *string
	Service  *string
}

func ValidHTTPService(s string) bool {
	lower := strings.ToLower(s)
	if !strings.HasPrefix(lower, "http:") && !strings.HasPrefix(lower, "https:") {
		return true
	}
	u, e := url.Parse(s)
	if e != nil || u.Hostname() == "" || strings.HasSuffix(u.Host, ":") {
		return false
	}
	host := u.Hostname()
	if net.ParseIP(host) == nil &&
		(normalize(host) == "" || strings.HasPrefix(u.Host, "[") || strings.Count(u.Host, ":") > 1) {
		return false
	}
	if net.ParseIP(host) != nil && strings.Contains(host, ":") && !strings.HasPrefix(u.Host, "[") {
		return false
	}
	if u.Port() == "" {
		return true
	}
	n, e := strconv.ParseUint(u.Port(), 10, 16)
	return e == nil && n > 0
}

func masked(v string) bool {
	return strings.Contains(v, "[REDACTED]") || strings.Contains(v, "[超长行已丢弃]")
}

func (p RulePatch) apply(m M, last bool) error {
	for k, v := range map[string]*string{"hostname": p.Hostname, "path": p.Path, "service": p.Service} {
		if v == nil {
			continue
		}
		if masked(*v) || last && k != "service" {
			return Invalid("规则字段无效或包含脱敏标记")
		}
		if k == "path" && *v == "" {
			delete(m, k)
			continue
		}
		if k == "service" && !ValidHTTPService(*v) {
			return Invalid("HTTP 源站主机或端口无效")
		}
		m[k] = *v
	}
	return nil
}

func (c Config) RetainsTopLevel(saved Config) bool {
	for k, v := range c.Data {
		if k == "ingress" {
			continue
		}
		x, exists := saved.Data[k]
		if !exists || string(JSON(x)) != string(JSON(v)) {
			return false
		}
	}
	return true
}

func (c Config) SameRules(other Config) bool {
	if len(c.Rules()) != len(other.Rules()) {
		return false
	}
	normalizeRule := func(v any) M {
		rule := maps.Clone(Obj(v))
		for _, k := range []string{"path", "hostname"} {
			if rule[k] == "" {
				delete(rule, k)
			}
		}
		if o, ok := rule["originRequest"].(M); ok && len(o) == 0 {
			delete(rule, "originRequest")
		}
		return rule
	}
	for i, v := range c.Rules() {
		if string(JSON(normalizeRule(v))) != string(JSON(normalizeRule(other.Rules()[i]))) {
			return false
		}
	}
	return true
}

func patch(m, p M, last bool) error {
	if p == nil {
		return Invalid("缺少规则")
	}
	for k := range p {
		switch k {
		case "hostname", "path", "service", "origin_request_patch", "clear_origin_request_fields":
		default:
			return Invalid("规则字段未知")
		}
	}
	var changes RulePatch
	if json.Unmarshal(JSON(p), &changes) != nil {
		return Invalid("规则字段无效")
	}
	if e := changes.apply(m, last); e != nil {
		return e
	}
	if strings.TrimSpace(Str(m, "service")) == "" || last != catch(m) {
		return Invalid("服务或兜底规则无效")
	}
	o := Obj(m["originRequest"])
	if p["clear_origin_request_fields"] != nil && Array(p["clear_origin_request_fields"]) == nil {
		return Invalid("清除字段列表无效")
	}
	for _, v := range Array(p["clear_origin_request_fields"]) {
		s, _ := v.(string)
		key, ok := fields[s]
		if !ok {
			return Invalid("未知源站字段")
		}
		delete(o, key)
	}
	if p["origin_request_patch"] != nil && Obj(p["origin_request_patch"]) == nil {
		return Invalid("源站配置无效")
	}
	for s, v := range Obj(p["origin_request_patch"]) {
		key, ok := fields[s]
		if !ok {
			return Invalid("未知源站字段")
		}
		switch s {
		case "connect_timeout", "tls_timeout", "keep_alive_timeout", "tcp_keep_alive", "keep_alive_connections":
			_, ok = Integer(v)
		case "no_tls_verify", "disable_chunked_encoding", "http2_origin", "no_happy_eyeballs":
			_, ok = v.(bool)
		default:
			_, ok = v.(string)
		}
		if text, isString := v.(string); isString && masked(text) {
			return Invalid("请勿提交脱敏值")
		}
		if !ok {
			return Invalid("源站字段类型无效，超时应为整数秒")
		}
		if o == nil {
			o = M{}
			m["originRequest"] = o
		}
		o[key] = v
	}
	if len(o) == 0 && len(Array(p["clear_origin_request_fields"])) > 0 {
		delete(m, "originRequest")
	}
	return nil
}

func (c Config) Edit(op M) (Config, error) {
	if !c.Writable() {
		return c, Readonly()
	}
	c.editBase = c.Hash()
	copyData, e := Decode(JSON(c.Data))
	if e != nil {
		return c, e
	}
	c.Data = Obj(copyData)
	if c.Data == nil {
		c.Data = M{}
	}
	rules := c.Rules()
	n := len(rules) - 1
	kind := Str(op, "kind")
	if (kind == "initialize_empty") != (n < 0) {
		return c, Invalid("初始化仅适用于空配置")
	}
	idx, ok := Integer(op["index"])
	c.editKind, c.editIndex = kind, idx
	switch kind {
	case "initialize_empty":
		last := M{"service": "http_status:404"}
		if op["catch_all"] != nil {
			e = patch(last, Obj(op["catch_all"]), true)
		}
		rules = []any{last}
	case "update_catch_all":
		e = patch(Obj(rules[n]), Obj(op["catch_all"]), true)
	case "update_rule", "delete_rule":
		if !ok || idx >= n {
			return c, Invalid("规则索引无效")
		}
		if kind == "delete_rule" {
			rules = append(rules[:idx], rules[idx+1:]...)
			break
		}
		if e = patch(Obj(rules[idx]), Obj(op["rule"]), false); e != nil {
			return c, e
		}
		if op["insert_at"] == nil {
			break
		}
		at, valid := Integer(op["insert_at"])
		if !valid || at >= n {
			return c, Invalid("规则位置无效")
		}
		if at == idx {
			break
		}
		c.move = &[2]int{idx, at}
		item := rules[idx]
		rules = slices.Delete(rules, idx, idx+1)
		rules = slices.Insert(rules, at, item)
	case "add_rule":
		at := n
		if val, present := op["insert_at"]; present {
			at, ok = Integer(val)
			if !ok || at > n {
				return c, Invalid("插入位置无效")
			}
		}
		c.editIndex = at
		m := M{}
		e = patch(m, Obj(op["rule"]), false)
		rules = slices.Insert(rules, at, any(m))
	case "reorder_rules":
		order := Array(op["order"])
		if len(order) != n {
			return c, Invalid("排序长度无效")
		}
		orig := append([]any{}, rules...)
		seen := map[int]bool{}
		for i, x := range order {
			j, ok := Integer(x)
			if !ok || j >= n || seen[j] {
				return c, Invalid("排序索引无效")
			}
			seen[j] = true
			rules[i] = orig[j]
		}
	default:
		return c, Invalid("操作类型无效")
	}
	c.Data["ingress"] = rules
	return c, e
}

func pretty(v any) []string {
	b, _ := json.MarshalIndent(v, "", "  ")
	return difflib.SplitLines(string(b) + "\n")
}

func top(m M) M {
	out := M{}
	for k, v := range m {
		if k != "ingress" {
			out[k] = v
		}
	}
	return out
}

func Diff(a, b Config, r *crypto.Redactor) M {
	before, after := Safe(r, a.Data), Safe(r, b.Data)
	diff, _ := difflib.GetUnifiedDiffString(
		difflib.UnifiedDiff{A: pretty(before), B: pretty(after), FromFile: "before", ToFile: "after", Context: 3},
	)
	changes := []M{}
	add := func(kind string, i int, x, y M) {
		m := y
		if m == nil {
			m = x
		}
		changes = append(
			changes,
			M{
				"kind":        kind,
				"index":       i,
				"hostname":    r.Clean(Str(m, "hostname")),
				"path":        r.Clean(Str(m, "path")),
				"before":      Safe(r, x),
				"after":       Safe(r, y),
				"description": map[string]string{"added": "新增规则", "removed": "删除规则", "modified": "修改规则", "catch_all_modified": "修改兜底规则", "top_level_modified": "修改顶层配置", "reordered": "调整顺序"}[kind],
			},
		)
	}
	if string(JSON(top(a.Data))) != string(JSON(top(b.Data))) {
		add("top_level_modified", -1, top(a.Data), top(b.Data))
	}
	left, right := a.Rules(), b.Rules()
	if a.Hash() == b.editBase {
		i := b.editIndex
		switch b.editKind {
		case "add_rule":
			add("added", i, nil, Obj(right[i]))
			left, right = nil, nil
		case "delete_rule":
			add("removed", i, Obj(left[i]), nil)
			left, right = nil, nil
		}
	}
	if b.move != nil && a.Hash() == b.editBase {
		from, to := b.move[0], b.move[1]
		add("reordered", to, Obj(left[from]), Obj(right[to]))
		changes[len(changes)-1]["description"] = fmt.Sprintf("将第 %d 条规则移至第 %d 位", from+1, to+1)
		left = nil
		right = nil
	}
	for i := 0; i < max(len(left), len(right)); i++ {
		var x, y M
		if i < len(left) {
			x = Obj(left[i])
		}
		if i < len(right) {
			y = Obj(right[i])
		}
		if string(JSON(x)) == string(JSON(y)) {
			continue
		}
		kind := "modified"
		switch {
		case x == nil:
			kind = "added"
		case y == nil:
			kind = "removed"
		case catch(x) && catch(y):
			kind = "catch_all_modified"
		case b.editKind == "reorder_rules":
			kind = "reordered"
		}
		add(kind, i, x, y)
	}
	return M{
		"has_changes":       a.Hash() != b.Hash(),
		"summary":           fmt.Sprintf("共 %d 处变更", len(changes)),
		"rule_changes":      changes,
		"unified_json_diff": diff,
	}
}
