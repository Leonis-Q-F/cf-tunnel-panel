package api_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	cf "cf-tunnel-panel/internal/cloudflare"
)

func (p *panel) rotate(key string) M {
	p.t.Helper()
	return cf.Obj(p.call("PUT", profiles+"/"+p.id, M{"api_token": key}, 200)["profile"])
}

func TestListDiagnostics(t *testing.T) {
	p := newPanel(t, true)
	for _, test := range []struct {
		key      string
		n        int
		complete bool
	}{
		{"no-dns", 3, true},
		{"no-pages", 3, true},
		{"no-totals", 3, true},
		{"inflated", 3, false},
		{"early-end", 3, false},
		{"null-list", 0, false},
		{"repeated", 1, false},
		{"malformed", 2, false},
		{"warp", 0, true},
	} {
		p.rotate(test.key)
		r := p.call("GET", tunnels, nil, 200)
		equal(t, r["profile_id"], p.id)
		equal(t, r["profile_name"], "main")
		equal(t, r["account_id"], account)
		equal(t, r["list_complete"], test.complete)
		rows := cf.Array(r["items"])
		equal(t, len(rows), test.n)
		if !test.complete || test.key == "warp" {
			equal(t, len(cf.Array(r["warnings"])) > 0, true)
		}
		if test.key == "malformed" {
			equal(t, cf.Obj(rows[0])["remote_config"], true)
		}
		if test.key == "warp" {
			equal(t, r["other_tunnel_types_count"], 1)
		}
	}
	p.rotate("wrong-page")
	equal(t, code(p.call("GET", tunnels, nil, 502)), "UPSTREAM_ERROR")
	calls, _ := p.service.Requests()
	general := 0
	for _, r := range calls {
		if strings.HasPrefix(r.Path, "/zones") || strings.Contains(r.Path, "invalid") {
			t.Fatal(r)
		}
		if strings.HasSuffix(r.Path, "/tunnels") {
			general++
			equal(t, r.Size, "20")
			equal(t, r.Deleted, "false")
		}
	}
	equal(t, general, 1)
}

func TestStrictGuards(t *testing.T) {
	p := newPanel(t, true)
	marker := filepath.Join(p.c.DataDir, "started")
	check(t, os.WriteFile(p.c.CloudflaredBinary, []byte("#!/bin/sh\ntouch "+marker+"\n"), 0o700))
	p.call("PUT", tunnel+"/runner", M{"mode": "manage_and_run", "fetch_token_from_cf": true}, 200)
	for _, key := range []string{"no-connections", "failed-connections", "null-connections", "null-conns", "missing-conns", "inflated"} {
		p.rotate(key)
		summary := cf.Obj(cf.Array(p.call("GET", tunnels, nil, 200)["items"])[0])
		equal(t, summary["connections_unknown"], true)
		equal(t, cf.Str(summary, "connections_warning") != "", true)
		equal(t, cf.Obj(p.call("GET", tunnel, nil, 200)["tunnel"])["connections_unknown"], true)
		status := 502
		if key == "no-connections" {
			status = 403
		}
		p.call("POST", tunnel+"/runner/start", M{"force_duplicate": true}, status)
		p.call("DELETE", tunnel, nil, status)
		p.call("DELETE", tunnel+"?cleanup_connections=true", nil, status)
	}
	for _, key := range []string{"null-dns", "inflated", "wrong-page", "repeated"} {
		p.rotate(key)
		equal(
			t,
			code(p.call("POST", tunnel+"/dns/cname", M{"hostname": "new.example.com", "zone_id": "z1"}, 502)),
			"UPSTREAM_ERROR",
		)
	}
	if _, e := os.Stat(marker); !os.IsNotExist(e) {
		t.Fatal("状态未知时启动了连接器")
	}
	calls, _ := p.service.Requests()
	for _, r := range calls {
		equal(t, r.Method, "GET")
	}
}

func TestConnectionBudget(t *testing.T) {
	t.Parallel()
	p := newPanel(t, true)
	p.rotate("timeout-connections")
	p.client.Timeout = 12 * time.Second
	start := time.Now()
	rows := cf.Array(p.call("GET", tunnels, nil, 200)["items"])
	equal(t, len(rows), 15)
	for _, row := range rows {
		equal(t, cf.Obj(row)["connections_unknown"], true)
	}
	calls, peak := p.service.Requests()
	equal(t, peak, 6)
	equal(t, len(calls), 21)
	if time.Since(start) > 10*time.Second {
		t.Fatal("连接检查超出总时限")
	}
}

