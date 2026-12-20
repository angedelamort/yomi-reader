// Package input reads reMarkable buttons and touch via evdev.
package input

import "context"

// Kind classifies an input event.
type Kind int

const (
	KeyLeft Kind = iota
	KeyRight
	KeyHome
	Tap      // Touch / stylus tap with X,Y in screen coordinates
	Confirm  // Explicit open/select (host stub "o"/Enter; optional future chord)
	KeyPower // Power button released; return control to the stock interface
)

// Event is a normalized tablet input.
type Event struct {
	Kind Kind
	X, Y int // for Tap; screen pixels
}

// Device streams normalized events until Close or ctx cancel.
type Device interface {
	Events(ctx context.Context) <-chan Event
	Close() error
}
