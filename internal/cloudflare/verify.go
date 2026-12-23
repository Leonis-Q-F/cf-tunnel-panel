package cloudflare

import (
	"context"
	"fmt"
	"net/url"
	"sync"
	"time"
)

type permission struct {
	Feature  string `json:"feature"`
	Label    string `json:"label"`
	Required string `json:"required_access"`
	Status   string `json:"status"`
	Read     string `json:"read"`
	Write    string `json:"write"`
	Scope    string `json:"scope"`
	Detail   string `json:"detail"`
	Tested   int    `json:"tested"`
	Total    int    `json:"total_candidates"`
	Readable int    `json:"readable"`
	Denied   int    `json:"denied"`
	Errors   int    `json:"errors"`
}

func discovery(feature, label string, n int, e error) permission {
	p := permission{
		Feature:  feature,
		Label:    label,
		Required: "read",
		Write:    "not_required",
		Total:    1,
		Tested:   1,
		Scope:    "当前凭据",
	}
	switch {
	case Denied(e):
		p.Status, p.Read, p.Detail, p.Denied = "denied", "denied", "无权读取列表。", 1
	case e != nil:
		p.Status, p.Read, p.Detail, p.Errors = "error", "error", "列表请求失败，请稍后重试。", 1
	default:
		p.Status, p.Read, p.Detail, p.Readable = "readable", "allowed", fmt.Sprintf("列表读取成功，共 %d 项。", n), 1
	}
	return p
}

type probes struct {
	permission
	readable []resource
}

func (c *Client) probe(ctx context.Context, feature, label, unit string, targets []resource, limit int) probes {
	p := probes{
		permission: permission{
			Feature:  feature,
			Label:    label,
			Required: "read_write",
			Total:    len(targets),
			Write:    "untested",
		},
	}
	for _, t := range targets[:min(len(targets), limit)] {
		if ctx.Err() != nil {
			break
		}
		path := "/zones/" + t.id + "/dns_records"
		var query url.Values
		if feature == "tunnels" {
			path = "/accounts/" + t.id + "/cfd_tunnel"
			query = url.Values{"is_deleted": {"false"}}
		}
		step, cancel := context.WithTimeout(ctx, time.Second)
		_, e := c.ListPage(step, path, query, 1)
		cancel()
		p.Tested++
		switch {
		case Denied(e):
			p.Denied++
		case e != nil:
			p.Errors++
		default:
			p.Readable++
			p.readable = append(p.readable, t)
		}
	}
	p.Scope = fmt.Sprintf("%d/%d 个%s可读", p.Readable, p.Tested, unit)
	if p.Tested < p.Total {
		p.Scope += fmt.Sprintf("，已测 %d/%d 个%s，%d 个未测", p.Tested, p.Total, unit, p.Total-p.Tested)
	}
	switch {
	case p.Total == 0:
		p.Status, p.Read, p.Scope = "untested", "untested", "无可测"+unit
		p.Detail = "请设置默认账号 ID 或检查账号读取权限。"
		if feature == "dns" {
			p.Detail = "未读取到区域，无法检测 DNS。"
		}
	case p.Readable == 0 && (p.Errors > 0 || p.Tested < p.Total):
		p.Status, p.Read, p.Detail = "error", "error", "读取检查失败，请稍后重试。"
	case p.Readable == 0:
		p.Status, p.Read, p.Detail = "denied", "denied", "无权读取所测范围。"
	case p.Readable < p.Total:
		p.Status, p.Read, p.Detail = "partial", "partial", "仅部分范围已确认可读。"
	default:
		p.Read = "allowed"
	}
	return p
}

