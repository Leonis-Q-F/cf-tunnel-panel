package crypto

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"regexp"
	"strings"
	"sync"
	"unicode"

	"golang.org/x/crypto/argon2"
)

func Hash(b []byte) string { v := sha256.Sum256(b); return hex.EncodeToString(v[:]) }
func Exclusive(path, value string) error {
	f, e := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0o600)
	if e != nil {
		return e
	}
	_, e = f.WriteString(value)
	if e == nil {
		e = f.Sync()
	}
	return errors.Join(e, f.Close())
}

type Vault struct{ a cipher.AEAD }

func Open(path, env string, existing bool) (Vault, error) {
	k := env
	if k == "" {
		st, e := os.Lstat(path)
		if os.IsNotExist(e) && !existing {
			b := make([]byte, 32)
			rand.Read(b)
			k = base64.StdEncoding.EncodeToString(b)
			if e = Exclusive(path, k); e != nil {
				return Vault{}, e
			}
		} else {
			if e != nil {
				return Vault{}, e
			}
			if !st.Mode().IsRegular() || st.Mode().Perm() != 0o600 {
				return Vault{}, errors.New("master.key 必须为权限 0600 的普通文件")
			}
			b, e := os.ReadFile(path)
			if e != nil {
				return Vault{}, e
			}
			k = strings.TrimSpace(string(b))
		}
	}
	raw, e := base64.StdEncoding.DecodeString(k)
	if len(k) == 64 {
		raw, e = hex.DecodeString(k)
	}
	if len(k) == 32 {
		raw, e = []byte(k), nil
	}
	if e != nil || len(raw) != 32 {
		return Vault{}, errors.New("主密钥应为 32 字节或对应的 Base64、十六进制编码")
	}
	block, e := aes.NewCipher(raw)
	if e != nil {
		return Vault{}, e
	}
	a, e := cipher.NewGCM(block)
	return Vault{a}, e
}

func (v Vault) Seal(scope, value string) string {
	n := make([]byte, v.a.NonceSize())
	rand.Read(n)
	return "v1:" + base64.StdEncoding.EncodeToString(v.a.Seal(n, n, []byte(value), []byte(scope)))
}

func (v Vault) Read(scope, s string) (string, error) {
	raw, e := base64.StdEncoding.DecodeString(strings.TrimPrefix(s, "v1:"))
	n := v.a.NonceSize()
	if e != nil || !strings.HasPrefix(s, "v1:") || len(raw) < n {
		return "", errors.New("密文无效")
	}
	p, e := v.a.Open(nil, raw[:n], raw[n:], []byte(scope))
	return string(p), e
}

func password(p string, salt []byte) string {
	return hex.EncodeToString(salt) + "$" + hex.EncodeToString(argon2.IDKey([]byte(p), salt, 3, 64*1024, 2, 32))
}
func Password(p string) string { s := make([]byte, 16); rand.Read(s); return password(p, s) }
func Verify(p, h string) bool {
	s, _, _ := strings.Cut(h, "$")
	b, e := hex.DecodeString(s)
	return e == nil && len(b) == 16 && subtle.ConstantTimeCompare([]byte(password(p, b)), []byte(h)) == 1
}

type Redactor struct {
	mu       sync.RWMutex
	secrets  map[string]bool
	profiles map[string]string
}

func (r *Redactor) SetProfile(id, token string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if token == "" {
		delete(r.profiles, id)
		return
	}
	if r.profiles == nil {
		r.profiles = map[string]string{}
	}
	r.profiles[id] = token
}

func (r *Redactor) Add(values ...string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.secrets == nil {
		r.secrets = map[string]bool{}
	}
	for _, v := range values {
		if v != "" {
			r.secrets[v] = true
		}
	}
}

const (
	MaxLine       = 16384
	secretPattern = `(?i)(?:secret|passw(?:or)?d|token|cookie|api.?key|private.?key|access.?key|auth|credential|session)`
)

var sensitiveKey = regexp.MustCompile(secretPattern)

