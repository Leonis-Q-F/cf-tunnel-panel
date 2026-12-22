package api

import (
	"crypto/rand"
	"crypto/subtle"
	"database/sql"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"cf-tunnel-panel/internal/crypto"

	cf "cf-tunnel-panel/internal/cloudflare"
)

const cookieName = "cf_panel_session"

type attempt struct {
	count int
	until time.Time
}

func (s *Server) secure(q *request) bool {
	if q.TLS != nil {
		return true
	}
	if !s.cfg.TrustProxy {
		return false
	}
	chain := strings.Join(q.Header.Values("X-Forwarded-Proto"), ",")
	return strings.EqualFold(strings.TrimSpace(chain[strings.LastIndexByte(chain, ',')+1:]), "https")
}

func (s *Server) limited(q *request) bool {
	ip, _, _ := net.SplitHostPort(q.RemoteAddr)
	if s.cfg.TrustProxy {
		chain := strings.Split(strings.Join(q.Header.Values("X-Forwarded-For"), ","), ",")
		for i := len(chain) - 1; i >= 0; i-- {
			if v := net.ParseIP(strings.TrimSpace(chain[i])); v != nil {
				ip = v.String()
				break
			}
		}
	}
	s.rateMu.Lock()
	defer s.rateMu.Unlock()
	now := time.Now()
	for k, v := range s.limits {
		if now.After(v.until) {
			delete(s.limits, k)
		}
	}
	a := s.limits[ip]
	if a.count == 0 {
		a.until = now.Add(time.Minute)
	}
	a.count++
	s.limits[ip] = a
	return a.count > 8
}

func (s *Server) initialized() (bool, error) {
	var ok bool
	e := s.db.QueryRow("SELECT EXISTS(SELECT 1 FROM admin_users)").Scan(&ok)
	return ok, e
}
func (s *Server) tokenFile() string { return filepath.Join(s.cfg.DataDir, "setup.token") }
func (s *Server) bootstrap() error {
	ok, e := s.initialized()
	if e != nil {
		return e
	}
	if !ok && s.cfg.AdminUser != "" {
		_, e = s.db.Exec("INSERT INTO admin_users VALUES(1,?,?)", s.cfg.AdminUser, crypto.Password(s.cfg.AdminPassword))
		if e != nil {
			return e
		}
		ok = true
	}
	if ok {
		if e = os.Remove(s.tokenFile()); e != nil && !os.IsNotExist(e) {
			return e
		}
		return nil
	}
	token := rand.Text()
	if e = crypto.Exclusive(s.tokenFile(), token); e == nil {
		fmt.Fprintf(os.Stderr, "首次启动一次性初始化令牌已写入 %s（权限 0600），请从宿主机数据目录或 docker exec 读取。\n", s.tokenFile())
	} else if !os.IsExist(e) {
		return e
	}
	st, e := os.Lstat(s.tokenFile())
	if e != nil {
		return e
	}
	if !st.Mode().IsRegular() || st.Mode().Perm() != 0o600 || st.Size() < 20 {
		return errors.New("setup.token 无效")
	}
	b, e := os.ReadFile(s.tokenFile())
	s.red.Add(string(b))
	return e
}

func (s *Server) authStatus(q *request) (any, error) {
	ok, e := s.initialized()
	return M{"initialized": ok, "requires_setup_token": !ok, "authenticated": q.user != "", "username": q.user}, e
}

func (s *Server) cookie(q *request, value string, expires time.Time) {
	c := &http.Cookie{
		Name:     cookieName,
		Value:    value,
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   s.secure(q),
		Expires:  expires,
	}
	if value == "" {
		c.MaxAge = -1
	}
	http.SetCookie(q.w, c)
}

func (s *Server) session(q *request, user, hash string, setup bool) (any, error) {
	value, expires := rand.Text(), time.Now().Add(s.cfg.SessionTTL)
	e := s.db.Tx(func(tx *sql.Tx) error {
		if setup {
			if _, e := tx.Exec("INSERT INTO admin_users VALUES(1,?,?)", user, hash); e != nil {
				return e
			}
		}
		res, e := tx.Exec(
			"INSERT INTO sessions SELECT ?,id,? FROM admin_users WHERE username=? AND password_hash=?",
			crypto.Hash([]byte(value)),
			expires.Unix(),
			user,
			hash,
		)
		if e != nil {
			return e
		}
		if n, _ := res.RowsAffected(); n != 1 {
			return problem(401, "UNAUTHORIZED", "账号已变更")
		}
		return nil
	})
	if e != nil {
		return nil, e
	}
	q.user = user
	s.cookie(q, value, expires)
	return M{"authenticated": true, "username": user}, nil
}

func (s *Server) setup(q *request) (any, error) {
	s.setupMu.Lock()
	defer s.setupMu.Unlock()
	ok, e := s.initialized()
	if e != nil {
		return nil, e
	}
	if ok {
		return nil, problem(409, "ALREADY_INITIALIZED", "已完成初始化")
	}
	b, e := os.ReadFile(s.tokenFile())
	if e != nil {
		return nil, e
	}
	if subtle.ConstantTimeCompare(b, []byte(cf.Str(q.body, "setup_token"))) != 1 {
		return nil, problem(403, "FORBIDDEN", "初始化令牌无效")
	}
	user, pw := strings.TrimSpace(cf.Str(q.body, "username")), cf.Str(q.body, "password")
	if user == "" || len(user) > 128 || len(pw) < 8 {
		return nil, cf.Invalid("请输入用户名及至少 8 字节的密码")
	}
	q.status = 201
	out, e := s.session(q, user, crypto.Password(pw), true)
	if e != nil {
		return nil, e
	}
	return out, os.Remove(s.tokenFile())
}

func (s *Server) login(q *request) (any, error) {
	if s.limited(q) {
		return nil, problem(429, "RATE_LIMITED", "登录过于频繁，请稍后重试")
	}
	var user, h string
	e := s.db.QueryRow("SELECT username,password_hash FROM admin_users").Scan(&user, &h)
	if e != nil && !errors.Is(e, sql.ErrNoRows) {
		return nil, e
	}
	if !crypto.Verify(cf.Str(q.body, "password"), h) || user != cf.Str(q.body, "username") {
		return nil, problem(401, "UNAUTHORIZED", "用户名或密码错误")
	}
	return s.session(q, user, h, false)
}

func (s *Server) logout(q *request) (any, error) {
	if _, e := s.db.Exec("DELETE FROM sessions WHERE id=?", q.session); e != nil {
		return nil, e
	}
	s.cookie(q, "", time.Unix(1, 0))
	return M{"ok": true}, nil
}

func (s *Server) password(q *request) (any, error) {
	var h string
	if e := s.db.QueryRow("SELECT password_hash FROM admin_users").Scan(&h); e != nil {
		return nil, e
	}
	if !crypto.Verify(cf.Str(q.body, "current_password"), h) {
		return nil, problem(403, "FORBIDDEN", "原密码错误")
	}
	pw := cf.Str(q.body, "new_password")
	if len(pw) < 8 {
		return nil, cf.Invalid("密码至少 8 字节")
	}
	next := crypto.Password(pw)
	e := s.db.Tx(func(tx *sql.Tx) error {
		res, e := tx.Exec("UPDATE admin_users SET password_hash=? WHERE password_hash=?", next, h)
		if e != nil {
			return e
		}
		if n, _ := res.RowsAffected(); n != 1 {
			return problem(403, "FORBIDDEN", "原密码已变更")
		}
		_, e = tx.Exec("DELETE FROM sessions WHERE id<>?", q.session)
		return e
	})
	return M{"ok": true}, e
}
