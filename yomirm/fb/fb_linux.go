//go:build linux

package fb

import (
	"fmt"
	"image"
	"os"
	"unsafe"

	"golang.org/x/sys/unix"
)

// ioctl numbers / structs from i.MX framebuffer (libremarkable / RemarkableFramebuffer).
const (
	fbIOGetVscreenInfo = 0x4600
	fbIOGetFscreenInfo = 0x4602
	mxcfbSendUpdate    = 0x4048462e
	mxcfbWaitForUpdate = 0xc008462f
)

type fbBitfield struct {
	Offset, Length, MsbRight uint32
}

type fbVarScreenInfo struct {
	Xres, Yres                      uint32
	XresVirtual, YresVirtual        uint32
	Xoffset, Yoffset                uint32
	BitsPerPixel                    uint32
	Grayscale                       uint32
	Red, Green, Blue, Transp        fbBitfield
	Nonstd                          uint32
	Activate                        uint32
	Height, Width                   uint32
	AccelFlags                      uint32
	Pixclock                        uint32
	LeftMargin, RightMargin         uint32
	UpperMargin, LowerMargin        uint32
	HsyncLen, VsyncLen              uint32
	Sync, Vmode, Rotate, Colorspace uint32
	Reserved                        [4]uint32
}

type fbFixScreenInfo struct {
	ID           [16]byte
	SmemStart    uint32
	SmemLen      uint32
	Type         uint32
	TypeAux      uint32
	Visual       uint32
	Xpanstep     uint16
	Ypanstep     uint16
	Ywrapstep    uint16
	LineLength   uint32
	MmioStart    uint32
	MmioLen      uint32
	Accel        uint32
	Capabilities uint16
	Reserved     [2]uint16
}

type mxcfbRect struct{ Top, Left, Width, Height uint32 }

type mxcfbAltBufferData struct {
	PhysAddr        uint32
	Width, Height   uint32
	AltUpdateRegion mxcfbRect
}

type mxcfbUpdateData struct {
	UpdateRegion  mxcfbRect
	WaveformMode  uint32
	UpdateMode    uint32
	UpdateMarker  uint32
	Temp          int32
	Flags         uint32
	DitherMode    int32
	QuantBit      int32
	AltBufferData mxcfbAltBufferData
}

type mxcfbUpdateMarkerData struct {
	UpdateMarker  uint32
	CollisionTest uint32
}

type linuxDevice struct {
	f          *os.File
	mem        []byte
	width      int
	height     int
	lineLength int
	marker     uint32
	pending    bool
}

// Open opens /dev/fb0 (or path) and mmaps the framebuffer.
func Open(path string) (Device, error) {
	if path == "" {
		path = "/dev/fb0"
	}
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		return nil, err
	}
	var vinfo fbVarScreenInfo
	var finfo fbFixScreenInfo
	if err := ioctl(f.Fd(), fbIOGetVscreenInfo, unsafe.Pointer(&vinfo)); err != nil {
		f.Close()
		return nil, fmt.Errorf("FBIOGET_VSCREENINFO: %w", err)
	}
	if err := ioctl(f.Fd(), fbIOGetFscreenInfo, unsafe.Pointer(&finfo)); err != nil {
		f.Close()
		return nil, fmt.Errorf("FBIOGET_FSCREENINFO: %w", err)
	}
	if vinfo.BitsPerPixel != 16 || vinfo.Xres == 0 || vinfo.Yres == 0 ||
		uint64(finfo.LineLength) < uint64(vinfo.Xres)*2 ||
		uint64(finfo.LineLength)*uint64(vinfo.Yres) > uint64(finfo.SmemLen) {
		f.Close()
		return nil, fmt.Errorf("unsupported framebuffer layout: %dx%d, %d bpp, stride %d",
			vinfo.Xres, vinfo.Yres, vinfo.BitsPerPixel, finfo.LineLength)
	}
	mem, err := unix.Mmap(int(f.Fd()), 0, int(finfo.SmemLen), unix.PROT_READ|unix.PROT_WRITE, unix.MAP_SHARED)
	if err != nil {
		f.Close()
		return nil, fmt.Errorf("mmap: %w", err)
	}
	d := &linuxDevice{
		f:          f,
		mem:        mem,
		width:      int(vinfo.Xres),
		height:     int(vinfo.Yres),
		lineLength: int(finfo.LineLength),
		// Keep our markers away from those of the just-stopped stock UI.
		marker: uint32(os.Getpid()) << 16,
	}
	return d, nil
}