func TestPermissions(t *testing.T) {
	p := newPanel(t, true)
	const pending = "read_write_unconfirmed"
	for _, test := range []struct{ key, accounts, zones, tunnel, dns string }{
		{"no-dns", "readable", "readable", pending, "denied"},
		{"no-tunnels", "readable", "readable", "denied", pending},
		{"no-accounts", "denied", "readable", pending, pending},
		{"fail-accounts", "error", "readable", pending, pending},
		{"empty-accounts", "readable", "readable", pending, pending},
		{"no-zones", "readable", "denied", pending, "untested"},
		{"account-token", "readable", "readable", "read_write", "read_write"},
		{"allow", "readable", "readable", "read_write", "read_write"},
		{"readonly", "readable", "readable", "read_only", "read_only"},
		{"deny", "readable", "readable", "read_only", pending},
		{"cross", "readable", "readable", "partial", "read_write"},
		{"zone-specific", "readable", "readable", "read_write", "partial"},
		{"account-only", "readable", "readable", "read_write", "read_only"},
		{"partial", "readable", "readable", "partial", "partial"},
		{"many", "readable", "readable", "partial", "partial"},
	} {
		t.Run(test.key, func(t *testing.T) {
			local := *p
			local.t = t
			local.rotate(test.key)
			v := local.call("POST", profiles+"/"+p.id+"/verify", nil, 200)
			equal(t, v["is_active"], true)
			equal(t, v["profile_id"], p.id)
			if test.key == "account-token" {
				equal(t, v["token_type"], "account")
			}
			permissions := cf.Array(v["permissions"])
			equal(t, len(permissions), 4)
			for i, status := range []string{test.accounts, test.zones, test.tunnel, test.dns} {
				m := cf.Obj(permissions[i])
				feature := []string{"accounts", "zones", "tunnels", "dns"}[i]
				equal(t, m["feature"], feature)
				equal(t, m["status"], status)
				equal(
					t,
					cf.Obj(v["capabilities"])[feature+"_readable"],
					m["read"] == "allowed" || m["read"] == "partial",
				)
			}
			tunnels, dns := cf.Obj(permissions[2]), cf.Obj(permissions[3])
			if test.key == "partial" {
				equal(t, tunnels["scope"], "1/2 个账号可读")
				equal(t, tunnels["write"], "unconfirmed")
				equal(t, dns["denied"], 1)
				equal(t, dns["errors"], 1)
			}
			if test.key == "many" {
				equal(t, tunnels["tested"], 5)
				equal(t, tunnels["total_candidates"], 8)
				equal(t, dns["tested"], 10)
				equal(t, dns["total_candidates"], 13)
			}
		})
	}
	for _, key := range []string{"forbidden-detail", "no-groups", "wrong-name", "bad-effect", "condition", "conditional", "nested", "mismatch", "unknown-group", "inactive", "disabled", "bad-id"} {
		p.rotate(key)
		v := p.call("POST", profiles+"/"+p.id+"/verify", nil, 200)
		equal(t, v["warnings"], []string{})
		for _, m := range cf.Array(v["permissions"])[2:] {
			equal(t, cf.Obj(m)["status"], pending)
		}
		if key == "forbidden-detail" {
			equal(t, v["policy_inspected"], false)
		}
	}
	p.call("GET", "/audit?limit=100", nil, 200)
	calls, _ := p.service.Requests()
	for _, r := range calls {
		equal(t, r.Method, "GET")
		if strings.HasSuffix(r.Path, "/token") || strings.Contains(r.Path, "policy-secret") {
			t.Fatal(r)
		}
		if strings.HasSuffix(r.Path, "/cfd_tunnel") || strings.HasSuffix(r.Path, "/dns_records") {
			equal(t, r.Page, "1")
			equal(t, r.Size, "1")
		}
	}
}

func TestPinnedProfile(t *testing.T) {
	p := newPanel(t, true)
	first := p.rotate("no-connections")
	second := p.rotate("no-config")
	if first["updated_at"] == second["updated_at"] {
		t.Fatal("轮换后时间戳未更新")
	}
	other := cf.Obj(
		p.call("POST", profiles, M{"name": "second", "api_token": "no-tunnels", "set_active": true}, 201)["profile"],
	)
	p.call("GET", tunnels, nil, 403)
	equal(t, p.call("GET", tunnels+"?profile_id="+p.id, nil, 200)["profile_id"], p.id)
	p.expected = p.id
	equal(t, p.call("GET", tunnels+"?profile_id="+cf.Str(other, "id"), nil, 200)["profile_id"], p.id)
	p.call("GET", tunnel+"/config", nil, 403)
	equal(t, cf.Obj(p.call("GET", tunnel, nil, 200)["config_state"])["source"], "unknown")
	before, _ := p.service.Requests()
	for _, r := range [][2]string{
		{"POST", tunnels},
		{"DELETE", tunnel},
		{"PUT", tunnel + "/config"},
		{"POST", tunnel + "/backups/1/rollback"},
		{"POST", tunnel + "/dns/cname"},
		{"PUT", tunnel + "/runner"},
		{"POST", tunnel + "/runner/start"},
		{"POST", tunnel + "/runner/restart"},
	} {
		equal(t, code(p.call(r[0], r[1], M{"fetch_token_from_cf": true}, 409)), "PROFILE_MISMATCH")
	}
	after, _ := p.service.Requests()
	equal(t, len(after), len(before))
	p.expected = "../bad"
	p.call("GET", tunnels, nil, 400)
	p.call("GET", tunnel+"/runner/logs", nil, 200)
	p.call("GET", tunnel+"/backups", nil, 200)
	p.call("POST", tunnel+"/runner/stop", nil, 200)
}

func TestStrictTimeout(t *testing.T) {
	for _, op := range []struct {
		method, path string
		body         M
	}{
		{"POST", tunnel + "/runner/start", M{"force_duplicate": true}},
		{"DELETE", tunnel + "?cleanup_connections=true", M{}},
		{"POST", tunnel + "/dns/cname", M{"hostname": "new.example.com", "zone_id": "z1"}},
	} {
		t.Run(op.path, func(t *testing.T) {
			t.Parallel()
			p := newPanel(t, true)
			p.client.Timeout = 22 * time.Second
			p.call("PUT", tunnel+"/runner", M{"mode": "manage_and_run", "fetch_token_from_cf": true}, 200)
			p.rotate("timeout-connections")
			equal(t, code(p.call(op.method, op.path, op.body, 502)), "UPSTREAM_ERROR")
			equal(t, p.call("GET", "/system/info", nil, 200)["active_local_runners"], 0)
			calls, _ := p.service.Requests()
			for _, r := range calls {
				equal(t, r.Method, "GET")
			}
		})
	}
}
