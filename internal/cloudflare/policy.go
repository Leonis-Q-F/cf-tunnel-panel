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
	groups map[string]permissionGroup
}

func unconditional(m M) bool {
	v, exists := m["condition"]
	return !exists || Obj(v) != nil && len(Obj(v)) == 0
}

func (c *Client) inspect(ctx context.Context, base, id string) *policySet {
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	detail, e := c.Get(ctx, base+id)
	if e != nil || detail["status"] != "active" || detail["id"] != id || !unconditional(detail) ||
		len(Array(detail["policies"])) == 0 {
		return nil
	}
	catalog, e := c.List(ctx, base+"permission_groups", nil)
	if e != nil || len(catalog) == 0 {
		return nil
	}
	set := &policySet{groups: map[string]permissionGroup{}}
	for _, entry := range catalog {
		key := Str(entry, "id")
		if !Valid(key) {
			return nil
		}
		if g, ok := knownGroups[Str(entry, "name")]; ok {
			set.groups[key] = g
		}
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
		if !unconditional(rule) || len(groups) == 0 || len(resources) == 0 {
			unknown = true
			continue
		}
		match, write := false, false
		for key, value := range resources {
			applies, valid := matches(key, target, feature)
			if !valid || value != "*" {
				unknown = true
				continue
			}
			match = match || applies
		}
		for _, raw := range groups {
			reference := Obj(raw)
			group, ok := s.groups[Str(reference, "id")]
			name, named := reference["name"]
			if !ok || !unconditional(reference) ||
				named && (name == nil || knownGroups[Str(reference, "name")] != group) {
				unknown = true
				continue
			}
			write = write || group.feature == feature && group.write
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
