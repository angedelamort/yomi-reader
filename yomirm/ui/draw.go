package ui

import (
	"image"
	"image/color"
	"image/draw"

	"golang.org/x/image/font"
	"golang.org/x/image/font/basicfont"
	"golang.org/x/image/math/fixed"
)

var (
	colBlack = color.Gray{Y: 0}
	colWhite = color.Gray{Y: 255}
	colGray  = color.Gray{Y: 200}
	colDark  = color.Gray{Y: 90}
)

// UI scale on rM1 (1404×1872). basicfont is 7×13; ×3 ≈ readable e-ink body text.
const (
	fontScaleBody  = 3
	fontScaleTitle = 4
	glyphW         = 7
	glyphH         = 13

	settingsTop  = 200
	settingsRowH = 100
)

func newCanvas(w, h int) *image.Gray {
	img := image.NewGray(image.Rect(0, 0, w, h))
	draw.Draw(img, img.Bounds(), &image.Uniform{colWhite}, image.Point{}, draw.Src)
	return img
}

func textWidth(s string, scale int) int {
	return len(s) * glyphW * scale
}

func drawString(dst *image.Gray, x, y int, s string, col color.Color) {
	drawStringScaled(dst, x, y, s, col, fontScaleBody)
}

func drawTitle(dst *image.Gray, x, y int, s string, col color.Color) {
	drawStringScaled(dst, x, y, s, col, fontScaleTitle)
}

func drawStringScaled(dst *image.Gray, x, y int, s string, col color.Color, scale int) {
	if scale <= 1 {
		d := &font.Drawer{
			Dst:  dst,
			Src:  image.NewUniform(col),
			Face: basicfont.Face7x13,
			Dot:  fixed.P(x, y),
		}
		d.DrawString(s)
		return
	}
	// Render at 1× into a tight buffer, then nearest-neighbor upscale.
	w := textWidth(s, 1)
	h := glyphH + 2
	if w <= 0 {
		return
	}
	tmp := image.NewGray(image.Rect(0, 0, w, h))
	draw.Draw(tmp, tmp.Bounds(), &image.Uniform{colWhite}, image.Point{}, draw.Src)
	d := &font.Drawer{
		Dst:  tmp,
		Src:  image.NewUniform(col),
		Face: basicfont.Face7x13,
		Dot:  fixed.P(0, glyphH),
	}
	d.DrawString(s)

	dw := w * scale
	dh := h * scale
	// y is baseline-ish for callers; place so glyph sits above baseline.
	top := y - glyphH*scale
	for sy := 0; sy < h; sy++ {
		for sx := 0; sx < w; sx++ {
			if tmp.GrayAt(sx, sy).Y > 200 {
				continue
			}
			for oy := 0; oy < scale; oy++ {
				for ox := 0; ox < scale; ox++ {
					px := x + sx*scale + ox
					py := top + sy*scale + oy
					if px >= 0 && py >= 0 && px < dst.Bounds().Dx() && py < dst.Bounds().Dy() {
						dst.Set(px, py, col)
					}
				}
			}
		}
	}
	_ = dw
	_ = dh
}

func drawCentered(dst *image.Gray, y int, s string, col color.Color) {
	drawCenteredScaled(dst, y, s, col, fontScaleBody)
}

func drawCenteredTitle(dst *image.Gray, y int, s string, col color.Color) {
	drawCenteredScaled(dst, y, s, col, fontScaleTitle)
}

func drawCenteredScaled(dst *image.Gray, y int, s string, col color.Color, scale int) {
	w := textWidth(s, scale)
	x := (dst.Bounds().Dx() - w) / 2
	if x < 16 {
		x = 16
	}
	drawStringScaled(dst, x, y, s, col, scale)
}

func fillRect(dst *image.Gray, r image.Rectangle, col color.Color) {
	draw.Draw(dst, r, image.NewUniform(col), image.Point{}, draw.Src)
}

func charsPerLine(screenW, scale int) int {
	n := (screenW - 80) / (glyphW * scale)
	if n < 20 {
		n = 20
	}
	return n
}
