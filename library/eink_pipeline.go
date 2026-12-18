package library

import (
	"bytes"
	"fmt"
	"image"
	"image/draw"
	"io"
	"math"

	"github.com/disintegration/imaging"
	xdraw "golang.org/x/image/draw"
)

const (
	webtoonGapSearchPx   = 500
	webtoonGapUniformMax = 12 // max-min gray delta for a "blank" row
	webtoonOverlapPx     = 100
	webtoonBlankCapPx    = 80
	webtoonContrast      = 1.25
	maxPageDecodeBytes   = 40 << 20
)

// buildMangaScreens fits each page into one screen. Horizontal modes split
// landscape spreads in reading order; vertical mode keeps the whole page and
// auto-rotate fits wide source images to a landscape canvas.
func buildMangaScreens(chapterPath, format, screenFormat string) ([]image.Image, error) {
	names, err := ListPages(chapterPath, format)
	if err != nil {
		return nil, err
	}
	out := make([]image.Image, 0, len(names))
	for i := range names {
		img, err := decodeChapterPage(chapterPath, format, i)
		if err != nil {
			return nil, fmt.Errorf("page %d: %w", i, err)
		}
		g := toGray(img)
		b := g.Bounds()
		if b.Dx() > b.Dy() && screenFormat == EinkFormatAutoRotate {
			out = append(out, fitEinkPage(g, EinkHeight, EinkWidth))
			continue
		}
		if b.Dx() > b.Dy() && screenFormat != EinkFormatVertical {
			mid := b.Dx() / 2
			right := imaging.Crop(g, image.Rect(mid, 0, b.Dx(), b.Dy()))
			left := imaging.Crop(g, image.Rect(0, 0, mid, b.Dy()))
			if screenFormat == EinkFormatMangaLTR {
				left, right = right, left
			}
			out = append(out, fitMangaPage(toGray(right)), fitMangaPage(toGray(left)))
			continue
		}
		out = append(out, fitMangaPage(g))
	}
	return out, nil
}

func fitMangaPage(src *image.Gray) image.Image {
	return fitEinkPage(src, EinkWidth, EinkHeight)
}

func fitEinkPage(src *image.Gray, w, h int) image.Image {
	dst := newGrayCanvas(w, h)
	sb := src.Bounds()
	if sb.Empty() {
		return dst
	}
	scale := math.Min(float64(w)/float64(sb.Dx()), float64(h)/float64(sb.Dy()))
	nw := min(w, max(1, int(math.Round(float64(sb.Dx())*scale))))
	nh := min(h, max(1, int(math.Round(float64(sb.Dy())*scale))))
	ox := (w - nw) / 2
	oy := (h - nh) / 2
	xdraw.CatmullRom.Scale(dst, image.Rect(ox, oy, ox+nw, oy+nh), src, sb, xdraw.Src, nil)
	return dst
}

// buildWebtoonScreens stitches pages into a vertical strip and cuts panel-aware screens.
func buildWebtoonScreens(chapterPath, format string) ([]image.Image, error) {
	names, err := ListPages(chapterPath, format)
	if err != nil {
		return nil, err
	}
	var strip *image.Gray
	for i := range names {
		img, err := decodeChapterPage(chapterPath, format, i)
		if err != nil {
			return nil, fmt.Errorf("page %d: %w", i, err)
		}
		g := toGray(img)
		contrastGray(g, webtoonContrast)
		scaled := scaleToWidth(g, EinkWidth)
		scaled = collapseBlankRuns(scaled, webtoonBlankCapPx)
		if strip == nil {
			strip = scaled
			continue
		}
		strip = vstack(strip, scaled)
	}
	if strip == nil || strip.Bounds().Empty() {
		return nil, ErrNoPages
	}
	return cutWebtoonScreens(strip), nil
}

func scaleToWidth(src *image.Gray, width int) *image.Gray {
	sb := src.Bounds()
	if sb.Dx() == width {
		return src
	}
	nh := int(math.Round(float64(sb.Dy()) * float64(width) / float64(sb.Dx())))
	if nh < 1 {
		nh = 1
	}
	dst := image.NewGray(image.Rect(0, 0, width, nh))
	xdraw.CatmullRom.Scale(dst, dst.Bounds(), src, sb, xdraw.Src, nil)
	return dst
}

func vstack(a, b *image.Gray) *image.Gray {
	ab, bb := a.Bounds(), b.Bounds()
	w := ab.Dx()
	if bb.Dx() < w {
		w = bb.Dx()
	}
	out := image.NewGray(image.Rect(0, 0, w, ab.Dy()+bb.Dy()))
	draw.Draw(out, image.Rect(0, 0, w, ab.Dy()), a, ab.Min, draw.Src)
	draw.Draw(out, image.Rect(0, ab.Dy(), w, ab.Dy()+bb.Dy()), b, bb.Min, draw.Src)
	return out
}

