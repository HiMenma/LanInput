package receiver

import (
	"testing"
	"time"
)

func TestNewDerivesHeartbeatTimeoutFromInterval(t *testing.T) {
	cases := []struct {
		heartbeatMS int
		timeout     time.Duration
		want        time.Duration
	}{
		{0, 0, 12 * time.Second},
		{2000, 0, 12 * time.Second},
		{5000, 12 * time.Second, 15 * time.Second},
		{30000, 12 * time.Second, 90 * time.Second},
		{2000, 20 * time.Second, 20 * time.Second},
	}
	for _, tc := range cases {
		s := New(nil, nil, nil, Config{HeartbeatMS: tc.heartbeatMS, HeartbeatTimeout: tc.timeout}, nil)
		if s.cfg.HeartbeatTimeout != tc.want {
			t.Errorf("HeartbeatMS=%d HeartbeatTimeout=%v: effective timeout = %v, want %v",
				tc.heartbeatMS, tc.timeout, s.cfg.HeartbeatTimeout, tc.want)
		}
	}
}
