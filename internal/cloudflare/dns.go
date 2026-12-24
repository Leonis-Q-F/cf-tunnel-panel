package cloudflare

import (
	"context"
	"errors"
	"net/url"
	"strings"
	"sync"

	"golang.org/x/net/idna"
)

func Denied(e error) bool { var p *Error; return errors.As(e, &p) && p.Status == 403 }

func (c *Client) accountRows(ctx context.Context) ([]M, error) {
	rows, err := c.List(ctx, "/accounts", nil)
	if err != nil {
		return []M{}, err
	}
	for i, row := range rows {
		id := Str(row, "id")
		if !c.ValidID(id) {
			return []M{}, Upstream("账号标识无效")
		}
		rows[i] = M{"id": id, "name": c.Clean(Str(row, "name"))}
	}
	return rows, nil
}

func (c *Client) Accounts(ctx context.Context, fallback string) ([]M, string, error) {
	a, e := c.accountRows(ctx)
	if e != nil && !Denied(e) {
		return nil, "", e
	}
	if len(a) > 0 {
		return a, "", nil
	}
	warning := "无可读账号，请设置默认账号 ID"
	if fallback != "" {
		return []M{{"id": fallback, "name": fallback}}, "使用手动指定的账号 ID", nil
	}
	return []M{}, warning, nil
}

func (c *Client) Zones(ctx context.Context, account string) ([]M, error) {
	rows, err := c.zoneRows(ctx, account)
	for _, row := range rows {
		row["name"] = c.Clean(Str(row, "name"))
	}
	return rows, err
}

func (c *Client) zoneRows(ctx context.Context, account string) ([]M, error) {
	q := url.Values{}
	if account != "" && !c.ValidID(account) {
		return nil, Invalid("账号标识无效")
	}
	if account != "" {
		q.Set("account.id", account)
	}
	items, e := c.List(ctx, "/zones", q)
	if e != nil {
		return nil, e
	}
	out := []M{}
	for _, z := range items {
		id := Str(Obj(z["account"]), "id")
		if id == "" {
			id = Str(z, "account_id")
		}
		if account != "" && id != account {
			continue
		}
		zone := Str(z, "id")
		if !c.ValidID(zone) || id != "" && !c.ValidID(id) {
			return nil, Upstream("区域标识无效")
		}
		status := c.Enum(
			Str(z, "status"),
			"initializing",
			"pending",
			"active",
			"moved",
			"deleted",
			"deactivated",
			"read only",
		)
		out = append(out, M{"id": zone, "name": Str(z, "name"), "status": status, "account_id": id})
	}
	return out, nil
}

func normalize(s string) string {
	s = strings.TrimSuffix(strings.TrimSpace(s), ".")
	ascii, e := idna.Lookup.ToASCII(s)
	if e != nil || len(ascii) > 253 {
		return ""
	}
	for _, l := range strings.Split(ascii, ".") {
		if len(l) == 0 || len(l) > 63 {
			return ""
		}
	}
	return strings.ToLower(ascii)
}
func target(k Key) string { return strings.ToLower(k.Tunnel) + ".cfargotunnel.com" }
func zoneFor(name string, zones []M) (string, string) {
	var id, best string
	for _, z := range zones {
		suffix := normalize(Str(z, "name"))
		if z["status"] == "active" && len(suffix) > len(best) &&
			(name == suffix || strings.HasSuffix(name, "."+suffix)) {
			id, best = Str(z, "id"), suffix
		}
	}
	return id, best
}

func (c *Client) record(v M) M {
	ttl, _ := Integer(v["ttl"])
	return M{
		"id":      c.displayID(Str(v, "id")),
		"type":    c.Clean(Str(v, "type")),
		"name":    c.Clean(Str(v, "name")),
		"content": c.Clean(Str(v, "content")),
		"proxied": v["proxied"] == true,
		"ttl":     ttl,
	}
}

func (c *Client) lookup(ctx context.Context, k Key, id, name string) (string, []M, error) {
	records, e := c.List(ctx, "/zones/"+id+"/dns_records", url.Values{"name": {name}})
	if Denied(e) {
		return "permission_denied", []M{}, nil
	}
	if e != nil {
		return "", nil, e
	}
	exact := []M{}
	status := "missing"
	for _, rec := range records {
		recordName := normalize(Str(rec, "name"))
		if recordName == "" {
			return "", nil, Upstream("DNS 记录格式无效")
		}
		if recordName != name {
			continue
		}
		exact = append(exact, c.record(rec))
		content := normalize(Str(rec, "content"))
		if rec["type"] != "CNAME" || content != target(k) {
			status = "conflict_existing_record"
			if rec["type"] == "CNAME" && strings.HasSuffix(content, ".cfargotunnel.com") {
				status = "conflict_other_tunnel"
			}
			continue
		}
		if status != "missing" {
			continue
		}
		status = "unproxied_match"
		if rec["proxied"] == true {
			status = "matched"
		}
	}
	return status, exact, nil
}

var dnsMessages = map[string]string{
	"invalid_hostname":         "域名无效",
	"zone_not_found":           "未找到可用区域",
	"permission_denied":        "无权读取 DNS",
	"matched":                  "已指向当前隧道",
	"missing":                  "可创建 CNAME",
	"unproxied_match":          "已存在未代理的 CNAME",
	"conflict_existing_record": "已有冲突记录",
	"conflict_other_tunnel":    "已指向其他隧道",
}

