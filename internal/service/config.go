// Package service holds the plumbing shared by the Windows service, its
// session agent, the admin control client and the interactive test mode.
package service

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"laninput/internal/protocol"
)

// Windows named pipes used by the service. The SDDL grants full access to
// LocalSystem and the Builtin Administrators group only, and protects the
// objects from remote access.
const (
	AgentPipeName   = `\\.\pipe\laninput-agent`
	ControlPipeName = `\\.\pipe\laninput-control`
	PipeSDDL        = "D:P(A;;GA;;;SY)(A;;GA;;;BA)"
)

// FrameAgentInit is the first frame an agent writes on the agent pipe. It
// authenticates the helper to the service with the per-launch random token.
const FrameAgentInit = protocol.FrameType(0x31)

// AgentInit is the first message on the agent pipe.
type AgentInit struct {
	Token     string `json:"token"`
	SessionID uint32 `json:"sessionId"`
	PID       uint32 `json:"pid"`
	Desktop   string `json:"desktop,omitempty"`
}

// ErrNoAgent is returned when input is sent while no session agent is
// connected (for example between logon and helper startup).
var ErrNoAgent = errors.New("service: no session agent connected")

// Config is the receiver configuration for the Windows service. It can be
// overridden by config.json in the data directory.
type Config struct {
	Host          string `json:"host"`
	Port          int    `json:"port"`
	AllowPairing  bool   `json:"allowPairing"`
	MetaAsCtrl    bool   `json:"metaAsCtrl"`
	HeartbeatMS   int    `json:"heartbeatMs"`
	AcceptOnStart bool   `json:"acceptOnStart"`
	DeviceName    string `json:"deviceName,omitempty"`
}

// DefaultConfig returns the built-in service defaults.
func DefaultConfig(dataDir string) Config {
	return Config{
		Host:          "0.0.0.0",
		Port:          protocol.DefaultPort,
		AllowPairing:  true,
		MetaAsCtrl:    true,
		HeartbeatMS:   2000,
		AcceptOnStart: true,
	}
}

// LoadConfig starts from defaultConfig, overlays config.json when present and
// validates the result. A missing file is not an error.
func LoadConfig(dataDir string) (Config, error) {
	cfg := DefaultConfig(dataDir)
	path := filepath.Join(dataDir, "config.json")
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return validateConfig(cfg)
		}
		return cfg, err
	}
	if err := json.Unmarshal(data, &cfg); err != nil {
		return cfg, fmt.Errorf("parse %s: %w", path, err)
	}
	return validateConfig(cfg)
}

func validateConfig(cfg Config) (Config, error) {
	if cfg.Port < 1 || cfg.Port > 65535 {
		return cfg, fmt.Errorf("config: port %d out of range", cfg.Port)
	}
	if cfg.HeartbeatMS < 500 || cfg.HeartbeatMS > 30000 {
		return cfg, fmt.Errorf("config: heartbeatMs %d out of range (500..30000)", cfg.HeartbeatMS)
	}
	if cfg.Host == "" {
		cfg.Host = "0.0.0.0"
	}
	return cfg, nil
}
