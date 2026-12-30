package config

import (
	"fmt"
	"os"

	"github.com/BurntSushi/toml"
)

type Config struct {
	SIP  *SIPConfig  `toml:"sip"`
	User *UserConfig `toml:"user"`
}

type SIPConfig struct {
	Agent         string `toml:"agent"`
	ListenAddr    string `toml:"listen_addr"`
	ExternalIP    string `toml:"external_ip"`
	RTPPortMin    int    `toml:"rtp_port_min"`
	RTPPortMax    int    `toml:"rtp_port_max"`
	FrontendCodec string `toml:"frontend_codec"`
	BackendCodec  string `toml:"backend_codec"`
}

type UserConfig struct {
	Realm   string            `toml:"realm"`
	Expires int               `toml:"expires"`
	Users   map[string]string `toml:"users"`
}

func Load(path string) (*Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read config: %w", err)
	}

	cfg := &Config{}
	if err := toml.Unmarshal(data, cfg); err != nil {
		return nil, fmt.Errorf("parse config: %w", err)
	}

	// Defaults
	if cfg.SIP.ListenAddr == "" {
		cfg.SIP.ListenAddr = "0.0.0.0:5060"
	}
	if cfg.SIP.RTPPortMin == 0 {
		cfg.SIP.RTPPortMin = 10000
	}
	if cfg.SIP.RTPPortMax == 0 {
		cfg.SIP.RTPPortMax = 20000
	}
	if cfg.SIP.FrontendCodec == "" {
		cfg.SIP.FrontendCodec = "PCMU"
	}
	if cfg.User == nil {
		cfg.User = &UserConfig{}
	}
	if cfg.User.Realm == "" {
		cfg.User.Realm = "demo-sip"
	}
	if cfg.User.Expires == 0 {
		cfg.User.Expires = 600
	}
	if cfg.User.Users == nil {
		cfg.User.Users = make(map[string]string)
	}

	return cfg, nil
}