// collapseBlankRuns shortens long uniform vertical gaps to maxBlank pixels.
func collapseBlankRuns(src *image.Gray, maxBlank int) *image.Gray {
	b := src.Bounds()
	h, w := b.Dy(), b.Dx()
	if h == 0 || w == 0 {
		return src
	}
	keep := make([]bool, h)
	for y := 0; y < h; y++ {
		keep[y] = true
	}
	y := 0
	for y < h {
		if !rowNearlyUniform(src, y, webtoonGapUniformMax) {
			y++
			continue
		}
		start := y
		for y < h && rowNearlyUniform(src, y, webtoonGapUniformMax) {
			y++
		}
		run := y - start
		if run <= maxBlank {
			continue
		}
		// Keep maxBlank rows centered in the run; drop the rest.
		dropStart := start + maxBlank/2
		dropEnd := y - (maxBlank - maxBlank/2)
		for i := dropStart; i < dropEnd; i++ {
			keep[i] = false
		}
	}
	nh := 0
	for _, k := range keep {
		if k {
			nh++
		}
	}
	if nh == h {
		return src
	}
	out := image.NewGray(image.Rect(0, 0, w, nh))
	dy := 0
	for y := 0; y < h; y++ {
		if !keep[y] {
			continue
		}
		copy(out.Pix[dy*out.Stride:dy*out.Stride+w], src.Pix[y*src.Stride:y*src.Stride+w])
		dy++
	}
	return out
}

func cutWebtoonScreens(strip *image.Gray) []image.Image {
	b := strip.Bounds()
	h := b.Dy()
	var screens []image.Image
	y := 0
	for y < h {
		remaining := h - y
		if remaining <= EinkHeight {
			dst := newGrayCanvas(EinkWidth, EinkHeight)
			draw.Draw(dst, image.Rect(0, 0, EinkWidth, remaining), strip, image.Pt(b.Min.X, b.Min.Y+y), draw.Src)
			screens = append(screens, dst)
			break
		}
		target := y + EinkHeight
		cut := findGapCut(strip, target, webtoonGapSearchPx)
		usedSoftCut := cut == target
		if cut <= y {
			cut = target
			usedSoftCut = true
		}
		height := cut - y
		if height > EinkHeight {
			height = EinkHeight
			cut = y + height
			usedSoftCut = true
		}
		dst := newGrayCanvas(EinkWidth, EinkHeight)
		draw.Draw(dst, image.Rect(0, 0, EinkWidth, height), strip, image.Pt(b.Min.X, b.Min.Y+y), draw.Src)
		screens = append(screens, dst)
		if cut >= h {
			break
		}
		next := cut
		if usedSoftCut {
			next = cut - webtoonOverlapPx
		}
		if next <= y {
			next = cut
		}
		y = next
	}
	return screens
}

// findGapCut looks above target for the longest nearly-uniform row run and
// returns a cut at the middle of that run. If none, returns target.
func findGapCut(strip *image.Gray, target, search int) int {
	b := strip.Bounds()
	h := b.Dy()
	if target >= h {
		return h
	}
	lo := target - search
	if lo < 0 {
		lo = 0
	}
	bestLen, bestMid := 0, target
	y := lo
	for y < target {
		if !rowNearlyUniform(strip, y, webtoonGapUniformMax) {
			y++
			continue
		}
		start := y
		for y < target && rowNearlyUniform(strip, y, webtoonGapUniformMax) {
			y++
		}
		run := y - start
		if run > bestLen {
			bestLen = run
			bestMid = start + run/2
		}
	}
	if bestLen < 3 {
		return target
	}
	return bestMid
}

func rowNearlyUniform(g *image.Gray, y, maxDelta int) bool {
	b := g.Bounds()
	if y < 0 || y >= b.Dy() {
		return false
	}
	row := g.Pix[y*g.Stride : y*g.Stride+b.Dx()]
	minV, maxV := row[0], row[0]
	for _, p := range row {
		if p < minV {
			minV = p
		}
		if p > maxV {
			maxV = p
		}
		if int(maxV-minV) > maxDelta {
			return false
		}
	}
	return true
}

func decodeChapterPage(chapterPath, format string, index int) (image.Image, error) {
	rc, _, _, err := OpenPage(chapterPath, format, index)
	if err != nil {
		return nil, err
	}
	defer rc.Close()
	data, err := io.ReadAll(io.LimitReader(rc, maxPageDecodeBytes))
	if err != nil {
		return nil, err
	}
	if kind := sniffPageKind(data); kind != "" {
		return nil, fmt.Errorf("unsupported page kind %s", kind)
	}
	img, err := imaging.Decode(bytes.NewReader(data), imaging.AutoOrientation(true))
	if err != nil {
		return nil, err
	}
	return img, nil
}

// inferEinkFormat picks manga vs webtoon from reader mode, with a page heuristic fallback.
func inferEinkFormat(readerMode string, chapterPath, format string) string {
	switch readerMode {
	case "webtoon":
		return EinkFormatWebtoon
	case "vertical":
		return EinkFormatVertical
	case "ltr":
		return EinkFormatMangaLTR
	case "rtl":
		return EinkFormatManga
	}
	names, err := ListPages(chapterPath, format)
	if err != nil || len(names) == 0 {
		return EinkFormatManga
	}
	// Sample across the chapter so a portrait cover or credit page does not
	// determine the layout of every subsequent image. Read only dimensions.
	samples := min(len(names), 5)
	observed, tall := 0, 0
	for i := 0; i < samples; i++ {
		index := i * (len(names) - 1) / max(1, samples-1)
		rc, _, _, err := OpenPage(chapterPath, format, index)
		if err != nil {
			continue
		}
		cfg, _, err := image.DecodeConfig(io.LimitReader(rc, maxPageDecodeBytes))
		rc.Close()
		if err != nil || cfg.Width <= 0 || cfg.Height <= 0 {
			continue
		}
		observed++
		if float64(cfg.Height)/float64(cfg.Width) > 3 {
			tall++
		}
	}
	if tall > observed/2 {
		return EinkFormatWebtoon
	}
	return EinkFormatManga
}
