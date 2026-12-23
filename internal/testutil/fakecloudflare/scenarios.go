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
		case "null-list":
			ok(w, nil)
		case "warp":
			ok(w, []M{})
		case "no-tunnels":
			reject(w, 403)
		default:
			return false
		}
	case strings.HasSuffix(path, "/connections"):
		switch token {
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
	if strings.HasSuffix(path, "/permission_groups") {
		page(w, r, []M{
			{"id": "tw", "name": "Cloudflare One Connector: cloudflared Write"},
			{"id": "dw", "name": "DNS Write"},
			{"id": "tr", "name": "Cloudflare Tunnel Read"},
			{"id": "dr", "name": "DNS Read"},
			{"id": "unknown", "name": "Other DNS Write"},
		})
		return
	}
	const account = "com.cloudflare.api.account."
	tunnel := M{"effect": "allow", "resources": M{account + "*": "*"}, "permission_groups": []M{{"id": "tw"}}}
	dns := M{"effect": "allow", "resources": M{account + "zone.*": "*"}, "permission_groups": []M{{"id": "dw"}}}
	rules := []M{tunnel, dns}
	detail := M{"id": "fake-token-id", "status": "active", "secret": "policy-secret"}
	switch token {
	case "account-token", "allow", "many", "no-groups":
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
