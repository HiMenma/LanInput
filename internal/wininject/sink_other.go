//go:build !windows

package wininject

// unsupportedSink stands in on non-Windows platforms so the state machine and
// its tests can compile everywhere; actual injection is unavailable.
type unsupportedSink struct{}

func newPlatformSink(cfg Config) sink { return unsupportedSink{} }

func (unsupportedSink) key(uint16, bool, bool) error     { return ErrUnsupported }
func (unsupportedSink) scanKey(uint16, bool, bool) error { return ErrUnsupported }
func (unsupportedSink) scanKeys([]scanInput) error       { return ErrUnsupported }
func (unsupportedSink) unicodeKeys([]uint16) error       { return ErrUnsupported }
func (unsupportedSink) numLockOn() bool                  { return true }
func (unsupportedSink) mouseMove(int32, int32) error     { return ErrUnsupported }
func (unsupportedSink) mouseMoveAbs(int32, int32) error  { return ErrUnsupported }
func (unsupportedSink) mouseButton(uint16, bool) error   { return ErrUnsupported }
func (unsupportedSink) scroll(int32, int32) error        { return ErrUnsupported }
func (unsupportedSink) tick()                            {}
