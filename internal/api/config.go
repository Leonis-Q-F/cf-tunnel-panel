package api

import (
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"

	"cf-tunnel-panel/internal/store"

	cf "cf-tunnel-panel/internal/cloudflare"
)

func (s *Server) state(k cf.Key, c cf.Config, client *cf.Client) (M, error) {
	id := ""
	if c.Writable() {
		if _, e := s.db.Exec("DELETE FROM snapshots WHERE expires<=unixepoch()"); e != nil {
			return nil, e
		}
		e := s.db.QueryRow("SELECT id FROM snapshots WHERE user_id=1 AND account_id=? AND tunnel_id=? AND version IS ? AND hash=? AND expires>unixepoch()+3600", k.Account, k.Tunnel, c.Version, c.Hash()).
			Scan(&id)
		if e == nil {
			return c.View(k, id, client), nil
		}
		if !errors.Is(e, sql.ErrNoRows) {
			return nil, e
		}
		id = "snap_" + rand.Text()
		encrypted := s.db.Seal("snapshot/"+id+k.Path(), string(cf.JSON(c.Data)))
		_, e = s.db.Exec(
			"INSERT INTO snapshots VALUES(?,1,?,?,?,?,?,unixepoch()+86400)",
			id,
			k.Account,
			k.Tunnel,
			c.Version,
			c.Hash(),
			encrypted,
		)
		if e != nil {
			return nil, e
		}
	}
	return c.View(k, id, client), nil
}

func (s *Server) readConfig(q *request) (any, error) {
	c, p, e := s.resolve(q, false)
	if e != nil {
		return nil, e
	}
	key := profileScope(p) + "|config|" + q.key.Account + "|" + q.key.Tunnel
	if !wantRefresh(q.Request) {
		if cached, ok := s.cache.getRaw(key); ok {
			return cached, nil
		}
	}
	out, e := s.configState(q, c)
	if e != nil {
		return nil, e
	}
	s.cache.set(key, q.key.Account, q.key.Tunnel, out)
	return out, nil
}

func (s *Server) configState(q *request, c *cf.Client) (any, error) {
	live, e := c.Config(q.Context(), q.key)
	if e != nil {
		return nil, e
	}
	return s.state(q.key, live, c)
}

func (s *Server) restore(scope, encrypted, hash string, version *int) (cf.Config, error) {
	raw, e := s.db.Read(scope, encrypted)
	if e != nil {
		return cf.Config{}, e
	}
	data, e := cf.Decode([]byte(raw))
	c := cf.Config{Source: "cloudflare", Version: version, Uninitialized: version == nil, Data: cf.Obj(data)}
	if e != nil || !c.Writable() || c.Hash() != hash {
		return cf.Config{}, errors.New("配置快照损坏")
	}
	return c, nil
}

func (s *Server) baseline(q *request, version *int, hash string, rollback bool) (cf.Config, error) {
	k := q.key
	var id, encrypted string
	query := "SELECT id,config_json FROM snapshots WHERE user_id=1 AND account_id=? AND tunnel_id=? AND version IS ? AND hash=? AND expires>unixepoch()"
	args := []any{k.Account, k.Tunnel, version, hash}
	if !rollback {
		query += " AND id=?"
		args = append(args, cf.Str(q.body, "base_snapshot_id"))
	}
	e := s.db.QueryRow(query, args...).Scan(&id, &encrypted)
	if e != nil {
		return cf.Config{}, e
	}
	return s.restore("snapshot/"+id+k.Path(), encrypted, hash, version)
}

func (s *Server) backup(k cf.Key, c cf.Config, actor, summary, source string) (int64, error) {
	encrypted := s.db.Seal("backup"+k.Path(), string(cf.JSON(c.Data)))
	res, e := s.db.Exec(
		"INSERT INTO config_backups(account_id,tunnel_id,remote_version,config_hash,summary,source,actor,rule_count,created_at,config_json) VALUES(?,?,?,?,?,?,?,?,?,?)",
		k.Account,
		k.Tunnel,
		c.Version,
		c.Hash(),
		summary,
		source,
		actor,
		max(0, len(c.Rules())-1),
		store.Now(),
		encrypted,
	)
	if e != nil {
		return 0, e
	}
	return res.LastInsertId()
}

