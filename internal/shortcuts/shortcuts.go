// Package shortcuts parses, validates and persists the macOS sender's global
// hotkeys (toggle control and optional emergency release).
package shortcuts

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"laninput/internal/protocol"
)

const (
	DefaultToggle  = "Ctrl+Alt+Space"
	DefaultRelease = "Ctrl+Alt+Escape"
)

// Config holds the configured accelerators. Release may be "" to disable the
// global release shortcut; Toggle is always required.
type Config struct {
	Toggle  string `json:"toggle"`
	Release string `json:"release"`
}

// Chord is a parsed keyboard accelerator with its canonical accelerator string.
type Chord struct {
	Ctrl  bool
	Alt   bool
	Shift bool
	Cmd   bool
	Key   string // canonical token, e.g. "Space", "Escape", "A", "F5"
	Code  protocol.Key
}

// String formats the chord in canonical accelerator order (Ctrl+Shift+Alt+Cmd+Key)
// accepted by mygo.GlobalShortcut.
func (c Chord) String() string {
	parts := make([]string, 0, 5)
	if c.Ctrl {
		parts = append(parts, "Ctrl")
	}
	if c.Shift {
		parts = append(parts, "Shift")
	}
	if c.Alt {
		parts = append(parts, "Alt")
	}
	if c.Cmd {
		parts = append(parts, "Cmd")
	}
	parts = append(parts, c.Key)
	return strings.Join(parts, "+")
}

// Mods returns the protocol modifier mask for matching captured events.
func (c Chord) Mods() protocol.Mods {
	var m protocol.Mods
	if c.Shift {
		m |= protocol.ModShift
	}
	if c.Ctrl {
		m |= protocol.ModCtrl
	}
	if c.Alt {
		m |= protocol.ModAlt
	}
	if c.Cmd {
		m |= protocol.ModMeta
	}
	return m
}

// Matches reports whether a captured key-down event presses exactly this chord.
// Non-primary modifier flags (CapsLock, Fn, Numpad) are ignored.
func (c Chord) Matches(ev protocol.InputEvent) bool {
	if c.Key == "" || ev.Kind != protocol.KindKeyDown {
		return false
	}
	const primary = protocol.ModShift | protocol.ModCtrl | protocol.ModAlt | protocol.ModMeta
	return ev.Mods&primary == c.Mods() && protocol.Key(ev.Code) == c.Code
}

var keyTokens = map[string]string{
	"space": "Space", "enter": "Enter", "return": "Enter", "tab": "Tab",
	"escape": "Escape", "esc": "Escape", "backspace": "Backspace",
	"delete": "Delete", "del": "Delete", "insert": "Insert", "ins": "Insert",
	"home": "Home", "end": "End", "pageup": "PageUp", "pagedown": "PageDown",
	"up": "Up", "down": "Down", "left": "Left", "right": "Right",
	"-": "-", "minus": "-", "=": "=", "equal": "=", "equals": "=",
	"[": "[", "bracketleft": "[", "]": "]", "bracketright": "]",
	"\\": "\\", "backslash": "\\", ";": ";", "semicolon": ";",
	"'": "'", "quote": "'", "`": "`", "grave": "`", "backquote": "`",
	",": ",", "comma": ",", ".": ".", "period": ".", "/": "/", "slash": "/",
}

var keyCodes = map[string]protocol.Key{
	"Space": protocol.KeySpace, "Enter": protocol.KeyReturn, "Tab": protocol.KeyTab,
	"Escape": protocol.KeyEscape, "Backspace": protocol.KeyBackspace,
	"Delete": protocol.KeyDelete, "Insert": protocol.KeyInsert,
	"Home": protocol.KeyHome, "End": protocol.KeyEnd,
	"PageUp": protocol.KeyPageUp, "PageDown": protocol.KeyPageDown,
	"Up": protocol.KeyUp, "Down": protocol.KeyDown,
	"Left": protocol.KeyLeft, "Right": protocol.KeyRight,
	"-": protocol.KeyMinus, "=": protocol.KeyEqual,
	"[": protocol.KeyLeftBracket, "]": protocol.KeyRightBracket,
	"\\": protocol.KeyBackslash, ";": protocol.KeySemicolon,
	"'": protocol.KeyQuote, "`": protocol.KeyGrave,
	",": protocol.KeyComma, ".": protocol.KeyPeriod, "/": protocol.KeySlash,
}

func init() {
	for i := 0; i < 26; i++ {
		keyCodes[string(rune('A'+i))] = protocol.KeyA + protocol.Key(i)
	}
	for i := 0; i < 10; i++ {
		keyCodes[string(rune('0'+i))] = protocol.Key0 + protocol.Key(i)
	}
	for i := 1; i <= 20; i++ {
		keyCodes[fmt.Sprintf("F%d", i)] = protocol.KeyF1 + protocol.Key(i-1)
	}
}

