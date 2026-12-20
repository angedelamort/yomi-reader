package input

import (
	"context"
	"encoding/binary"
	"fmt"
	"os"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

// WatchButtons observes long Home presses and Power releases independently
// of the reader, without grabbing the keys from the stock interface.
func WatchButtons(ctx context.Context, hold time.Duration, button func(Kind)) error {
	devices, err := listInputDevices()
	if err != nil {
		return err
	}
	var path string
	for name, device := range devices {
		if strings.Contains(strings.ToLower(name), "gpio-keys") {
			path = device
			break
		}
	}
	if path == "" {
		return fmt.Errorf("gpio-keys input device not found")
	}
	f, err := os.OpenFile(path, os.O_RDONLY|unix.O_NONBLOCK, 0)
	if err != nil {
		return err
	}
	defer f.Close()
	stop := context.AfterFunc(ctx, func() { _ = f.Close() })
	defer stop()
	var pressedAt time.Duration
	var pressed bool
	for {
		var event inputEvent32
		if err := binary.Read(f, binary.LittleEndian, &event); err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return err
		}
		if event.Type != evKey {
			continue
		}
		if event.Code == keyPower && event.Value == 0 {
			button(KeyPower)
			continue
		}
		if event.Code != keyHome {
			continue
		}
		at := time.Duration(event.Sec)*time.Second + time.Duration(event.Usec)*time.Microsecond
		switch event.Value {
		case 1:
			pressedAt, pressed = at, true
		case 0:
			if pressed && at-pressedAt >= hold {
				button(KeyHome)
			}
			pressed = false
		}
	}
}
