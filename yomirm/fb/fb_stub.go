//go:build !linux

package fb

import (
	"fmt"
	"image"
	"image/color"
	"image/png"
	"os"
	"sync"
)

// Open returns a software framebuffer that writes PNG snapshots (dev/host builds).
func Open(path string) (Device, error) {
	_ = path
	return &stubDevice{width: 1404, height: 1872, outDir: "yomi-rm-fb-out"}, nil
}

type stubDevice struct {
	width, height int
	outDir        string
	mu            sync.Mutex
	n             int
	pixels        []byte
}

func (d *stubDevice) Size() (int, int) { return d.width, d.height }

func (d *stubDevice) Close() error { return nil }

func (d *stubDevice) DrawRGB565(pixels []byte, waveform uint32, full bool) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	need := d.width * d.height * 2
	if len(pixels) < need {
		return fmt.Errorf("pixel buffer too small")
	}
	d.pixels = append([]byte(nil), pixels[:need]...)
	_ = waveform
	_ = full
	return d.dumpLocked()
}

func (d *stubDevice) DrawRegionRGB565(rect image.Rectangle, pixels []byte, waveform uint32) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if rect.Empty() || !rect.In(image.Rect(0, 0, d.width, d.height)) || len(pixels) < rect.Dx()*rect.Dy()*2 {
		return fmt.Errorf("invalid framebuffer region: %v", rect)
	}
	if d.pixels == nil {
		d.pixels = make([]byte, d.width*d.height*2)
		for i := range d.pixels {
			d.pixels[i] = 0xff
		}
	}
	stride := rect.Dx() * 2
	for y := 0; y < rect.Dy(); y++ {
		dst := ((rect.Min.Y+y)*d.width + rect.Min.X) * 2
		copy(d.pixels[dst:dst+stride], pixels[y*stride:(y+1)*stride])
	}
	return d.dumpLocked()
}

func (d *stubDevice) DrawImage(img image.Image, waveform uint32, full bool) error {
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	if w == d.width && h == d.height {
		pixels, _, _ := ImageToRGB565(img)
		return d.DrawRGB565(pixels, waveform, full)
	}
	canvas := image.NewRGBA(image.Rect(0, 0, d.width, d.height))
	for i := 0; i < len(canvas.Pix); i += 4 {
		canvas.Pix[i] = 255
		canvas.Pix[i+1] = 255
		canvas.Pix[i+2] = 255
		canvas.Pix[i+3] = 255
	}
	for y := 0; y < h && y < d.height; y++ {
		for x := 0; x < w && x < d.width; x++ {
			canvas.Set(x, y, img.At(b.Min.X+x, b.Min.Y+y))
		}
	}
	pixels, _, _ := ImageToRGB565(canvas)
	return d.DrawRGB565(pixels, waveform, full)
}

func (d *stubDevice) Clear() error {
	white := make([]byte, d.width*d.height*2)
	for i := 0; i < len(white); i += 2 {
		white[i], white[i+1] = 0xff, 0xff
	}
	return d.DrawRGB565(white, WaveformGC16, true)
}

func (d *stubDevice) dumpLocked() error {
	if err := os.MkdirAll(d.outDir, 0o755); err != nil {
		return err
	}
	img := image.NewRGBA(image.Rect(0, 0, d.width, d.height))
	for y := 0; y < d.height; y++ {
		for x := 0; x < d.width; x++ {
			i := (y*d.width + x) * 2
			pix := uint16(d.pixels[i]) | uint16(d.pixels[i+1])<<8
			r := uint8((pix>>11)&0x1f) << 3
			g := uint8((pix>>5)&0x3f) << 2
			b := uint8(pix&0x1f) << 3
			img.SetRGBA(x, y, color.RGBA{R: r, G: g, B: b, A: 255})
		}
	}
	d.n++
	name := fmt.Sprintf("%s/frame-%04d.png", d.outDir, d.n)
	f, err := os.Create(name)
	if err != nil {
		return err
	}
	defer f.Close()
	return png.Encode(f, img)
}
