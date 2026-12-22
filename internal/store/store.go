package store

import (
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"time"

	cf "cf-tunnel-panel/internal/cloudflare"
	"cf-tunnel-panel/internal/crypto"

	_ "modernc.org/sqlite"
)

type DB struct {
	*sql.DB
	crypto.Vault
}

const (
	backupTable = `CREATE TABLE IF NOT EXISTS config_backups(id INTEGER PRIMARY KEY AUTOINCREMENT,account_id TEXT,tunnel_id TEXT,remote_version INTEGER,config_hash TEXT,summary TEXT,source TEXT,actor TEXT,rule_count INTEGER,created_at TEXT,config_json TEXT);`
	schema      = `
CREATE TABLE IF NOT EXISTS meta(key TEXT PRIMARY KEY,value TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS admin_users(id INTEGER PRIMARY KEY CHECK(id=1),username TEXT NOT NULL,password_hash TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS sessions(id TEXT PRIMARY KEY,user_id INTEGER REFERENCES admin_users(id),expires INTEGER NOT NULL);
CREATE TABLE IF NOT EXISTS cf_credentials(id TEXT PRIMARY KEY,name TEXT,api_token TEXT,default_account_id TEXT,is_active INTEGER,created_at TEXT,updated_at TEXT);
CREATE UNIQUE INDEX IF NOT EXISTS one_active ON cf_credentials(is_active) WHERE is_active=1;
CREATE TABLE IF NOT EXISTS tunnel_runners(account_id TEXT,tunnel_id TEXT,mode TEXT,auto_start INTEGER,allow_duplicate INTEGER,token_source TEXT,tunnel_token TEXT,profile_id TEXT NOT NULL DEFAULT '',PRIMARY KEY(account_id,tunnel_id));
` + backupTable + `
CREATE TABLE IF NOT EXISTS snapshots(id TEXT PRIMARY KEY,user_id INTEGER REFERENCES admin_users(id),account_id TEXT,tunnel_id TEXT,version INTEGER,hash TEXT,config_json TEXT,expires INTEGER);
CREATE INDEX IF NOT EXISTS snap_lookup ON snapshots(user_id,account_id,tunnel_id,version,hash);
CREATE TABLE IF NOT EXISTS audit_logs(id INTEGER PRIMARY KEY,actor TEXT,action TEXT,resource_type TEXT,resource_id TEXT,detail TEXT,created_at TEXT);
`
)

func Now() string { return time.Now().UTC().Format(time.RFC3339) }
func Open(dir, key string) (*DB, error) {
	d, e := openDB(dir, key)
	if e != nil {
		return nil, fmt.Errorf("数据目录 %s (uid=%d gid=%d): %w", dir, os.Getuid(), os.Getgid(), e)
	}
	return d, nil
}

func openDB(dir, key string) (*DB, error) {
	if e := os.MkdirAll(dir, 0o700); e != nil {
		return nil, e
	}
	path, e := filepath.Abs(filepath.Join(dir, "panel.db"))
	if e != nil {
		return nil, e
	}
	f, e := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if e != nil {
		return nil, e
	}
	if e = f.Close(); e != nil {
		return nil, e
	}
	u := url.URL{Scheme: "file", Path: path}
	db, e := sql.Open(
		"sqlite",
		u.String()+"?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=foreign_keys(1)&_txlock=immediate",
	)
	if e != nil {
		return nil, e
	}
	d := &DB{DB: db}
	db.SetMaxOpenConns(6)
	if e = d.init(dir, key); e != nil {
		_ = db.Close()
		return nil, e
	}
	return d, nil
}

