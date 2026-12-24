package fakecloudflare

import (
	"fmt"
	"net/http"
	"strings"
)

const (
	mainID   = "11111111111111111111111111111111"
	secondID = "22222222222222222222222222222222"
)

func scenario(w http.ResponseWriter, r *http.Request, path, token string) bool {
	switch {
	case path == "/user/tokens/verify":
		switch token {
		case "account-token":
			reject(w, 401)
		case "bad-id":
			ok(w, M{"id": "../policy-secret", "status": "active"})
		case "disabled":
			ok(w, M{"id": "fake-token-id", "status": "disabled"})
		default:
			return false
		}
	case token == "account-token" && path == "/accounts/"+mainID+"/tokens/verify":
		ok(w, M{"id": "fake-token-id", "status": "active"})
	case strings.HasPrefix(path, "/user/tokens/") || strings.HasPrefix(path, "/accounts/"+mainID+"/tokens/"):
		policy(w, r, path, token)
	case token == "echo-account" && path == "/accounts":
		ok(w, []M{{"id": token}})
	case token == "echo-text" && path == "/zones":
		ok(w, []M{{"id": "z1", "name": "Bearer secret-leak", "status": "Bearer secret-leak", "account_id": mainID}})
	case token == "fail-accounts" && path == "/accounts":
		reject(w, 502)
	case token == "many" && (path == "/accounts" || path == "/zones"):
		n := 8
		if path == "/zones" {
			n = 13
		}
		items := []M{{"id": mainID, "account_id": mainID}}
		for i := 1; i < n; i++ {
			items = append(items, M{"id": fmt.Sprintf("%032d", i), "account_id": mainID})
		}
		page(w, r, items)
	case token == "partial" && (path == "/accounts/"+secondID+"/cfd_tunnel" || path == "/zones/z2/dns_records"):
		reject(w, 403)
	case token == "partial" && path == "/zones/z3/dns_records":
		reject(w, 502)
	case token == "warp" && strings.HasSuffix(path, "/tunnels"):
		ok(w, []M{{"tun_type": "warp_connector", "name": "policy-secret"}, {"tun_type": "cfd_tunnel"}})
	case strings.HasSuffix(path, "/cfd_tunnel"):
		switch token {
		case "echo-text":
			ok(w, []M{{
				"id": "tun1", "status": "Bearer secret-leak", "config_src": "Bearer secret-leak",
				"name": "Bearer secret-leak", "created_at": "Bearer secret-leak",
			}})
		case "mixed-page":
			invalid := M{"id": "../bad", "name": "policy-secret"}
			rows := []M{invalid, invalid, {"id": "tun1"}}
			pageNo := 1
			if r.URL.Query().Get("page") == "2" {
				pageNo = 2
				rows = []M{{"id": "tun2"}}
			}
			send(
				w,
				200,
				M{
					"success": true,
					"result":  rows,
					"result_info": M{
						"page":        pageNo,
						"per_page":    3,
						"count":       len(rows),
						"total_pages": 2,
						"total_count": 4,
					},
				},
			)
		case "null-list", "null-inconsistent":
			total := 0
			if token == "null-inconsistent" {
				total = 1
			}
			send(w, 200, M{"success": true, "result": nil, "result_info": M{"count": total, "total_count": total}})
		case "warp":
			ok(w, []M{})
		case "no-tunnels":
			reject(w, 403)
		default:
			return false
		}
	case strings.HasSuffix(path, "/connections"):
		switch token {
		case "echo-text":
			ok(w, []M{{"id": token, "version": "Bearer secret-leak", "conns": []M{{"id": "Bearer secret-leak"}}}})
		case "failed-connections":
			reject(w, 502)
		case "null-connections":
			ok(w, nil)
		case "null-conns":
			ok(w, []M{{"conns": nil}})
		case "missing-conns":
			ok(w, []M{{}})
		default:
			return false
		}
	case token == "null-dns" && strings.HasSuffix(path, "/dns_records"):
		ok(w, nil)
	default:
		return false
	}
	return true
}

