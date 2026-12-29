//go:build !windows && (!darwin || !cgo)

package clipboard

type unsupportedBackend struct{}

// New returns a backend whose operations report ErrUnsupported.
func New() Backend { return unsupportedBackend{} }

func (unsupportedBackend) ReadText() (string, error) { return "", ErrUnsupported }
func (unsupportedBackend) WriteText(string) error    { return ErrUnsupported }
