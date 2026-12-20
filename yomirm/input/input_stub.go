//go:build !linux

package input

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"strings"
)

// Open returns a keyboard-driven stub: type l/r/h/q on stdin (host testing).
// "s" taps the Settings bar; "t <text>" commits keyboard text when editing.
func Open(screenW, screenH int) (Device, error) {
	return &stubDevice{out: make(chan Event, 8), w: screenW, h: screenH}, nil
}

type stubDevice struct {
	out    chan Event
	cancel context.CancelFunc
	w, h   int
}

func (d *stubDevice) Events(ctx context.Context) <-chan Event {
	runCtx, cancel := context.WithCancel(ctx)
	d.cancel = cancel
	go func() {
		defer close(d.out)
		sc := bufio.NewScanner(os.Stdin)
		for sc.Scan() {
			select {
			case <-runCtx.Done():
				return
			default:
			}
			raw := strings.TrimSpace(sc.Text())
			line := strings.ToLower(raw)
			var e Event
			switch {
			case line == "l" || line == "left" || line == "p" || line == "prev":
				e = Event{Kind: KeyLeft}
			case line == "r" || line == "right" || line == "n" || line == "next":
				e = Event{Kind: KeyRight}
			case line == "h" || line == "home" || line == "b" || line == "back":
				e = Event{Kind: KeyHome}
			case line == "power":
				e = Event{Kind: KeyPower}
			case line == "o" || line == "enter" || line == "ok" || line == "":
				e = Event{Kind: Confirm}
			case line == "s" || line == "settings":
				e = Event{Kind: Tap, X: d.w - 130, Y: 70}
			case strings.HasPrefix(line, "tap "):
				e.Kind = Tap
				if n, _ := fmt.Sscanf(line, "tap %d %d", &e.X, &e.Y); n != 2 {
					continue
				}
			case strings.HasPrefix(line, "t "):
				// Host helper: not a real tap — Confirm after caller pasted via env is awkward;
				// treat as Confirm so Save/Done can be tested with o/enter.
				e = Event{Kind: Confirm}
				_ = raw
			case line == "q" || line == "quit":
				cancel()
				return
			default:
				continue
			}
			select {
			case d.out <- e:
			case <-runCtx.Done():
				return
			}
		}
	}()
	return d.out
}

func (d *stubDevice) Close() error {
	if d.cancel != nil {
		d.cancel()
	}
	return nil
}