func policy(w http.ResponseWriter, r *http.Request, path, token string) {
	if !strings.HasSuffix(path, "/fake-token-id") && !strings.HasSuffix(path, "/permission_groups") {
		reject(w, 404)
		return
	}
	if strings.HasSuffix(path, "/permission_groups") && token == "no-groups" {
		reject(w, 403)
		return
	}
	restriction := M{"key": "scope", "value": "restricted"}
	if strings.HasSuffix(path, "/permission_groups") {
		accountScope := []string{"com.cloudflare.api.account"}
		zoneScope := []string{"com.cloudflare.api.account.zone"}
		groups := []M{
			{
				"id": "tw", "name": "Cloudflare One Connector: cloudflared Write",
				"category": "cloudflare_one_and_zero_trust", "is_selectable": true, "scopes": accountScope,
			},
			{
				"id": "dw", "name": "DNS Write",
				"category": "zone_settings", "is_selectable": true, "scopes": zoneScope,
			},
			{
				"id": "tr", "name": "Cloudflare Tunnel Read",
				"category": "cloudflare_one_and_zero_trust", "is_selectable": true, "scopes": accountScope,
			},
			{
				"id": "dr", "name": "DNS Read",
				"category": "zone_settings", "is_selectable": true, "scopes": zoneScope,
			},
			{"id": "user", "name": "API Tokens Read", "scopes": []string{"com.cloudflare.api.user"}},
			{"id": "settings", "name": "Account Settings Read", "scopes": accountScope},
			{"id": "account-token", "name": "Account API Tokens Read", "scopes": accountScope},
			{"id": "zone", "name": "Zone Read", "scopes": zoneScope},
			{"id": "unrelated", "name": "Other DNS Write", "scopes": zoneScope},
		}
		for i, feature := range []string{"tunnel", "dns"} {
			switch token {
			case feature + "-missing-scope":
				delete(groups[i], "scopes")
			case feature + "-user-scope":
				groups[i]["scopes"] = []string{"com.cloudflare.api.user"}
			case feature + "-empty-scope":
				groups[i]["scopes"] = []string{}
			case feature + "-unknown-scope":
				groups[i]["scopes"] = []string{"com.cloudflare.api.unknown"}
			}
		}
		switch token {
		case "catalog-tunnel-meta":
			groups[0]["meta"] = restriction
		case "catalog-dns-meta":
			groups[1]["meta"] = restriction
		case "catalog-extra":
			groups[1]["constraints"] = restriction
		}
		page(w, r, groups)
		return
	}
	const account = "com.cloudflare.api.account."
	tunnel := M{"effect": "allow", "resources": M{account + "*": "*"}, "permission_groups": []M{{"id": "tw"}}}
	dns := M{"effect": "allow", "resources": M{account + "zone.*": "*"}, "permission_groups": []M{{"id": "dw"}}}
	rules := []M{tunnel, dns}
	detail := M{"id": "fake-token-id", "status": "active", "secret": "policy-secret"}
	switch token {
	case "account-token", "allow", "many", "no-groups", "catalog-tunnel-meta", "catalog-dns-meta", "catalog-extra":
	case "tunnel-user-scope", "tunnel-empty-scope", "tunnel-unknown-scope",
		"dns-user-scope", "dns-empty-scope", "dns-unknown-scope", "tunnel-missing-scope", "dns-missing-scope":
	case "tunnel-meta":
		tunnel["permission_groups"] = []M{{"id": "tw", "meta": restriction}}
	case "dns-meta":
		dns["permission_groups"] = []M{{"id": "dw", "meta": restriction}}
	case "extra-constraint":
		tunnel["permission_groups"] = []M{{"id": "tw", "restriction": restriction}}
	case "empty-groups":
		dns["permission_groups"] = []M{}
	case "malformed-groups":
		dns["permission_groups"] = []any{true}
	case "unknown-resource":
		dns["resources"] = M{"com.cloudflare.api.custom.*": "*"}
	case "malformed-condition":
		detail["condition"] = false
	case "real-write", "real-read":
		detail["condition"] = M{"request_ip": M{"in": []any{}, "not_in": []any{}}}
		tunnel["condition"] = nil
		dns["condition"] = M{}
		tunnel["permission_groups"] = []M{{
			"id": "tw", "category": "cloudflare_one_and_zero_trust",
			"meta": M{"label": "cloudflare_tunnel_write", "scopes": "com.cloudflare.api.account", "editable": "true"},
		}}
		dns["permission_groups"] = []M{{
			"id": "dw", "meta": M{"label": "dns_write", "scopes": "com.cloudflare.api.account.zone", "editable": true},
		}}
		if token == "real-read" {
			tunnel["permission_groups"] = []M{{"id": "tr"}}
			dns["permission_groups"] = []M{{"id": "dr"}}
		}
		rules = append(
			rules,
			M{
				"effect":            "allow",
				"resources":         M{"com.cloudflare.api.user.user_id": "*", "com.cloudflare.api.user.*": "*"},
				"permission_groups": []M{{"id": "user", "name": "API Tokens Read", "meta": nil}},
			},
			M{
				"effect":            "allow",
				"resources":         M{account + "*": "*"},
				"permission_groups": []M{{"id": "settings", "meta": M{}}, {"id": "account-token"}},
			},
			M{
				"effect":            "allow",
				"resources":         M{account + "zone.*": "*"},
				"permission_groups": []M{{"id": "zone"}, {"id": "unrelated"}},
			},
		)
	case "user-only":
		tunnel["resources"] = M{"com.cloudflare.api.user.*": "*"}
		dns["resources"] = M{"com.cloudflare.api.user.user_id": "*"}
	case "readonly":
		tunnel["permission_groups"] = []M{{"id": "tr"}}
		dns["permission_groups"] = []M{{"id": "dr"}}
	case "partial", "cross":
		tunnel["resources"] = M{account + secondID: "*"}
	case "account-only":
		dns["resources"] = M{account + "*": "*"}
	case "deny":
		rules = append(
			rules,
			M{"effect": "deny", "resources": M{account + "*": "*"}, "permission_groups": []M{{"id": "tw"}}},
		)
	case "condition":
		detail["condition"] = M{"ip": "policy-secret"}
	case "conditional":
		tunnel["condition"] = M{"ip": "policy-secret"}
	case "wrong-name":
		dns["permission_groups"] = []M{{"id": "dr", "name": "DNS Write"}}
	case "bad-effect":
		dns["effect"] = "custom"
	case "zone-specific":
		dns["resources"] = M{account + "zone.z1": "*"}
	case "nested":
		dns["resources"] = M{account + "*": M{account + "zone.*": "*"}}
	case "nested-account":
		dns["resources"] = M{account + mainID: M{account + "zone.*": "*"}}
	case "nested-other-account":
		dns["resources"] = M{account + secondID: M{account + "zone.*": "*"}}
	case "nested-unrelated-account":
		dns["resources"] = M{account + strings.Repeat("3", 32): M{account + "zone.*": "*"}}
	case "nested-invalid":
		dns["resources"] = M{account + "*": M{account + "zone.*": M{"deep": "*"}}}
	case "unknown-group":
		dns["permission_groups"] = []M{{"id": "unknown", "name": "DNS Write"}}
	case "mismatch":
		detail["id"] = "other"
	case "inactive":
		detail["status"] = "disabled"
	default:
		reject(w, 403)
		return
	}
	detail["policies"] = rules
	ok(w, detail)
}
