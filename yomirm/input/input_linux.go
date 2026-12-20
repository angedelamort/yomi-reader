//go:build linux

package input

import (
	"bufio"
	"context"
	"encoding/binary"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"unsafe"

	"golang.org/x/sys/unix"
)

const (
	evKey = 0x01
	evAbs = 0x03
	evSyn = 0x00

	keyHome  = 102
	keyLeft  = 105
	keyRight = 106
	keyPower = 116

	absMTPosX       = 0x35
	absMTPosY       = 0x36
	absMTTrackingID = 0x39
)

// linux input_event on 32-bit ARM: timeval is two int32.
type inputEvent32 struct {
	Sec   int32
	Usec  int32
	Type  uint16
	Code  uint16
	Value int32
}

type inputAbsinfo struct {
	Value      int32
	Minimum    int32
	Maximum    int32
	Fuzz       int32
	Flat       int32
	Resolution int32
}

type linuxDevice struct {
	files  []*os.File
	out    chan Event
	ctx    context.Context
	cancel context.CancelFunc
}

// Open discovers gpio-keys and cyttsp5_mt by name and starts reading.
func Open(screenW, screenH int) (Device, error) {
	byName, err := listInputDevices()
	if err != nil {
		return nil, err
	}
	var paths []string
	for name, path := range byName {
		n := strings.ToLower(name)
		if strings.Contains(n, "gpio-keys") || strings.Contains(n, "cyttsp5") {
			paths = append(paths, path)
		}
	}
	if len(paths) == 0 {
		return nil, fmt.Errorf("no gpio-keys / cyttsp5_mt input devices found")
	}

	d := &linuxDevice{out: make(chan Event, 32)}
	ctx, cancel := context.WithCancel(context.Background())
	d.ctx = ctx
	d.cancel = cancel

	for _, p := range paths {
		f, err := os.OpenFile(p, os.O_RDONLY|unix.O_NONBLOCK, 0)
		if err != nil {
			d.Close()
			return nil, err
		}
		d.files = append(d.files, f)
		touch := strings.Contains(strings.ToLower(p), "event") // refined below
		name := ""
		for n, path := range byName {
			if path == p {
				name = n
				break
			}
		}
		touch = strings.Contains(strings.ToLower(name), "cyttsp5")
		go d.readLoop(ctx, f, screenW, screenH, touch)
	}
	return d, nil
}

func (d *linuxDevice) Events(ctx context.Context) <-chan Event {
	ch := make(chan Event)
	go func() {
		defer close(ch)
		for {
			select {
			case <-ctx.Done():
				return
			case <-d.ctx.Done():
				return
			case e, ok := <-d.out:
				if !ok {
					return
				}
				select {
				case ch <- e:
				case <-ctx.Done():
					return
				case <-d.ctx.Done():
					return
				}
			}
		}
	}()
	return ch
}

func (d *linuxDevice) Close() error {
	if d.cancel != nil {
		d.cancel()
	}
	for _, f := range d.files {
		_ = f.Close()
	}
	d.files = nil
	return nil
}

