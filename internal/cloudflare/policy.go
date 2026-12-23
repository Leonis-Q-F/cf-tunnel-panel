package cloudflare

import (
	"context"
	"strings"
	"time"
)

type permissionGroup struct {
	feature string
	write   bool
}

var knownGroups = map[string]permissionGroup{
	"Cloudflare Tunnel Write":                     {"tunnels", true},
	"Cloudflare One Connector: cloudflared Write": {"tunnels", true},
	"Cloudflare One Connectors Write":             {"tunnels", true},
	"Cloudflare Tunnel Read":                      {"tunnels", false},
	"Cloudflare One Connector: cloudflared Read":  {"tunnels", false},
	"Cloudflare One Connectors Read":              {"tunnels", false},
	"DNS Write":                                   {"dns", true},
	"DNS Read":                                    {"dns", false},
}

type policySet struct {
	rules  []M
	groups map[string]M
}

func unrestricted(v any) bool {
	return v == nil || Obj(v) != nil && len(Obj(v)) == 0
}

func validScopes(group permissionGroup, scopes []any) bool {
	if scopes == nil || group.feature != "" && len(scopes) == 0 {
		return false
	}
	for _, item := range scopes {
		scope, ok := item.(string)
		if !ok || group.feature == "tunnels" && scope != "com.cloudflare.api.account" ||
			group.feature == "dns" && scope != "com.cloudflare.api.account.zone" {
			return false
		}
	}
	return true
}

func plainGroup(m M, catalog bool) bool {
	for k, v := range m {
		switch k {
		case "id", "name", "description":
			if _, ok := v.(string); !ok {
				return false
			}
		case "scopes":
			if !catalog {
				return false
			}
		case "meta", "condition":
			if !unrestricted(v) {
				return false
			}
		default:
			return false
		}
	}
	return true
}

func (s *policySet) group(ref M) (permissionGroup, bool) {
	entry, ok := s.groups[Str(ref, "id")]
	name := Str(entry, "name")
	if !ok || strings.TrimSpace(name) == "" || !plainGroup(entry, true) || !plainGroup(ref, false) {
		return permissionGroup{}, false
	}
	if provided, exists := ref["name"]; exists && provided != name {
		return permissionGroup{}, false
	}
	group := knownGroups[name]
	scopes, present := entry["scopes"]
	if (group.feature != "" || present) && !validScopes(group, Array(scopes)) {
		return permissionGroup{}, false
	}
	return group, true
}

func (c *Client) inspect(ctx context.Context, base, id string) *policySet {
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	detail, e := c.Get(ctx, base+id)
	if e != nil || detail["status"] != "active" || detail["id"] != id || !unrestricted(detail["condition"]) ||
		len(Array(detail["policies"])) == 0 {
		return nil
	}
	catalog, e := c.List(ctx, base+"permission_groups", nil)
	if e != nil || len(catalog) == 0 {
		return nil
	}
	set := &policySet{groups: map[string]M{}}
	for _, entry := range catalog {
		key := Str(entry, "id")
		if !Valid(key) {
			return nil
		}
		set.groups[key] = entry
	}
	for _, v := range Array(detail["policies"]) {
		set.rules = append(set.rules, Obj(v))
	}
	return set
}

type resource struct {
	id      string
	account string
}

func matches(key string, target resource, feature string) (bool, bool) {
	if user, ok := strings.CutPrefix(key, "com.cloudflare.api.user."); ok {
		return false, user == "*" || Valid(user)
	}
	const prefix = "com.cloudflare.api.account."
	suffix, ok := strings.CutPrefix(key, prefix)
	if !ok {
		return false, false
	}
	zoneID, zone := strings.CutPrefix(suffix, "zone.")
	if zone {
		return feature == "dns" && (zoneID == "*" || zoneID == target.id), zoneID == "*" || Valid(zoneID)
	}
	return feature == "tunnels" && (suffix == "*" || suffix == target.id), suffix == "*" || Valid(suffix)
}

func (s *policySet) access(target resource, feature string) string {
	if s == nil || feature == "dns" && !Valid(target.account) {
		return "unconfirmed"
	}
	allowed, unknown := false, false
	for _, rule := range s.rules {
		groups, resources := Array(rule["permission_groups"]), Obj(rule["resources"])
		if !unrestricted(rule["condition"]) || len(groups) == 0 || len(resources) == 0 {
			unknown = true
			continue
		}
		match, write, ambiguous := false, false, false
		for key, value := range resources {
			applies, valid := matches(key, target, feature)
			if !valid || value != "*" {
				ambiguous = true
				continue
			}
			match = match || applies
		}
		for _, raw := range groups {
			group, ok := s.group(Obj(raw))
			if !ok {
				ambiguous = true
				continue
			}
			write = write || group.feature == feature && group.write
		}
		if ambiguous {
			unknown = true
			continue
		}
		if rule["effect"] != "allow" {
			if rule["effect"] == "deny" && match && write {
				return "denied"
			}
			unknown = true
			continue
		}
		allowed = allowed || match && write
	}
	switch {
	case unknown:
		return "unconfirmed"
	case allowed:
		return "allowed"
	default:
		return "denied"
	}
}
