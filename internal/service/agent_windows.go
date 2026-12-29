//go:build windows

package service

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"reflect"
	"sync"
	"time"

	"github.com/Microsoft/go-winio"
	"golang.org/x/sys/windows"

	"laninput/internal/clipboard"
	"laninput/internal/logging"
	"laninput/internal/protocol"
	"laninput/internal/wininject"
)

// RunAgent is the session-side helper started by the service inside the active
// console session. It connects to the service's agent pipe, authenticates with
// the per-launch token and injects frames on the active input desktop.
func RunAgent(pipeName, token, logPath string, metaAsCtrl bool) error {
	var log *logging.Logger
	if logPath != "" {
		l, err := logging.New(logPath, nil)
		if err != nil {
			return fmt.Errorf("open agent log: %w", err)
		}
		log = l
		defer log.Close()
	} else {
		log = logging.NewMemory(nil)
	}
	var sid uint32
	if err := windows.ProcessIdToSessionId(windows.GetCurrentProcessId(), &sid); err != nil {
		log.Warnf("ProcessIdToSessionId: %v", err)
	}
	log.Infof("agent starting: pid=%d session=%d", os.Getpid(), sid)

	inj, err := wininject.New(wininject.Config{MetaAsCtrl: metaAsCtrl, Logf: log.Infof})
	if err != nil {
		return err
	}
	defer inj.Close()

	// The service creates the pipe listener before launching the agent; retry
	// briefly in case the launch wins the race.
	var conn interface {
		Read([]byte) (int, error)
		Write([]byte) (int, error)
		SetWriteDeadline(time.Time) error
		Close() error
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		timeout := 2 * time.Second
		c, dialErr := winio.DialPipe(pipeName, &timeout)
		if dialErr == nil {
			conn = c
			break
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("connect agent pipe %s: %w", pipeName, dialErr)
		}
		time.Sleep(100 * time.Millisecond)
	}
	defer conn.Close()

	// Clipboard polling runs on its own goroutine alongside topology updates,
	// so every write to the pipe must hold writeMu and carry a write deadline
	// (otherwise two concurrent frames can interleave on a full pipe buffer).
	var writeMu sync.Mutex
	writeFrame := func(typ protocol.FrameType, payload []byte) error {
		writeMu.Lock()
		defer writeMu.Unlock()
		_ = conn.SetWriteDeadline(time.Now().Add(2 * time.Second))
		return protocol.WriteFrame(conn, typ, payload)
	}

	initPayload, err := json.Marshal(AgentInit{
		Token:     token,
		SessionID: sid,
		PID:       uint32(os.Getpid()),
	})
	if err != nil {
		return err
	}
	if err := writeFrame(FrameAgentInit, initPayload); err != nil {
		return fmt.Errorf("send agent init: %w", err)
	}
	log.Infof("agent authenticated with service")

	// Periodically report the display layout from the injector's worker thread
	// after switching that thread onto the current input desktop. A helper
	// launched on winsta0\Winlogon would otherwise enumerate an empty or stale
	// monitor list once and never report again after the user logs in.
	agentCtx, agentCancel := context.WithCancel(context.Background())
	defer agentCancel()
	go func() {
		var last protocol.DisplayTopology
		hasLast := false
		ticker := time.NewTicker(2 * time.Second)
		defer ticker.Stop()
		for {
			if topo, err := inj.DesktopTopology(); err == nil && len(topo.Displays) > 0 && topo.Validate() == nil {
				if !hasLast || !reflect.DeepEqual(last, topo) {
					if payload, err := json.Marshal(topo); err == nil {
						if err := writeFrame(protocol.FrameDisplayTopology, payload); err == nil {
							last = topo
							hasLast = true
							log.Infof("agent: reported %d display(s)", len(topo.Displays))
						}
					}
				}
			}
			select {
			case <-agentCtx.Done():
				return
			case <-ticker.C:
			}
		}
	}()

	var lastWarn time.Time
	warn := func(format string, args ...any) {
		if time.Since(lastWarn) < 3*time.Second {
			return
		}
		lastWarn = time.Now()
		log.Warnf(format, args...)
	}

	// The agent owns the interactive clipboard: local changes are pushed to
	// the service and remote text is written locally. Syncer suppresses echoes.
	clipSyncer := clipboard.NewSyncer(clipboard.New(), func(text string) error {
		payload, err := (protocol.Clipboard{Text: text}).Encode()
		if err != nil {
			return err
		}
		return writeFrame(protocol.FrameClipboard, payload)
	}, warn)
	clipCtx, clipCancel := context.WithCancel(context.Background())
	defer clipCancel()
	go clipSyncer.Run(clipCtx, clipboard.DefaultPollInterval)

	for {
		typ, payload, err := protocol.ReadFrame(conn)
		if err != nil {
			// The service closed the pipe (session change, stop, or replacement);
			// defer inj.Close releases every held key and button.
			log.Infof("agent pipe closed: %v", err)
			return nil
		}
		switch typ {
		case protocol.FrameControl:
			var c protocol.Control
			if err := json.Unmarshal(payload, &c); err != nil {
				warn("agent: invalid control frame: %v", err)
				continue
			}
			if err := inj.SetActive(c.Active); err != nil {
				warn("agent: set active %v: %v", c.Active, err)
			}
		case protocol.FrameInput:
			ev, err := protocol.DecodeInputEvent(payload)
			if err != nil {
				warn("agent: invalid input frame: %v", err)
				continue
			}
			if err := inj.Inject(ev); err != nil {
				warn("agent: inject failed: %v", err)
			}
		case protocol.FrameIPCRelease:
			if err := inj.ReleaseAll(); err != nil {
				warn("agent: release failed: %v", err)
			}
		case protocol.FrameClipboard:
			msg, err := protocol.DecodeClipboard(payload)
			if err != nil {
				warn("agent: invalid clipboard frame: %v", err)
				continue
			}
			if err := clipSyncer.HandleRemote(msg.Text); err != nil {
				warn("agent: apply clipboard: %v", err)
			}
		default:
			// Unknown frames are ignored for forward compatibility.
		}
	}
}
