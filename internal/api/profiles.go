package api

import (
	"crypto/rand"
	"database/sql"
	"errors"
	"net/url"
	"strings"

	"cf-tunnel-panel/internal/runner"
	"cf-tunnel-panel/internal/store"

	cf "cf-tunnel-panel/internal/cloudflare"
)

func view(p store.Profile) M {
	return M{
		"id":                 p.ID,
		"name":               p.Name,
		"token_mask":         "********",
		"default_account_id": p.Account,
		"is_active":          p.Active,
		"created_at":         p.Created,
		"updated_at":         p.Updated,
	}
}

func (s *Server) profiles(q *request) (any, error) {
	s.profilesMu.Lock()
	defer s.profilesMu.Unlock()
	all, e := s.db.Profiles()
	if e != nil {
		return nil, e
	}
	var p store.Profile
	switch q.Method {
	case "GET", "HEAD":
		items := []M{}
		for _, v := range all {
			items = append(items, view(v))
		}
		return M{"items": items}, nil
	case "POST":
		p = store.Profile{ID: rand.Text(), Created: store.Now(), Active: len(all) == 0}
		q.status = 201
	default:
		p, e = s.db.Profile(q.PathValue("id"))
		if e != nil {
			return nil, e
		}
		if q.Method == "DELETE" {
			_, e = s.db.Exec("DELETE FROM cf_credentials WHERE id=?", p.ID)
			return M{"ok": true}, e
		}
	}
	if v, ok := q.body["name"].(string); ok {
		p.Name = strings.TrimSpace(v)
	}
	if v, ok := q.body["api_token"].(string); ok && v != "" {
		p.Token = strings.TrimSpace(v)
	}
	if v, present := q.body["default_account_id"]; present {
		account, ok := v.(string)
		if !ok {
			return nil, cf.Invalid("账号 ID 必须是字符串")
		}
		p.Account = account
	}
	if v, ok := q.body["set_active"].(bool); ok {
		p.Active = v
	}
	if p.Name == "" || p.Token == "" || strings.ContainsAny(p.Token, " \r\n\t") ||
		p.Account != "" && (!cf.ValidAccount(p.Account) || p.Account == p.Token || s.red.Known(p.Account)) {
		return nil, cf.Invalid("凭据或账号无效")
	}
	if _, ok := runner.TokenIdentity(p.Token); ok {
		return nil, cf.Invalid("请使用 Cloudflare API 令牌")
	}
	p.Updated = store.Now()
	s.red.Add(p.Token)
	p.Name = s.red.Clean(p.Name)
	return M{"profile": view(p)}, s.db.Save(p)
}

func (s *Server) client(id string) (*cf.Client, string, error) {
	p, e := s.db.Profile(id)
	if errors.Is(e, sql.ErrNoRows) && id == "" {
		return nil, "", cf.Invalid("请先启用 API 凭据")
	}
	if e != nil {
		return nil, "", e
	}
	client := cf.New(s.cfg.CloudflareAPIBaseURL, p.Token, s.red)
	client.ProfileID = p.ID
	return client, p.Account, nil
}

func (s *Server) accounts(q *request) (any, error) {
	c, id, e := s.client(q.URL.Query().Get("profile_id"))
	if e != nil {
		return nil, e
	}
	a, w, e := c.Accounts(q.Context(), id)
	return M{"items": a, "fallback_account_id": id, "warning": w}, e
}

func (s *Server) zones(q *request) (any, error) {
	c, _, e := s.client(q.URL.Query().Get("profile_id"))
	if e != nil {
		return nil, e
	}
	z, e := c.Zones(q.Context(), q.URL.Query().Get("account_id"))
	if cf.Denied(e) {
		return M{"items": []M{}, "complete": false, "warning": "无区域读取权限"}, nil
	}
	return M{"items": z, "complete": e == nil, "warning": ""}, e
}

func (s *Server) verify(q *request) (any, error) {
	c, id, e := s.client(q.PathValue("id"))
	if e != nil {
		return nil, e
	}
	ctx := q.Context()
	v, e := c.Get(ctx, "/user/tokens/verify")
	if e != nil {
		return nil, e
	}
	accounts, w, e := c.Accounts(ctx, id)
	if e != nil {
		return nil, e
	}
	warnings := []string{}
	if w != "" {
		warnings = append(warnings, w)
	}
	zones, e := c.Zones(ctx, "")
	zonesOK := e == nil
	if !zonesOK {
		warnings = append(warnings, "无法读取区域")
		zones = []M{}
	}
	caps := M{"accounts_readable": w == "", "zones_readable": zonesOK, "tunnels_readable": false, "dns_readable": false}
	if len(accounts) > 0 && cf.Valid(cf.Str(accounts[0], "id")) {
		_, e = c.List(ctx, "/accounts/"+cf.Str(accounts[0], "id")+"/cfd_tunnel", url.Values{"is_deleted": {"false"}})
		caps["tunnels_readable"] = e == nil
		if e != nil {
			warnings = append(warnings, "无法读取隧道")
		}
	}
	if len(zones) > 0 && cf.Valid(cf.Str(zones[0], "id")) {
		_, e = c.List(
			ctx,
			"/zones/"+cf.Str(zones[0], "id")+"/dns_records",
			url.Values{"name": {cf.Str(zones[0], "name")}},
		)
		caps["dns_readable"] = e == nil
		if e != nil {
			warnings = append(warnings, "无法读取 DNS")
		}
	}
	return M{
		"token_status": v["status"],
		"token_id":     v["id"],
		"accounts":     accounts,
		"zones":        zones,
		"capabilities": caps,
		"warnings":     warnings,
	}, nil
}