func SensitiveKey(k string) bool { return sensitiveKey.MatchString(k) }

var (
	tokens = regexp.MustCompile(
		`(?i:bearer\s+|tunnel_token\s*=\s*|--token(?:=|\s+))(?:"[^"]*"|'[^']*'|\S+)|\beyJ[A-Za-z0-9_-]{12,}\.[A-Za-z0-9_-]+(?:\.[A-Za-z0-9_-]+)?`,
	)
	encoded        = regexp.MustCompile(`\beyJ[A-Za-z0-9_/+-]{12,}={0,2}`)
	payload        = regexp.MustCompile(`(?i)updated to new configuration|["']ingress["']\s*:\s*\[`)
	sensitiveValue = regexp.MustCompile(
		`(?:["'][^"']*` + secretPattern + `[^"']*["']|[\w.-]*` + secretPattern + `[\w.-]*)\s*[:=]`,
	)
	urlScheme = regexp.MustCompile(`[A-Za-z][A-Za-z0-9+.-]*://`)
)

func (r *Redactor) Known(value string) bool {
	r.mu.RLock()
	defer r.mu.RUnlock()
	for _, token := range r.profiles {
		if token == value {
			return true
		}
	}
	return r.secrets[value]
}

func (r *Redactor) IsSecret(s string) bool {
	return r.Known(s) || tokens.MatchString(s) || encoded.MatchString(s) && maskEncoded(s) != s
}

func maskEncoded(s string) string {
	raw := strings.TrimRight(s, "=")
	b, e := base64.RawStdEncoding.DecodeString(raw)
	if e != nil {
		b, e = base64.RawURLEncoding.DecodeString(raw)
	}
	var m map[string]any
	if e == nil && json.Unmarshal(b, &m) == nil && m["a"] != nil && m["t"] != nil && m["s"] != nil {
		return "[REDACTED]"
	}
	return s
}

func userinfoEnd(authority string, quote rune) int {
	at := -1
	for i, c := range authority {
		if c == '/' || c == '?' || c == '#' || unicode.IsSpace(c) {
			break
		}
		if quote != 0 && c == quote || quote == 0 && (c == '"' || c == '<' || c == '>') {
			break
		}
		if c == '@' {
			at = i
		}
	}
	return at
}

func maskUserinfo(s string) string {
	var out strings.Builder
	last := 0
	for _, scheme := range urlScheme.FindAllStringIndex(s, -1) {
		var quote rune
		if i := scheme[0]; i > 0 && (s[i-1] == '\'' || s[i-1] == '"') {
			quote = rune(s[i-1])
		}
		start := scheme[1]
		at := userinfoEnd(s[start:], quote)
		if at < 0 {
			continue
		}
		out.WriteString(s[last:start])
		out.WriteString("[REDACTED]")
		last = start + at
	}
	if last == 0 {
		return s
	}
	out.WriteString(s[last:])
	return out.String()
}

func (r *Redactor) Log(line string) string {
	plain := strings.ReplaceAll(line, `\"`, `"`)
	if payload.MatchString(plain) {
		return "Updated to new configuration [CONFIG_PAYLOAD_REDACTED]"
	}
	if sensitiveValue.MatchString(plain) {
		return "[REDACTED]"
	}
	return r.Clean(line)
}

func (r *Redactor) Clean(s string) string { return r.CleanWith(s) }

func (r *Redactor) CleanWith(s string, extra ...string) string {
	if len(s) > MaxLine {
		return "[超长行已丢弃]"
	}
	s = maskUserinfo(s)
	s = tokens.ReplaceAllString(s, "[REDACTED]")
	s = encoded.ReplaceAllStringFunc(s, maskEncoded)
	for _, token := range extra {
		if token != "" {
			s = strings.ReplaceAll(s, token, "[REDACTED]")
		}
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	for _, token := range r.profiles {
		s = strings.ReplaceAll(s, token, "[REDACTED]")
	}
	for key := range r.secrets {
		s = strings.ReplaceAll(s, key, "[REDACTED]")
	}
	return s
}
