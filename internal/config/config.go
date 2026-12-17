// Package config loads and validates the service's YAML configuration.
package config

import (
	"errors"
	"fmt"
	"os"
	"strings"

	"gopkg.in/yaml.v3"
)

const defaultUserAgent = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36"

// Config is the complete runtime configuration. It is loaded once at startup.
type Config struct {
	Token              string `yaml:"token"`
	Bind               string `yaml:"bind"`
	MaxSessions        int    `yaml:"max_sessions"`
	MaxConcurrency     int    `yaml:"max_concurrency"`
	SessionIdleSeconds int    `yaml:"session_idle_seconds"`
	ChromiumPath       string `yaml:"chromium_path"`
	UserAgent          string `yaml:"user_agent"`
	Timezone           string `yaml:"timezone"`
}

// Default returns the built-in defaults before applying a YAML file.
func Default() Config {
	return Config{
		Bind:               ":80",
		MaxSessions:        2,
		MaxConcurrency:     2,
		SessionIdleSeconds: 300,
		UserAgent:          defaultUserAgent,
		Timezone:           "Asia/Shanghai",
	}
}

// Load reads path as YAML, applies defaults for omitted fields, and validates it.
func Load(path string) (Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return Config{}, fmt.Errorf("read config: %w", err)
	}
	cfg := Default()
	if err := yaml.Unmarshal(data, &cfg); err != nil {
		return Config{}, fmt.Errorf("parse config: %w", err)
	}
	if err := cfg.Validate(); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

// Validate checks required values and bounds.
func (c Config) Validate() error {
	if strings.TrimSpace(c.Token) == "" {
		return errors.New("config: token is required")
	}
	if strings.TrimSpace(c.Bind) == "" {
		return errors.New("config: bind is required")
	}
	if c.MaxSessions < 1 {
		return errors.New("config: max_sessions must be >= 1")
	}
	if c.MaxConcurrency < 1 {
		return errors.New("config: max_concurrency must be >= 1")
	}
	if c.SessionIdleSeconds < 1 {
		return errors.New("config: session_idle_seconds must be >= 1")
	}
	if strings.TrimSpace(c.UserAgent) == "" {
		return errors.New("config: user_agent must not be empty")
	}
	if strings.TrimSpace(c.Timezone) == "" {
		return errors.New("config: timezone must not be empty")
	}
	return nil
}
