package ui

import (
	"image"

	"yomi-reader/yomirm/fb"
)

func (a *App) screenSize(landscape bool) (int, int) {
	if landscape {
		return a.h, a.w
	}
	return a.w, a.h
}

func (a *App) readerSize() (int, int) {
	return a.screenSize(a.info.IsLandscape(a.screen))
}

// readerPoint converts physical touch coordinates into the displayed layout.
func (a *App) readerPoint(p image.Point) image.Point {
	if a.info.IsLandscape(a.screen) {
		return image.Pt(p.Y, a.w-1-p.X)
	}
	return p
}

// rotateRGB565Clockwise converts a landscape frame into the portrait
// framebuffer. The user can turn the tablet counterclockwise to read it.
func rotateRGB565Clockwise(pixels []byte, w, h int) []byte {
	out := make([]byte, len(pixels))
	for y := 0; y < w; y++ {
		for x := 0; x < h; x++ {
			src := ((h-1-x)*w + y) * 2
			dst := (y*h + x) * 2
			out[dst], out[dst+1] = pixels[src], pixels[src+1]
		}
	}
	return out
}

func (a *App) drawReaderFrame(pixels []byte, landscape, full bool) error {
	if landscape {
		pixels = rotateRGB565Clockwise(pixels, a.h, a.w)
	}
	return a.fb.DrawRGB565(pixels, fb.WaveformGC16, full)
}