func (d *DB) init(dir, key string) error {
	var mode string
	if e := d.QueryRow("PRAGMA journal_mode").Scan(&mode); e != nil {
		return e
	}
	if mode != "wal" {
		return errors.New("SQLite WAL 不可用")
	}
	return d.Tx(func(tx *sql.Tx) error {
		if _, e := tx.Exec(schema); e != nil {
			return e
		}
		var auto bool
		if e := tx.QueryRow("SELECT instr(upper(sql),'AUTOINCREMENT')>0 FROM sqlite_schema WHERE name='config_backups'").
			Scan(&auto); e != nil {
			return e
		}
		if !auto {
			if _, e := tx.Exec(
				"ALTER TABLE config_backups RENAME TO old_backups;" + backupTable + "INSERT INTO config_backups SELECT * FROM old_backups;DROP TABLE old_backups;",
			); e != nil {
				return e
			}
		}
		var bound bool
		if e := tx.QueryRow("SELECT EXISTS(SELECT 1 FROM pragma_table_info('tunnel_runners') WHERE name='profile_id')").
			Scan(&bound); e != nil {
			return e
		}
		if !bound {
			if _, e := tx.Exec("ALTER TABLE tunnel_runners ADD COLUMN profile_id TEXT NOT NULL DEFAULT ''"); e != nil {
				return e
			}
		}
		var check string
		err := tx.QueryRow("SELECT value FROM meta WHERE key='sentinel'").Scan(&check)
		fresh := errors.Is(err, sql.ErrNoRows)
		if err != nil && !fresh {
			return err
		}
		v, e := crypto.Open(filepath.Join(dir, "master.key"), key, !fresh)
		if e != nil {
			return e
		}
		d.Vault = v
		if fresh {
			_, e = tx.Exec("INSERT INTO meta VALUES('sentinel',?)", v.Seal("meta", "panel"))
			return e
		}
		s, e := v.Read("meta", check)
		if e != nil || s != "panel" {
			return errors.New("主密钥与数据库不匹配")
		}
		if e = d.cleanAccounts(tx); e != nil {
			return e
		}
		_, e = tx.Exec(
			"DELETE FROM sessions WHERE expires<=unixepoch(); DELETE FROM snapshots WHERE expires<=unixepoch()",
		)
		return e
	})
}

func (d *DB) Tx(fn func(*sql.Tx) error) error {
	tx, e := d.Begin()
	if e != nil {
		return e
	}
	defer func() { _ = tx.Rollback() }()
	if e = fn(tx); e != nil {
		return e
	}
	return tx.Commit()
}

type queryer interface {
	Query(string, ...any) (*sql.Rows, error)
}

func List[T any](d queryer, scan func(*sql.Rows, *T) error, q string, args ...any) ([]T, error) {
	rows, e := d.Query(q, args...)
	if e != nil {
		return nil, e
	}
	defer func() { _ = rows.Close() }()
	out := []T{}
	for rows.Next() {
		var item T
		if e = scan(rows, &item); e != nil {
			return nil, e
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

type Profile struct {
	ID, Name, Token, Account, Created, Updated string
	Active                                     bool
}

func (d *DB) Profiles() ([]Profile, error) {
	return d.profiles(d)
}

func (d *DB) cleanAccounts(tx *sql.Tx) error {
	all, e := d.profiles(tx)
	if e != nil {
		return e
	}
	tokens := make(map[string]bool, len(all))
	for _, p := range all {
		tokens[p.Token] = true
	}
	for _, p := range all {
		if p.Account == "" || cf.ValidAccount(p.Account) && !tokens[p.Account] {
			continue
		}
		if _, e := tx.Exec("UPDATE cf_credentials SET default_account_id='' WHERE id=?", p.ID); e != nil {
			return e
		}
	}
	return nil
}

func (d *DB) profiles(q queryer) ([]Profile, error) {
	return List(q, func(r *sql.Rows, p *Profile) error {
		if e := r.Scan(&p.ID, &p.Name, &p.Token, &p.Account, &p.Active, &p.Created, &p.Updated); e != nil {
			return e
		}
		val, e := d.Read("profile/"+p.ID, p.Token)
		p.Token = val
		return e
	}, "SELECT id,name,api_token,coalesce(default_account_id,''),is_active,created_at,updated_at FROM cf_credentials ORDER BY rowid")
}

func (d *DB) Profile(id string) (Profile, error) {
	all, e := d.Profiles()
	if e != nil {
		return Profile{}, e
	}
	for _, p := range all {
		if id == p.ID || id == "" && p.Active {
			return p, nil
		}
	}
	return Profile{}, sql.ErrNoRows
}

func (d *DB) Save(p Profile) error {
	return d.Tx(func(tx *sql.Tx) error {
		if _, e := tx.Exec(
			"UPDATE cf_credentials SET default_account_id='' WHERE default_account_id=?",
			p.Token,
		); e != nil {
			return e
		}
		if p.Active {
			if _, e := tx.Exec("UPDATE cf_credentials SET is_active=0"); e != nil {
				return e
			}
		}
		_, e := tx.Exec(
			"INSERT OR REPLACE INTO cf_credentials VALUES(?,?,?,?,?,?,?)",
			p.ID,
			p.Name,
			d.Seal("profile/"+p.ID, p.Token),
			p.Account,
			p.Active,
			p.Created,
			p.Updated,
		)
		return e
	})
}
