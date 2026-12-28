// Package discovery advertises and browses LanInput instances with mDNS/DNS-SD.
package discovery

import (
	"context"
	"fmt"
	"net"
	"strconv"
	"strings"
	"sync"

	"github.com/grandcat/zeroconf"

	"laninput/internal/logging"
	"laninput/internal/protocol"
)

// Device is a receiver or sender discovered on the local network.
type Device struct {
	Name        string `json:"name"`
	DeviceID    string `json:"deviceId"`
	Fingerprint string `json:"fingerprint"`
	Role        string `json:"role"`
	Endpoint    string `json:"endpoint"` // host:port
	HostName    string `json:"hostName,omitempty"`
	LastSeen    string `json:"lastSeen,omitempty"`
}

// Options configures Service.
type Options struct {
	Instance    string
	DeviceID    string
	Fingerprint string
	Role        string
	Port        int
	OnFound     func(Device)
	Log         *logging.Logger
}

// Service owns one mDNS registration and one continuous browse.
type Service struct {
	opts   Options
	log    *logging.Logger
	cancel context.CancelFunc
	server *zeroconf.Server
	wg     sync.WaitGroup
}

// ParseTXT converts DNS-SD TXT strings ("k=v") into a map.
func ParseTXT(text []string) map[string]string {
	out := make(map[string]string, len(text))
	for _, kv := range text {
		k, v, ok := strings.Cut(kv, "=")
		if !ok {
			continue
		}
		k = strings.ToLower(strings.TrimSpace(k))
		if k == "" {
			continue
		}
		out[k] = v
	}
	return out
}

// DeviceFromEntry converts a zeroconf entry into a Device. It returns false if
// the entry is not a valid LanInput service or has no usable address.
func DeviceFromEntry(entry *zeroconf.ServiceEntry) (Device, bool) {
	if entry == nil || entry.Port <= 0 {
		return Device{}, false
	}
	txt := ParseTXT(entry.Text)
	deviceID := txt["id"]
	fp := txt["fp"]
	if deviceID == "" {
		return Device{}, false
	}
	// Ignore unknown protocol versions (an absent version is treated as 1).
	if v := txt["ver"]; v != "" && v != "1" {
		return Device{}, false
	}
	role := txt["role"]
	if role == "" {
		role = protocol.RoleReceiver
	}
	name := strings.TrimSpace(txt["name"])
	if name == "" {
		name = entry.Instance
	}
	if name == "" {
		name = "LanInput device"
	}
	var host string
	if len(entry.AddrIPv4) > 0 {
		host = entry.AddrIPv4[0].String()
	} else if len(entry.AddrIPv6) > 0 {
		host = entry.AddrIPv6[0].String()
	}
	if host == "" {
		return Device{}, false
	}
	return Device{
		Name:        name,
		DeviceID:    deviceID,
		Fingerprint: strings.ToLower(fp),
		Role:        role,
		Endpoint:    net.JoinHostPort(host, strconv.Itoa(entry.Port)),
		HostName:    entry.HostName,
	}, true
}

// Start registers this device and starts browsing best-effort. Registration
// failures are logged and do not prevent browsing; callers can keep using
// manual endpoints when mDNS is blocked by the network or firewall.
func Start(parent context.Context, opts Options) *Service {
	log := opts.Log
	if log == nil {
		log = logging.NewMemory(nil)
	}
	if parent == nil {
		parent = context.Background()
	}
	ctx, cancel := context.WithCancel(parent)
	s := &Service{opts: opts, log: log, cancel: cancel}

	txt := []string{
		"id=" + opts.DeviceID,
		"fp=" + opts.Fingerprint,
		"name=" + opts.Instance,
		"role=" + opts.Role,
		"ver=1",
	}
	if opts.Instance != "" && opts.Port > 0 {
		srv, err := zeroconf.Register(opts.Instance, protocol.ServiceType, protocol.Domain, opts.Port, txt, nil)
		if err != nil {
			log.Warnf("mDNS registration failed: %v (manual add still works)", err)
		} else {
			s.server = srv
			log.Infof("mDNS registered %q as %s on port %d", opts.Instance, protocol.ServiceType, opts.Port)
		}
	}

	resolver, err := zeroconf.NewResolver(nil)
	if err != nil {
		log.Warnf("mDNS resolver unavailable: %v", err)
		return s
	}
	entries := make(chan *zeroconf.ServiceEntry, 32)
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		for entry := range entries {
			if ctx.Err() != nil {
				return
			}
			dev, ok := DeviceFromEntry(entry)
			if !ok {
				continue
			}
			if dev.DeviceID == opts.DeviceID {
				continue // ourselves
			}
			if opts.OnFound != nil {
				opts.OnFound(dev)
			}
		}
	}()
	go func() {
		if err := resolver.Browse(ctx, protocol.ServiceType, protocol.Domain, entries); err != nil && ctx.Err() == nil {
			log.Warnf("mDNS browse failed: %v", err)
		}
	}()
	log.Infof("mDNS browsing for %s.%s", protocol.ServiceType, protocol.Domain)
	return s
}

// Stop unregisters the service and stops browsing.
func (s *Service) Stop() {
	if s == nil {
		return
	}
	if s.cancel != nil {
		s.cancel()
	}
	if s.server != nil {
		s.server.Shutdown()
	}
	s.wg.Wait()
	if s.log != nil {
		s.log.Infof("mDNS discovery stopped")
	}
}

// String implements fmt.Stringer for debug logs.
func (d Device) String() string {
	return fmt.Sprintf("%s (%s) at %s", d.Name, d.DeviceID, d.Endpoint)
}
