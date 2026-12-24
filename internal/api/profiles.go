package api

import (
	"crypto/rand"
	"database/sql"
	"errors"
	"strings"
	"time"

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
			if e != nil {
				return nil, e
			}
			s.red.SetProfile(p.ID, "")
			s.cache.invalidateAll()
			return M{"ok": true}, nil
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
	p.Updated = time.Now().UTC().Format(time.RFC3339Nano)
	p.Name = s.red.CleanWith(p.Name, p.Token)
	if e = s.db.Save(p); e != nil {
		return nil, e
	}
	s.red.SetProfile(p.ID, p.Token)
	s.cache.invalidateAll()
	return M{"profile": view(p)}, nil
}

func (s *Server) resolve(q *request, write bool) (*cf.Client, store.Profile, error) {
	values := q.Header.Values("X-CF-Profile-ID")
	if !write && len(values) == 0 && q.Method == "GET" && q.key.Tunnel == "" {
		values = q.URL.Query()["profile_id"]
	}
	expected := ""
	if len(values) > 0 {
		if len(values) != 1 || !cf.Valid(values[0]) {
			return nil, store.Profile{}, cf.Invalid("凭据 ID 无效")
		}
		expected = values[0]
	}
	id := expected
	if write {
		id = ""
	}
	p, e := s.db.Profile(id)
	if write && expected != "" && (errors.Is(e, sql.ErrNoRows) || e == nil && p.ID != expected) {
		return nil, p, problem(409, "PROFILE_MISMATCH", "当前生效的 Cloudflare 凭据已切换，请刷新页面后重试。")
	}
	if errors.Is(e, sql.ErrNoRows) && id == "" {
		return nil, p, cf.Invalid("请先启用 API 凭据")
	}
	if e != nil {
		return nil, p, e
	}
	c := s.client(p)
	if c.IsSecret(q.key.Account) || c.IsSecret(q.key.Tunnel) || c.IsSecret(p.Account) {
		return nil, p, cf.Invalid("资源标识无效")
	}
	return c, p, nil
}

func (s *Server) client(p store.Profile) *cf.Client {
	client := cf.NewWithTransport(s.cfg.CloudflareAPIBaseURL, p.Token, s.red, s.transport)
	client.ProfileID = p.ID
	return client
}

func (s *Server) accounts(q *request) (any, error) {
	c, p, e := s.resolve(q, false)
	if e != nil {
		return nil, e
	}
	key := profileScope(p) + "|accounts"
	if !wantRefresh(q.Request) {
		if cached, ok := s.cache.getRaw(key); ok {
			return cached, nil
		}
	}
	a, w, e := c.Accounts(q.Context(), p.Account)
	if e != nil {
		return nil, e
	}
	out := M{"items": a, "fallback_account_id": p.Account, "warning": w}
	s.cache.set(key, "", "", out)
	return out, nil
}

func (s *Server) zones(q *request) (any, error) {
	c, p, e := s.resolve(q, false)
	if e != nil {
		return nil, e
	}
	account := q.URL.Query().Get("account_id")
	key := profileScope(p) + "|zones|" + account
	if !wantRefresh(q.Request) {
		if cached, ok := s.cache.getRaw(key); ok {
			return cached, nil
		}
	}
	z, e := c.Zones(q.Context(), account)
	if cf.Denied(e) {
		out := M{"items": []M{}, "complete": false, "warning": "无区域读取权限"}
		s.cache.set(key, account, "", out)
		return out, nil
	}
	if e != nil {
		return nil, e
	}
	out := M{"items": z, "complete": true, "warning": ""}
	s.cache.set(key, account, "", out)
	return out, nil
}

func (s *Server) verify(q *request) (any, error) {
	p, e := s.db.Profile(q.PathValue("id"))
	if e != nil {
		return nil, e
	}
	c := s.client(p)
	result, e := c.Verify(q.Context(), p.Account)
	if e != nil {
		return nil, e
	}
	result["profile_id"], result["profile_name"], result["is_active"] = p.ID, c.Clean(p.Name), p.Active
	return result, nil
}
