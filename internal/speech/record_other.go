//go:build (!darwin && !windows) || ios

package speech

import (
	"context"
	"errors"
)

// Supported reports whether this system's microphone can be recorded.
const Supported = false

func Allowed(context.Context) (bool, error) { return false, nil }

// A Recording is the microphone being recorded to a file.
type Recording struct{}

func Record(string) (*Recording, error) {
	return nil, errors.New("recording is not supported on this system")
}

func (*Recording) Level() float64 { return 0 }

func (*Recording) Stop() {}