// Parse parses an accelerator such as "Ctrl+Alt+Space" or "Cmd+Shift+P".
func Parse(s string) (Chord, error) {
	var c Chord
	trimmed := strings.TrimSpace(s)
	if trimmed == "" {
		return c, errors.New("快捷键不能为空")
	}
	parts := strings.Split(trimmed, "+")
	if strings.HasSuffix(trimmed, "++") {
		parts = append(parts[:len(parts)-2], "+")
	} else if trimmed == "+" {
		parts = []string{"+"}
	}
	last := len(parts) - 1
	for i, raw := range parts {
		p := strings.ToLower(strings.TrimSpace(raw))
		if p == "" {
			return c, fmt.Errorf("快捷键格式无效：%s", s)
		}
		if i < last {
			switch p {
			case "ctrl", "control":
				c.Ctrl = true
			case "alt", "option":
				c.Alt = true
			case "shift":
				c.Shift = true
			case "cmd", "command", "meta", "super", "win":
				c.Cmd = true
			default:
				return c, fmt.Errorf("快捷键格式无效：%s", s)
			}
			continue
		}
		if p == "+" {
			// Carbon treats "+" as Shift+"=" (see mygo's hotkey backend).
			c.Shift = true
			p = "="
		}
		key := canonicalKey(p)
		if key == "" {
			return c, fmt.Errorf("快捷键格式无效：%s", s)
		}
		c.Key = key
		c.Code = keyCodes[key]
	}
	if !c.Ctrl && !c.Alt && !c.Shift && !c.Cmd {
		return Chord{}, errors.New("快捷键至少需要一个修饰键（Ctrl / Option / Shift / Command）")
	}
	return c, nil
}

func canonicalKey(lower string) string {
	if len(lower) == 1 && lower[0] >= 'a' && lower[0] <= 'z' {
		return strings.ToUpper(lower)
	}
	if len(lower) == 1 && lower[0] >= '0' && lower[0] <= '9' {
		return lower
	}
	if token, ok := keyTokens[lower]; ok {
		return token
	}
	if len(lower) >= 2 && lower[0] == 'f' {
		n := 0
		for _, r := range lower[1:] {
			if r < '0' || r > '9' {
				return ""
			}
			n = n*10 + int(r-'0')
		}
		if n >= 1 && n <= 20 && fmt.Sprintf("F%d", n) == strings.ToUpper(lower) {
			return fmt.Sprintf("F%d", n)
		}
	}
	return ""
}

// reserved lists macOS system chords that the app must not claim.
var reserved = map[string]bool{
	"Cmd+Space":       true, // Spotlight
	"Cmd+Shift+Space": true, // Spotlight Finder search
	"Alt+Cmd+Escape":  true, // Force Quit dialog
	"Cmd+Tab":         true, // App switcher
	"Ctrl+Cmd+Q":      true, // Lock screen
}

// Validate normalizes and checks a toggle + optional release pair.
func Validate(toggle, release string) (Config, error) {
	t, err := Parse(toggle)
	if err != nil {
		return Config{}, err
	}
	cfg := Config{Toggle: t.String()}
	if strings.TrimSpace(release) != "" {
		r, err := Parse(release)
		if err != nil {
			return Config{}, err
		}
		cfg.Release = r.String()
		if cfg.Release == cfg.Toggle {
			return Config{}, fmt.Errorf("切换热键与全局释放热键冲突：%s", cfg.Toggle)
		}
	}
	for _, acc := range []string{cfg.Toggle, cfg.Release} {
		if acc != "" && reserved[acc] {
			return Config{}, fmt.Errorf("快捷键与 macOS 系统快捷键冲突：%s", acc)
		}
	}
	return cfg, nil
}

// DefaultConfig returns the built-in hotkey defaults.
func DefaultConfig() Config {
	return Config{Toggle: DefaultToggle, Release: DefaultRelease}
}

// LoadFile reads and validates hotkey config from path. A missing file returns
// defaults without error; invalid file contents return an error.
func LoadFile(path string) (Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return DefaultConfig(), nil
		}
		return DefaultConfig(), err
	}
	var raw Config
	if err := json.Unmarshal(data, &raw); err != nil {
		return DefaultConfig(), err
	}
	cfg, err := Validate(raw.Toggle, raw.Release)
	if err != nil {
		return DefaultConfig(), err
	}
	return cfg, nil
}

// SaveFile atomically persists a validated hotkey config.
func SaveFile(path string, cfg Config) error {
	validated, err := Validate(cfg.Toggle, cfg.Release)
	if err != nil {
		return err
	}
	data, err := json.MarshalIndent(validated, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	tmp, err := os.CreateTemp(filepath.Dir(path), ".shortcuts-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmpName, path)
}
