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
)

type fbBitfield struct {
	Offset, Length, MsbRight uint32
}

type fbVarScreenInfo struct {
	Xres, Yres                   uint32
	XresVirtual, YresVirtual     uint32
	Xoffset, Yoffset             uint32
	BitsPerPixel                 uint32
	Grayscale                    uint32
	Red, Green, Blue, Transp     fbBitfield
	Nonstd                       uint32
	Activate                     uint32
	Height, Width                uint32
	AccelFlags                   uint32
	Pixclock                     uint32
	LeftMargin, RightMargin      uint32
	UpperMargin, LowerMargin     uint32
	HsyncLen, VsyncLen           uint32
	Sync, Vmode, Rotate, Colorspace uint32
	Reserved                     [4]uint32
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

type linuxDevice struct {
	f          *os.File
	mem        []byte
	width      int
	height     int
	lineLength int
	marker     uint32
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
	var err error
	if d.mem != nil {
		err = unix.Munmap(d.mem)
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
	need := d.width * d.height * 2
	if len(pixels) < need {
		return fmt.Errorf("pixel buffer too small: %d < %d", len(pixels), need)
	}
	// Copy row-by-row — virtual width / line_length may be wider than xres (e.g. 1408).
	srcStride := d.width * 2
	for y := 0; y < d.height; y++ {
		dstOff := y * d.lineLength
		srcOff := y * srcStride
		copy(d.mem[dstOff:dstOff+srcStride], pixels[srcOff:srcOff+srcStride])
	}
	return d.refresh(waveform, full)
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

func (d *linuxDevice) refresh(waveform uint32, full bool) error {
	d.marker++
	mode := uint32(UpdatePartial)
	if full {
		mode = UpdateFull
	}
	data := mxcfbUpdateData{
		UpdateRegion: mxcfbRect{Top: 0, Left: 0, Width: uint32(d.width), Height: uint32(d.height)},
		WaveformMode: waveform,
		UpdateMode:   mode,
		UpdateMarker: d.marker,
		Temp:         0x0018, // reMarkable "drawing" temp mode
	}
	return ioctl(d.f.Fd(), mxcfbSendUpdate, unsafe.Pointer(&data))
}
