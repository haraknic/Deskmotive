//go:build !windows && !linux

package capture

// Displays is not available on this platform.
func Displays() ([]Display, error) { return nil, ErrUnsupported }

func openBackend(Display) (Capturer, error) { return nil, ErrUnsupported }

// CursorPosition is not available on this platform.
func CursorPosition() (Cursor, error) { return Cursor{}, ErrUnsupported }