func (p probes) combined(policies *policySet) permission {
	if len(p.readable) == 0 {
		return p.permission
	}
	counts := map[string]int{}
	for _, t := range p.readable {
		counts[policies.access(t, p.Feature)]++
	}
	switch {
	case p.Read == "partial":
		p.Write = "unconfirmed"
		if counts["allowed"] > 0 {
			p.Write = "partial"
		}
		p.Detail = fmt.Sprintf("读取被拒 %d 项，失败 %d 项，已确认可写 %d 项。", p.Denied, p.Errors, counts["allowed"])
	case counts["allowed"] == p.Total:
		p.Status, p.Write, p.Detail = "read_write", "allowed", "策略允许写入全部已测范围。"
	case counts["denied"] == p.Total:
		p.Status, p.Write, p.Detail = "read_only", "denied", "策略未授权写入。"
	case counts["allowed"] > 0:
		p.Status, p.Write, p.Detail = "partial", "partial", fmt.Sprintf("已确认 %d/%d 项可写。", counts["allowed"], p.Total)
	default:
		p.Status, p.Write, p.Detail = "read_write_unconfirmed", "unconfirmed", "已确认可读，写入权限待确认。"
	}
	return p.permission
}

func (c *Client) discover(ctx context.Context, zones bool) ([]M, error) {
	step, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	path := "/accounts"
	if zones {
		path = "/zones"
	}
	rows, e := c.List(step, path, nil)
	if e != nil {
		return []M{}, e
	}
	for i, row := range rows {
		id := Str(row, "id")
		if !Valid(id) || c.Red.Clean(id) != id {
			return []M{}, Upstream("资源标识无效")
		}
		m := M{"id": id, "name": c.Red.Clean(Str(row, "name"))}
		if zones {
			account := Str(Obj(row["account"]), "id")
			if account == "" {
				account = Str(row, "account_id")
			}
			if account != "" && (!Valid(account) || c.Red.Clean(account) != account) {
				return []M{}, Upstream("区域账号无效")
			}
			m["account_id"], m["status"] = account, c.Red.Clean(Str(row, "status"))
		}
		rows[i] = m
	}
	return rows, nil
}

func candidates(items []M, first string) []resource {
	out := []resource{}
	if ValidAccount(first) {
		out = append(out, resource{id: first})
	}
	for _, m := range items {
		if id := Str(m, "id"); id != first {
			out = append(out, resource{id: id, account: Str(m, "account_id")})
		}
	}
	return out
}

func (c *Client) Verify(parent context.Context, account string) (M, error) {
	ctx, cancel := context.WithTimeout(parent, 15*time.Second)
	defer cancel()
	step, stop := context.WithTimeout(ctx, 3*time.Second)
	base, kind := "/user/tokens/", "user"
	v, e := c.Get(step, base+"verify")
	if Denied(e) && ValidAccount(account) {
		base, kind = "/accounts/"+account+"/tokens/", "account"
		v, e = c.Get(step, base+"verify")
	}
	stop()
	if e != nil {
		return nil, e
	}
	id, status := Str(v, "id"), Str(v, "status")
	if !Valid(id) || c.Red.Clean(id) != id {
		id = ""
	}
	switch status {
	case "active", "disabled", "expired", "inactive", "revoked":
	default:
		status = "unknown"
	}
	var accounts, zones []M
	var a, z permission
	var tunnels, dns probes
	sample, end := context.WithTimeout(ctx, 8*time.Second)
	var wg sync.WaitGroup
	wg.Go(func() {
		rows, err := c.discover(sample, false)
		accounts = rows
		a = discovery("accounts", "账号", len(rows), err)
		tunnels = c.probe(sample, "tunnels", "隧道", "账号", candidates(rows, account), 5)
	})
	wg.Go(func() {
		rows, err := c.discover(sample, true)
		zones = rows
		z = discovery("zones", "区域 / 域名", len(rows), err)
		dns = c.probe(sample, "dns", "DNS", "区域", candidates(rows, ""), 10)
	})
	wg.Wait()
	end()
	var policies *policySet
	if status == "active" && id != "" && (tunnels.Readable > 0 || dns.Readable > 0) {
		policies = c.inspect(ctx, base, id)
	}
	permissions := []permission{a, z, tunnels.combined(policies), dns.combined(policies)}
	warnings := []string{}
	caps := M{}
	for _, p := range permissions {
		caps[p.Feature+"_readable"] = p.Readable > 0
		if p.Read == "denied" || p.Read == "error" {
			warnings = append(warnings, p.Label+" · "+p.Detail)
		}
	}
	return M{
		"token_status": status, "token_id": id, "token_type": kind, "accounts": accounts, "zones": zones,
		"capabilities": caps, "warnings": warnings, "policy_inspected": policies != nil, "permissions": permissions,
	}, nil
}
