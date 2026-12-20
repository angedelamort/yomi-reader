// Package fb draws to the reMarkable framebuffer.
package fb

import "image"

// Waveform modes (i.MX MXCFB).
const (
	WaveformDU       = 1
	WaveformGC16     = 2
	WaveformGC16Fast = 3
)

// Update modes.
const (
	UpdatePartial = 0
	UpdateFull    = 1
)

// Device is an opened framebuffer.
type Device interface {
	// Size returns visible width and height in pixels.
	Size() (w, h int)
	// DrawRGB565 copies little-endian RGB565 pixels (len = w*h*2) to the panel
	// and refreshes. full forces a FULL update; waveform selects the waveform.
	DrawRGB565(pixels []byte, waveform uint32, full bool) error
	// DrawRegionRGB565 updates a rectangular area using tightly packed
	// RGB565 pixels for that rectangle and a partial e-ink refresh.
	DrawRegionRGB565(rect image.Rectangle, pixels []byte, waveform uint32) error
	// DrawImage converts img to RGB565, draws, and refreshes.
	DrawImage(img image.Image, waveform uint32, full bool) error
	// Clear fills white and does a FULL GC16 refresh.
	Clear() error
	Close() error
}

// GrayToRGB565 converts an 8-bit gray buffer (row-major, w*h bytes) to RGB565.
func GrayToRGB565(gray []byte, w, h int) []byte {
	out := make([]byte, w*h*2)
	for i, g := range gray {
		r := g >> 3
		v := g >> 2
		b := g >> 3
		pix := uint16(r)<<11 | uint16(v)<<5 | uint16(b)
		out[i*2] = byte(pix)
		out[i*2+1] = byte(pix >> 8)
	}
	return out
}

// ImageToRGB565 converts any image to little-endian RGB565 at its bounds size.
func ImageToRGB565(img image.Image) (pixels []byte, w, h int) {
	b := img.Bounds()
	w, h = b.Dx(), b.Dy()
	pixels = make([]byte, w*h*2)
	i := 0
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			r16, g16, b16, _ := img.At(x, y).RGBA()
			r := uint8(r16>>8) >> 3
			g := uint8(g16>>8) >> 2
			bl := uint8(b16>>8) >> 3
			pix := uint16(r)<<11 | uint16(g)<<5 | uint16(bl)
			pixels[i] = byte(pix)
			pixels[i+1] = byte(pix >> 8)
			i += 2
		}
	}
	return pixels, w, h
}
