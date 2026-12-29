// Package service holds the plumbing shared by the Windows service, its
// session agent, the admin control client and the interactive test mode.
package service

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"laninput/internal/protocol"
)

// Windows named pipes used by the service. go-winio creates every pipe with
// FILE_PIPE_REJECT_REMOTE_CLIENTS, so remote (SMB) clients are rejected by the
// kernel. PipeSDDL grants full access to LocalSystem and the Builtin
// Administrators group only and is used for the agent and admin control
// pipes. The pairing and companion pipes use a per-user DACL built by
// PairingPipeSDDL / CompanionPipeSDDL.
const (
	AgentPipeName     = `\\.\pipe\laninput-agent`
	ControlPipeName   = `\\.\pipe\laninput-control`
	PairingPipeName   = `\\.\pipe\laninput-pairing`
	CompanionPipeName = `\\.\pipe\laninput-companion`
	PipeSDDL          = "D:P(A;;GA;;;SY)(A;;GA;;;BA)"
)

// PairingPipeSDDL returns the protected DACL for the local pairing pipe:
// full access for LocalSystem and generic read/write (no WRITE_DAC or
// WRITE_OWNER) for userSID. userSID must be the SID of the user logged on to
// the active console session (see sessionUserSID); validating it here prevents
// SDDL injection. Administrators, Everyone, Authenticated Users and
// Interactive Users are deliberately not granted access.
func PairingPipeSDDL(userSID string) (string, error) {
	return perUserPipeSDDL(userSID)
}

// CompanionPipeSDDL returns the protected DACL for the tray companion's local
// control pipe. It matches PairingPipeSDDL: full access for LocalSystem and
// read/write for the active console user only. The companion pipe exposes
// status, pairing approval and the user-facing pause/resume and allow-pairing
// switches; it never grants access to the admin control pipe, the session
// agent pipe or raw input injection.
func CompanionPipeSDDL(userSID string) (string, error) {
	return perUserPipeSDDL(userSID)
}

func perUserPipeSDDL(userSID string) (string, error) {
	if !validUserSID(userSID) {
		return "", fmt.Errorf("service: invalid user SID %q", userSID)
	}
	return "D:P(A;;GA;;;SY)(A;;GRGW;;;" + userSID + ")", nil
}

// validUserSID reports whether sid is a revision-1 SID string such as
// S-1-5-21-3623811015-3361044348-30300820-1013.
func validUserSID(sid string) bool {
	if len(sid) < 4 || len(sid) > 184 || !strings.HasPrefix(sid, "S-1-") {
		return false
	}
	parts := strings.Split(sid, "-")
	if len(parts) < 4 || parts[0] != "S" || parts[1] != "1" {
		return false
	}
	for _, part := range parts[2:] {
		if part == "" {
			return false
		}
		for i := 0; i < len(part); i++ {
			if part[i] < '0' || part[i] > '9' {
				return false
			}
		}
	}
	return true
}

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