func (c *Client) dnsHostname(raw string) (display, normalized string) {
	name := normalize(raw)
	if c.IsSecret(raw) || c.IsSecret(name) || c.Clean(raw) != raw || c.Clean(name) != name {
		return "[REDACTED]", ""
	}
	return raw, name
}

func (c *Client) Check(ctx context.Context, k Key, names []string) ([]M, error) {
	type item struct {
		display, name string
		zoneID, zone  string
		status        string
		records       []M
	}
	entries := make([]item, 0, len(names))
	seen := map[string]bool{}
	needZones := false
	for _, raw := range names {
		display, name := c.dnsHostname(raw)
		key := name
		if key == "" {
			key = raw
		}
		if seen[key] {
			continue
		}
		seen[key] = true
		if name != "" {
			needZones = true
		}
		entries = append(entries, item{display: display, name: name, records: []M{}})
	}
	var zones []M
	var zoneErr error
	if needZones {
		zones, zoneErr = c.zoneRows(ctx, k.Account)
		if zoneErr != nil && !Denied(zoneErr) {
			return nil, zoneErr
		}
	}
	lookupIdx := []int{}
	for i := range entries {
		e := &entries[i]
		if e.name == "" {
			e.status = "invalid_hostname"
			continue
		}
		if Denied(zoneErr) {
			e.status = "permission_denied"
			continue
		}
		e.zoneID, e.zone = zoneFor(e.name, zones)
		if !c.ValidID(e.zoneID) {
			e.status = "zone_not_found"
			continue
		}
		lookupIdx = append(lookupIdx, i)
	}
	if len(lookupIdx) > 0 {
		lctx, cancel := context.WithCancel(ctx)
		defer cancel()
		jobs := make(chan int)
		var firstErr error
		var errMu sync.Mutex
		var wg sync.WaitGroup
		for range min(len(lookupIdx), 6) {
			wg.Go(func() {
				for idx := range jobs {
					if lctx.Err() != nil {
						return
					}
					status, records, err := c.lookup(lctx, k, entries[idx].zoneID, entries[idx].name)
					if err != nil {
						errMu.Lock()
						if firstErr == nil {
							firstErr = err
							cancel()
						}
						errMu.Unlock()
						return
					}
					entries[idx].status = status
					entries[idx].records = records
				}
			})
		}
	dispatch:
		for _, idx := range lookupIdx {
			select {
			case <-lctx.Done():
				break dispatch
			case jobs <- idx:
			}
		}
		close(jobs)
		wg.Wait()
		if firstErr != nil {
			return nil, firstErr
		}
	}
	out := make([]M, 0, len(entries))
	for _, e := range entries {
		out = append(
			out,
			M{
				"hostname":            e.display,
				"normalized_hostname": e.name,
				"zone_id":             e.zoneID,
				"zone_name":           c.Clean(e.zone),
				"records":             e.records,
				"can_create_cname":    e.status == "missing",
				"status":              e.status,
				"message":             dnsMessages[e.status],
			},
		)
	}
	return out, nil
}

func (c *Client) CreateDNS(ctx context.Context, k Key, name, zone string) (M, error) {
	_, normalized := c.dnsHostname(name)
	if normalized == "" {
		return nil, Invalid("域名无效")
	}
	if e := c.Remote(ctx, k); e != nil {
		return nil, e
	}
	results, e := c.Check(ctx, k, []string{name})
	if e != nil {
		return nil, e
	}
	v := results[0]
	if zone != "" && v["zone_id"] != zone {
		return nil, Invalid("区域与域名不匹配")
	}
	switch v["status"] {
	case "unproxied_match":
		return nil, &Error{409, "DNS_CONFLICT", "已存在未代理的同目标 CNAME，请手动核对", v}
	case "matched":
		return M{"created": false, "already_matched": true, "record": v["records"].([]M)[0]}, nil
	case "missing":
		var rec M
		e = c.Do(
			ctx,
			"POST",
			"/zones/"+Str(v, "zone_id")+"/dns_records",
			M{"type": "CNAME", "name": normalized, "content": target(k), "proxied": true, "ttl": 1},
			&rec,
		)
		if e != nil {
			fresh, err := c.Check(ctx, k, []string{name})
			if err != nil {
				return nil, e
			}
			if fresh[0]["status"] == "matched" {
				return M{"created": false, "already_matched": true, "record": fresh[0]["records"].([]M)[0]}, nil
			}
			if !strings.HasPrefix(Str(fresh[0], "status"), "conflict") && fresh[0]["status"] != "unproxied_match" {
				return nil, e
			}
			v = fresh[0]
		} else {
			return M{"created": true, "already_matched": false, "record": c.record(rec)}, nil
		}
	case "invalid_hostname", "zone_not_found":
		return nil, Invalid(Str(v, "message"))
	case "permission_denied":
		return nil, &Error{403, "UPSTREAM_PERMISSION_DENIED", Str(v, "message"), v}
	}
	return nil, &Error{409, "DNS_CONFLICT", "域名存在冲突记录", v}
}
