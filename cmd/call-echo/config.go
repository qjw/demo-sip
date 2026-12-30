package main

import (
	"fmt"
	"os"

	"github.com/BurntSushi/toml"
)

type Config struct {
	SIP *SIPConfig `toml:"sip"`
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

	return cfg, nil
}
