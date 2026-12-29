package sender

import (
	"testing"
	"time"
)

func TestHeartbeatReadTimeout(t *testing.T) {
	cases := []struct {
		heartbeatMS int
		want        time.Duration
	}{
		{0, 8 * time.Second},
		{2000, 8 * time.Second},
		{2666, 8 * time.Second},
		{3000, 9 * time.Second},
		{9000, 27 * time.Second},
		{30000, 90 * time.Second},
	}
	for _, tc := range cases {
		if got := heartbeatReadTimeout(tc.heartbeatMS); got != tc.want {
			t.Errorf("heartbeatReadTimeout(%d) = %v, want %v", tc.heartbeatMS, got, tc.want)
		}
	}
}