type backup struct {
	view            M
	encrypted, hash string
	version         *int
}

func scanBackup(row *sql.Rows, b *backup) error {
	var id, count int
	var account, tunnel, summary, source, actor, created string
	e := row.Scan(
		&id,
		&account,
		&tunnel,
		&b.version,
		&b.hash,
		&summary,
		&source,
		&actor,
		&count,
		&created,
		&b.encrypted,
	)
	b.view = M{
		"id":             id,
		"account_id":     account,
		"tunnel_id":      tunnel,
		"remote_version": b.version,
		"config_hash":    b.hash,
		"summary":        summary,
		"source":         source,
		"actor":          actor,
		"rule_count":     count,
		"created_at":     created,
	}
	return e
}

const backupSQL = "SELECT * FROM config_backups WHERE account_id=? AND tunnel_id=?"

func (s *Server) backups(q *request) (any, error) {
	rows, e := store.List(s.db, scanBackup, backupSQL+" ORDER BY id DESC", q.key.Account, q.key.Tunnel)
	items := []M{}
	for _, b := range rows {
		items = append(items, b.view)
	}
	return M{"items": items}, e
}

func (s *Server) loadBackup(q *request) (M, cf.Config, error) {
	rows, e := store.List(s.db, scanBackup, backupSQL+" AND id=?", q.key.Account, q.key.Tunnel, q.PathValue("backup"))
	if e != nil {
		return nil, cf.Config{}, e
	}
	if len(rows) != 1 {
		return nil, cf.Config{}, sql.ErrNoRows
	}
	b := rows[0]
	c, e := s.restore("backup"+q.key.Path(), b.encrypted, b.hash, b.version)
	return b.view, c, e
}

func (s *Server) previewBackup(q *request) (any, error) {
	b, target, e := s.loadBackup(q)
	if e != nil {
		return nil, e
	}
	c, _, e := s.resolve(q, false)
	if e != nil {
		return nil, e
	}
	live, e := c.Config(q.Context(), q.key)
	if e != nil {
		return nil, e
	}
	if !live.Writable() || live.Empty() {
		return nil, cf.Readonly()
	}
	if _, e = s.state(q.key, live, c); e != nil {
		return nil, e
	}
	return M{
		"backup": b, "can_rollback": !target.Empty(),
		"current_version":         live.Version,
		"current_config_hash":     live.Hash(),
		"diff":                    cf.Diff(live, target, c),
		"backup_config_redacted":  cf.Safe(c, target.Data),
		"current_config_redacted": cf.Safe(c, live.Data),
	}, nil
}