func (d *linuxDevice) readLoop(ctx context.Context, f *os.File, screenW, screenH int, isTouch bool) {
	buf := make([]byte, int(unsafe.Sizeof(inputEvent32{})))
	var (
		x, y             int32
		trackingID       int32 = -1
		haveX, haveY     bool
		absMaxX, absMaxY int32 = 767, 1023 // rM1 cyttsp defaults (KOReader)
		mirrorXY               = isTouch   // rM1 finger: mirror both axes
	)
	if isTouch {
		if mx, ok := eviocgabs(f, absMTPosX); ok && mx > 0 {
			absMaxX = mx
		}
		if my, ok := eviocgabs(f, absMTPosY); ok && my > 0 {
			absMaxY = my
		}
	}

	for {
		select {
		case <-ctx.Done():
			return
		default:
		}
		_, err := f.Read(buf)
		if err != nil {
			if ctx.Err() == nil {
				log.Printf("input device %s: %v", f.Name(), err)
				d.cancel()
			}
			return
		}
		ev := inputEvent32{
			Sec:   int32(binary.LittleEndian.Uint32(buf[0:4])),
			Usec:  int32(binary.LittleEndian.Uint32(buf[4:8])),
			Type:  binary.LittleEndian.Uint16(buf[8:10]),
			Code:  binary.LittleEndian.Uint16(buf[10:12]),
			Value: int32(binary.LittleEndian.Uint32(buf[12:16])),
		}
		switch ev.Type {
		case evKey:
			if ev.Code == keyPower && ev.Value == 0 {
				// Wait for release before handing back to xochitl, so the
				// stock interface doesn't inherit half of a power press.
				select {
				case d.out <- Event{Kind: KeyPower}:
				case <-ctx.Done():
				}
				continue
			}
			if ev.Value != 1 { // press only
				continue
			}
			var kind Kind
			switch ev.Code {
			case keyLeft:
				kind = KeyLeft
			case keyRight:
				kind = KeyRight
			case keyHome:
				kind = KeyHome
			default:
				continue
			}
			select {
			case d.out <- Event{Kind: kind}:
			default:
			}
		case evAbs:
			if !isTouch {
				continue
			}
			switch ev.Code {
			case absMTTrackingID:
				trackingID = ev.Value
				if trackingID == -1 && haveX && haveY {
					sx, sy := mapTouch(x, y, absMaxX, absMaxY, screenW, screenH, mirrorXY)
					select {
					case d.out <- Event{Kind: Tap, X: sx, Y: sy}:
					default:
					}
					haveX, haveY = false, false
				}
			case absMTPosX:
				x = ev.Value
				haveX = true
			case absMTPosY:
				y = ev.Value
				haveY = true
			}
		case evSyn:
			// handled on tracking id lift
		}
	}
}

// mapTouch converts raw cyttsp coords to framebuffer pixels.
// rM1: digitizer is ~767×1023 and both axes are mirrored (KOReader Remarkable1).
func mapTouch(x, y, maxX, maxY int32, screenW, screenH int, mirror bool) (int, int) {
	if maxX <= 0 {
		maxX = 767
	}
	if maxY <= 0 {
		maxY = 1023
	}
	rx, ry := x, y
	if mirror {
		rx = maxX - x
		ry = maxY - y
	}
	sx := int(rx) * screenW / int(maxX)
	sy := int(ry) * screenH / int(maxY)
	if sx < 0 {
		sx = 0
	}
	if sy < 0 {
		sy = 0
	}
	if sx >= screenW {
		sx = screenW - 1
	}
	if sy >= screenH {
		sy = screenH - 1
	}
	return sx, sy
}

func eviocgabs(f *os.File, axis uint) (max int32, ok bool) {
	var info inputAbsinfo
	ioc := eviocgabsReq(uint32(axis))
	_, _, errno := unix.Syscall(unix.SYS_IOCTL, f.Fd(), ioc, uintptr(unsafe.Pointer(&info)))
	if errno != 0 {
		return 0, false
	}
	return info.Maximum, true
}

func eviocgabsReq(axis uint32) uintptr {
	const (
		iocNRBits    = 8
		iocTypeBits  = 8
		iocSizeBits  = 14
		iocNRShift   = 0
		iocTypeShift = iocNRShift + iocNRBits
		iocSizeShift = iocTypeShift + iocTypeBits
		iocDirShift  = iocSizeShift + iocSizeBits
		iocRead      = 2
	)
	size := uint32(unsafe.Sizeof(inputAbsinfo{}))
	return uintptr(iocRead<<iocDirShift | size<<iocSizeShift | uint32('E')<<iocTypeShift | (0x40+axis)<<iocNRShift)
}

func listInputDevices() (map[string]string, error) {
	f, err := os.Open("/proc/bus/input/devices")
	if err != nil {
		return nil, err
	}
	defer f.Close()

	out := map[string]string{}
	var name, handlers string
	sc := bufio.NewScanner(f)
	flush := func() {
		if name == "" || handlers == "" {
			name, handlers = "", ""
			return
		}
		for _, h := range strings.Fields(handlers) {
			if strings.HasPrefix(h, "event") {
				out[name] = filepath.Join("/dev/input", h)
				break
			}
		}
		name, handlers = "", ""
	}
	for sc.Scan() {
		line := sc.Text()
		if line == "" {
			flush()
			continue
		}
		if strings.HasPrefix(line, "N: Name=") {
			name = strings.Trim(strings.TrimPrefix(line, "N: Name="), `"`)
		}
		if strings.HasPrefix(line, "H: Handlers=") {
			handlers = strings.TrimPrefix(line, "H: Handlers=")
		}
	}
	flush()
	return out, sc.Err()
}
