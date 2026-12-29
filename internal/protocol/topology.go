package protocol

import (
	"fmt"
	"math"
)

// MaxDisplays bounds the number of displays a peer may report in one
// DisplayTopology message.
const MaxDisplays = 16

// Display describes one monitor in global desktop coordinates. X/Y are the
// top-left corner and Width/Height the size in the coordinate space used by
// pointer events on that peer (points on macOS, pixels on Windows).
type Display struct {
	ID      string  `json:"id,omitempty"`
	X       int     `json:"x"`
	Y       int     `json:"y"`
	Width   int     `json:"width"`
	Height  int     `json:"height"`
	Scale   float64 `json:"scale,omitempty"` // backing scale factor; 0 means 1
	Primary bool    `json:"primary,omitempty"`
}

// Right returns the exclusive right edge of the display.
func (d Display) Right() int { return d.X + d.Width }

// Bottom returns the exclusive bottom edge of the display.
func (d Display) Bottom() int { return d.Y + d.Height }

// Validate checks that the display geometry is usable for coordinate mapping.
func (d Display) Validate() error {
	if len(d.ID) > 64 {
		return fmt.Errorf("protocol: display id too long (%d bytes)", len(d.ID))
	}
	if d.Width <= 0 || d.Height <= 0 {
		return fmt.Errorf("protocol: display size must be positive (%dx%d)", d.Width, d.Height)
	}
	if d.Width > 65535 || d.Height > 65535 {
		return fmt.Errorf("protocol: display size out of range (%dx%d)", d.Width, d.Height)
	}
	const maxCoord = 1 << 20
	if d.X < -maxCoord || d.X > maxCoord || d.Y < -maxCoord || d.Y > maxCoord {
		return fmt.Errorf("protocol: display origin out of range (%d,%d)", d.X, d.Y)
	}
	if math.IsNaN(d.Scale) || math.IsInf(d.Scale, 0) || d.Scale < 0 || d.Scale > 16 {
		return fmt.Errorf("protocol: invalid display scale %v", d.Scale)
	}
	return nil
}

// DisplayTopology is the screen layout a peer reports for multi-display
// coordinate mapping and edge switching. Displays are expressed in global
// desktop coordinates, the same coordinate space as pointer positions.
type DisplayTopology struct {
	Displays []Display `json:"displays"`
}

// Validate checks every display in the topology. An empty topology is valid
// and means the peer has not reported any layout information.
func (t DisplayTopology) Validate() error {
	if len(t.Displays) > MaxDisplays {
		return fmt.Errorf("protocol: too many displays (%d, max %d)", len(t.Displays), MaxDisplays)
	}
	for i, d := range t.Displays {
		if err := d.Validate(); err != nil {
			return fmt.Errorf("display %d: %w", i, err)
		}
	}
	return nil
}

// Clone returns a deep copy of the topology.
func (t DisplayTopology) Clone() DisplayTopology {
	return DisplayTopology{Displays: append([]Display(nil), t.Displays...)}
}