func ioctl(fd uintptr, req uint, arg unsafe.Pointer) error {
	_, _, errno := unix.Syscall(unix.SYS_IOCTL, fd, uintptr(req), uintptr(arg))
	if errno != 0 {
		return errno
	}
	return nil
}

func (d *linuxDevice) Size() (int, int) { return d.width, d.height }

func (d *linuxDevice) Close() error {
	// Finish the outstanding e-ink refresh before releasing the display to
	// xochitl. Always release the mapping and descriptor even on ioctl errors.
	err := d.waitUpdate()
	if d.mem != nil {
		if e := unix.Munmap(d.mem); err == nil {
			err = e
		}
		d.mem = nil
	}
	if d.f != nil {
		if e := d.f.Close(); e != nil && err == nil {
			err = e
		}
		d.f = nil
	}
	return err
}

func (d *linuxDevice) DrawRGB565(pixels []byte, waveform uint32, full bool) error {
	return d.drawRegion(image.Rect(0, 0, d.width, d.height), pixels, waveform, full)
}

func (d *linuxDevice) DrawRegionRGB565(rect image.Rectangle, pixels []byte, waveform uint32) error {
	return d.drawRegion(rect, pixels, waveform, false)
}

func (d *linuxDevice) drawRegion(rect image.Rectangle, pixels []byte, waveform uint32, full bool) error {
	if rect.Empty() || !rect.In(image.Rect(0, 0, d.width, d.height)) {
		return fmt.Errorf("invalid framebuffer region: %v", rect)
	}
	need := rect.Dx() * rect.Dy() * 2
	if len(pixels) < need {
		return fmt.Errorf("pixel buffer too small: %d < %d", len(pixels), need)
	}
	// Keep only one refresh in flight, so the buffer isn't rewritten while
	// the previous update is still pending.
	if err := d.waitUpdate(); err != nil {
		return err
	}
	// Copy row-by-row — virtual width / line_length may be wider than xres (e.g. 1408).
	srcStride := rect.Dx() * 2
	for y := 0; y < rect.Dy(); y++ {
		dstOff := (rect.Min.Y+y)*d.lineLength + rect.Min.X*2
		srcOff := y * srcStride
		copy(d.mem[dstOff:dstOff+srcStride], pixels[srcOff:srcOff+srcStride])
	}
	return d.refresh(rect, waveform, full)
}

func (d *linuxDevice) DrawImage(img image.Image, waveform uint32, full bool) error {
	pixels, w, h := ImageToRGB565(img)
	if w != d.width || h != d.height {
		return fmt.Errorf("image size %dx%d != fb %dx%d", w, h, d.width, d.height)
	}
	return d.DrawRGB565(pixels, waveform, full)
}

func (d *linuxDevice) Clear() error {
	white := make([]byte, d.width*d.height*2)
	for i := 0; i < len(white); i += 2 {
		white[i], white[i+1] = 0xff, 0xff // RGB565 white
	}
	return d.DrawRGB565(white, WaveformGC16, true)
}

func (d *linuxDevice) refresh(rect image.Rectangle, waveform uint32, full bool) error {
	d.marker++
	if d.marker == 0 {
		d.marker++
	}
	mode := uint32(UpdatePartial)
	if full {
		mode = UpdateFull
	}
	data := mxcfbUpdateData{
		UpdateRegion: mxcfbRect{Top: uint32(rect.Min.Y), Left: uint32(rect.Min.X), Width: uint32(rect.Dx()), Height: uint32(rect.Dy())},
		WaveformMode: waveform,
		UpdateMode:   mode,
		UpdateMarker: d.marker,
		Temp:         0x0018, // reMarkable "drawing" temp mode
	}
	if err := ioctl(d.f.Fd(), mxcfbSendUpdate, unsafe.Pointer(&data)); err != nil {
		return err
	}
	d.pending = true
	return nil
}

func (d *linuxDevice) waitUpdate() error {
	if !d.pending {
		return nil
	}
	marker := mxcfbUpdateMarkerData{UpdateMarker: d.marker}
	d.pending = false
	if err := ioctl(d.f.Fd(), mxcfbWaitForUpdate, unsafe.Pointer(&marker)); err != nil {
		return fmt.Errorf("wait for e-ink update %d: %w", d.marker, err)
	}
	return nil
}
