package config

import (
	"errors"
	"net/url"
	"os"
	"strconv"
	"time"
)

type Config struct {
	ListenAddr           string
	DataDir              string
	CloudflareAPIBaseURL string
	CloudflaredBinary    string
	CACertDir            string
	MasterKey            string
	AdminUser            string
	AdminPassword        string
	TrustProxy           bool
	SessionTTL           time.Duration
	LogRingSize          int
	ProbeTimeout         time.Duration
	ReadCacheTTL         time.Duration
	AllowLoopbackProbe   bool
}

func env(k, d string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return d
}

func ListenAddr() string { return env("PANEL_LISTEN_ADDR", ":8080") }

func Load() (Config, error) {
	c := Config{
		ListenAddr:           ListenAddr(),
		DataDir:              env("PANEL_DATA_DIR", env("DATA_DIR", "/data")),
		CloudflareAPIBaseURL: env("PANEL_CF_API_BASE_URL", "https://api.cloudflare.com/client/v4"),
		CloudflaredBinary:    env("PANEL_CLOUDFLARED_BINARY", "cloudflared"),
		CACertDir:            os.Getenv("PANEL_CA_CERT_DIR"),
		MasterKey:            os.Getenv("PANEL_MASTER_KEY"),
		AdminUser:            os.Getenv("PANEL_ADMIN_USER"),
		AdminPassword:        os.Getenv("PANEL_ADMIN_PASSWORD"),
	}
	var err error
	if c.TrustProxy, err = strconv.ParseBool(env("PANEL_TRUST_PROXY", "false")); err != nil {
		return c, err
	}
	if c.AllowLoopbackProbe, err = strconv.ParseBool(env("PANEL_ALLOW_LOOPBACK_PROBE", "true")); err != nil {
		return c, err
	}
	if c.SessionTTL, err = time.ParseDuration(env("PANEL_SESSION_TTL", "24h")); err != nil {
		return c, err
	}
	if c.ProbeTimeout, err = time.ParseDuration(env("PANEL_PROBE_TIMEOUT", "5s")); err != nil {
		return c, err
	}
	if c.ReadCacheTTL, err = time.ParseDuration(env("PANEL_READ_CACHE_TTL", "30s")); err != nil {
		return c, err
	}
	c.LogRingSize, err = strconv.Atoi(env("PANEL_LOG_RING_SIZE", "500"))
	u, e := url.Parse(c.CloudflareAPIBaseURL)
	if err != nil || c.LogRingSize < 1 || c.LogRingSize > 100000 || c.SessionTTL <= 0 || c.ProbeTimeout <= 0 ||
		c.ReadCacheTTL < 0 ||
		e != nil ||
		u.Host == "" ||
		u.User != nil ||
		u.RawQuery != "" ||
		u.Fragment != "" ||
		(u.Scheme != "http" && u.Scheme != "https") ||
		(c.AdminUser == "") != (c.AdminPassword == "") {
		return c, errors.New("面板环境变量无效")
	}
	return c, nil
}
