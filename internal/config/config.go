// Package config loads settings from PANTALAN_* environment variables.
//
// The environment is passed in rather than read from the process, so the
// entrypoint can be driven in-process with an environment of its own.
package config

import (
	"errors"
	"fmt"
	"net/netip"
	"strconv"
)

type Config struct {
	DashboardAddr string // HTTPS: Dashboard, REST API, webhooks, /healthz
	// AdminToolsAddr is the Dashboard's second port (HTTPS): the
	// Databases' admin tools, behind the Dashboard's session.
	AdminToolsAddr string
	ProxyAddr      string // public traffic to deployed apps
	ProxyTLSAddr   string // the same over HTTPS, for Domains with a Certificate
	DataDir        string
	AdminToken     string
	WebhookSecret  string // for hand-added repo hooks; empty refuses them, not GitHub Connections' pushes
	Workers        int    // concurrent deployments
	PublicIP       string // the Admin's override of the Node's Public IP; "" finds it
}

// Load reads the service's settings through getenv, which returns "" for an
// unset variable, like os.Getenv.
func Load(getenv func(string) string) (Config, error) {
	cfg := Config{
		DashboardAddr:  or(getenv("PANTALAN_DASHBOARD_ADDR"), ":8443"),
		AdminToolsAddr: or(getenv("PANTALAN_ADMIN_TOOLS_ADDR"), ":8444"),
		ProxyAddr:      or(getenv("PANTALAN_PROXY_ADDR"), ":80"),
		ProxyTLSAddr:   or(getenv("PANTALAN_PROXY_TLS_ADDR"), ":443"),
		DataDir:        DataDir(getenv),
		AdminToken:     getenv("PANTALAN_ADMIN_TOKEN"),
		WebhookSecret:  getenv("PANTALAN_WEBHOOK_SECRET"),
		Workers:        2,
		PublicIP:       getenv("PANTALAN_PUBLIC_IP"),
	}
	if v := getenv("PANTALAN_WORKERS"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 {
			return Config{}, fmt.Errorf("PANTALAN_WORKERS must be a positive integer, got %q", v)
		}
		cfg.Workers = n
	}
	if ip, err := netip.ParseAddr(cfg.PublicIP); cfg.PublicIP != "" && (err != nil || !ip.Is4()) {
		return Config{}, fmt.Errorf("PANTALAN_PUBLIC_IP must be an IPv4 address, got %q", cfg.PublicIP)
	}
	if cfg.AdminToken == "" {
		return Config{}, errors.New("PANTALAN_ADMIN_TOKEN is required")
	}
	return cfg, nil
}

// DataDir is the data directory alone, for commands that open it without
// needing the rest of the service's settings (such as the Admin Token).
func DataDir(getenv func(string) string) string {
	return or(getenv("PANTALAN_DATA_DIR"), "/var/lib/pantalan")
}

func or(v, fallback string) string {
	if v != "" {
		return v
	}
	return fallback
}
