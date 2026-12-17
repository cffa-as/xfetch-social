package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLoadAppliesDefaults(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(path, []byte("token: secret\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Bind != ":80" || cfg.MaxSessions != 2 || cfg.MaxConcurrency != 2 || cfg.SessionIdleSeconds != 300 {
		t.Fatalf("unexpected defaults: %+v", cfg)
	}
	if cfg.Timezone != "Asia/Shanghai" || cfg.UserAgent == "" {
		t.Fatalf("missing browser defaults: %+v", cfg)
	}
}

func TestLoadRequiresToken(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte("bind: ':8080'\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(path); err == nil {
		t.Fatal("expected missing token error")
	}
}

func TestValidateRejectsInvalidBounds(t *testing.T) {
	cfg := Default()
	cfg.Token = "x"
	cfg.MaxConcurrency = 0
	if err := cfg.Validate(); err == nil {
		t.Fatal("expected max_concurrency error")
	}
}

func TestProxyConfig(t *testing.T) {
	cfg := Default()
	cfg.Token = "x"
	cfg.Proxy.Server = "proxy.example.com:8080"
	if err := cfg.Validate(); err != nil {
		t.Fatal(err)
	}
	if got := cfg.Proxy.NormalizedServer(); got != "http://proxy.example.com:8080" {
		t.Fatalf("NormalizedServer() = %q", got)
	}
	cfg.Proxy.Server = "socks5://proxy.example.com:1080"
	cfg.Proxy.Username = "u"
	cfg.Proxy.Password = "p"
	if err := cfg.Validate(); err != nil {
		t.Fatal(err)
	}
	if !cfg.Proxy.HasAuth() || cfg.Proxy.NormalizedServer() != "socks5://proxy.example.com:1080" {
		t.Fatalf("unexpected proxy config: %+v", cfg.Proxy)
	}
}

func TestProxyConfigRejectsBadInput(t *testing.T) {
	cfg := Default()
	cfg.Token = "x"
	cfg.Proxy.Username = "u"
	if err := cfg.Validate(); err == nil {
		t.Fatal("expected proxy.server requirement")
	}
	cfg.Proxy = ProxyConfig{Server: "ftp://proxy.example.com:21"}
	if err := cfg.Validate(); err == nil {
		t.Fatal("expected scheme validation error")
	}
}