func (s *Server) mutate(q *request) (any, error) {
	k := q.key
	defer s.lock(k)()
	c, _, e := s.resolve(q, q.Method == "PUT" || q.PathValue("backup") != "")
	if e != nil {
		return nil, e
	}
	rollback := q.PathValue("backup") != ""
	preview := !rollback && q.Method == "POST"
	value, present := q.body["base_version"]
	n, ok := cf.Integer(value)
	version := &n
	if present && value == nil && !rollback {
		version = nil
		ok = true
	}
	hash := cf.Str(q.body, "base_config_hash")
	if !ok || len(hash) != 64 {
		return nil, cf.Invalid("配置基线无效")
	}
	base, e := s.baseline(q, version, hash, rollback)
	if errors.Is(e, sql.ErrNoRows) {
		if err := c.Remote(q.Context(), k); err != nil {
			return nil, err
		}
		return nil, cf.Invalid("基线已失效，请重新加载配置或预览回滚")
	}
	if e != nil {
		return nil, e
	}
	var next cf.Config
	source, summary := "pre_update", cf.Str(q.body, "summary")
	if rollback && base.Empty() {
		return nil, cf.Readonly()
	}
	if rollback {
		_, next, e = s.loadBackup(q)
		if e == nil && next.Empty() {
			return nil, cf.Invalid("初始化前的空配置仅供核对，无法回滚")
		}
		source, summary = "pre_rollback", cf.Str(q.body, "reason")
	} else {
		next, e = base.Edit(cf.Obj(q.body["operation"]))
	}
	if e != nil {
		return nil, e
	}
	ctx := q.Context()
	diff := cf.Diff(base, next, c)
	var payload json.RawMessage
	if !preview {
		payload = cf.JSON(M{"config": next.Data})
	}
	live, e := c.Config(ctx, k)
	if e != nil {
		return nil, e
	}
	if !live.Writable() {
		return nil, cf.Readonly()
	}

	liveHash := live.Hash()
	conflict := !sameVersion(version, live.Version) || hash != liveHash
	details := M{
		"base_version":       version,
		"remote_version":     live.Version,
		"base_config_hash":   hash,
		"remote_config_hash": liveHash,
		"remote_drift_diff":  nil,
	}
	if conflict {
		details["remote_drift_diff"] = cf.Diff(base, live, c)
		details["proposed_vs_remote_diff"] = cf.Diff(live, next, c)
		if !preview {
			s.cache.invalidateTunnel(k.Account, k.Tunnel)
			latest, e := s.state(k, live, c)
			if e != nil {
				return nil, e
			}
			details["latest_config_state"] = latest
			return nil, &cf.Error{
				Status:  409,
				Code:    "CONFIG_CONFLICT",
				Message: "远端配置已变更，请查看差异后重新加载。",
				Details: details,
			}
		}
	}

	if preview {
		warnings := []string{}
		for _, v := range next.Rules() {
			o := cf.Origin(cf.Obj(cf.Obj(v)["originRequest"]))
			warnings = append(warnings, o["raw_duration_warnings"].([]string)...)
		}
		details["conflict"] = conflict
		details["diff"] = diff
		details["warnings"] = warnings
		details["proposed_config_hash"] = next.Hash()
		details["proposed_config_redacted"] = cf.Safe(c, next.Data)
		details["remote_config_redacted"] = cf.Safe(c, live.Data)
		return details, nil
	}
	id, e := s.backup(k, live, q.user, c.Clean(summary), source)
	if e != nil {
		return nil, e
	}
	if e = c.Do(ctx, "PUT", k.Path()+"/configurations", payload, nil); e != nil {
		return nil, e
	}
	s.cache.invalidateTunnel(k.Account, k.Tunnel)
	saved, e := c.Config(ctx, k)
	if e != nil {
		return nil, e
	}
	warnings := []string{}
	previous := 0
	from := "未初始化"
	if version != nil {
		previous = *version
		from = fmt.Sprintf("v%d", previous)
	}
	if saved.Version != nil && *saved.Version > previous+1 {
		advice := "可通过备份快照核对与回滚"
		if base.Empty() {
			advice = "初始空配置备份仅供核对，请刷新检查远端最新规则"
		}
		warnings = append(
			warnings,
			fmt.Sprintf("远端版本号跳跃（%s -> v%d），提交间隙可能存在外部并发写入，%s", from, *saved.Version, advice),
		)
	}
	verificationError := func(message string) error {
		return &cf.Error{
			Status:  502,
			Code:    "UPSTREAM_ERROR",
			Message: message,
			Details: M{"warnings": warnings, "base_version": version, "remote_version": saved.Version},
		}
	}
	if !saved.Writable() || !next.SameRules(saved) {
		return nil, verificationError("写入后的配置与预期不符，请重新加载")
	}
	if !next.RetainsTopLevel(saved) {
		return nil, verificationError("写入后远端丢失或改写了原有顶层配置，请核对远端与备份")
	}
	state, e := s.state(k, saved, c)
	if e != nil {
		return nil, e
	}
	result := M{"new_config_state": state, "diff": diff, "warnings": warnings}
	if rollback {
		result["rolled_back"] = true
		result["pre_rollback_backup_id"] = id
	} else {
		result["applied"] = true
		result["backup_id"] = id
	}
	return result, nil
}
func sameVersion(a, b *int) bool { return a == b || a != nil && b != nil && *a == *b }
