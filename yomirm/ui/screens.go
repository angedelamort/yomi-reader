package ui

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"log"
	"strings"
	"sync"
	"time"

	xdraw "golang.org/x/image/draw"
	"golang.org/x/image/font"
	"golang.org/x/image/font/gofont/gobold"
	"golang.org/x/image/font/gofont/goregular"
	"golang.org/x/image/font/opentype"
	"golang.org/x/image/math/fixed"

	"yomi-reader/yomirm/api"
	"yomi-reader/yomirm/config"
	"yomi-reader/yomirm/fb"
	"yomi-reader/yomirm/input"
)

var (
	colLine        = color.Gray{Y: 175}
	colMuted       = color.Gray{Y: 110}
	colPale        = color.Gray{Y: 240}
	regularFont, _ = opentype.Parse(goregular.TTF)
	boldFont, _    = opentype.Parse(gobold.TTF)
	faces          = make(map[struct {
		size int
		bold bool
	}]font.Face)
)

type readingMode struct {
	id, label string
}

const (
	tabRecents = "recents"
	tabUpdates = "updates"
	tabBrowse  = "browse"
)

var homeTabs = []struct{ id, label string }{
	{tabRecents, "Recents"},
	{tabUpdates, "Updates"},
	{tabBrowse, "Browse"},
}

var readingModes = []readingMode{
	{"ltr", "Left to right"},
	{"rtl", "Right to left"},
	{"vertical", "Vertical"},
	{"webtoon", "Webtoon"},
	{"auto", "Auto fit"},
}

func seriesMode(se api.Series) string {
	for _, m := range readingModes {
		if se.ReaderMode == m.id {
			return m.id
		}
	}
	if se.Format == "webtoon" {
		return "webtoon"
	}
	return "rtl"
}

func eventPoint(e input.Event) image.Point {
	return image.Pt(e.X, e.Y)
}

type footerLayout struct {
	prev, label, next image.Rectangle
}

func (a *App) footerLayout() footerLayout {
	return footerLayout{
		prev:  image.Rect(60, a.h-112, 350, a.h-32),
		label: image.Rect(350, a.h-112, a.w-350, a.h-32),
		next:  image.Rect(a.w-350, a.h-112, a.w-60, a.h-32),
	}
}

func grid(bounds image.Rectangle, cols, rows, gap int) []image.Rectangle {
	rects := make([]image.Rectangle, 0, cols*rows)
	w := (bounds.Dx() - (cols-1)*gap) / cols
	h := (bounds.Dy() - (rows-1)*gap) / rows
	for row := 0; row < rows; row++ {
		for col := 0; col < cols; col++ {
			x := bounds.Min.X + col*(w+gap)
			y := bounds.Min.Y + row*(h+gap)
			rects = append(rects, image.Rect(x, y, x+w, y+h))
		}
	}
	return rects
}

type homeLayout struct {
	exit     image.Rectangle
	settings image.Rectangle
	tabs     []image.Rectangle
	cards    []image.Rectangle
	footer   footerLayout
}

func (a *App) homeLayout() homeLayout {
	return homeLayout{
		exit:     image.Rect(60, 35, 242, 110),
		settings: image.Rect(a.w-242, 35, a.w-60, 110),
		tabs:     grid(image.Rect(60, 153, a.w-60, 225), len(homeTabs), 1, 16),
		cards:    grid(image.Rect(58, 242, a.w-58, a.h-142), 3, 3, 20),
		footer:   a.footerLayout(),
	}
}

type seriesLayout struct {
	back, cover, title, count, resume, restart, last image.Rectangle
	modes, cards                                     []image.Rectangle
	footer                                           footerLayout
}

func (a *App) seriesLayout() seriesLayout {
	const coverX, coverY, coverW = 60, 145, 260
	x := coverX + coverW + 44
	right := a.w - 60
	middle := x + (right-x)/2
	return seriesLayout{
		back:    image.Rect(60, 35, 288, 110),
		cover:   image.Rect(coverX, coverY, coverX+coverW, coverY+coverW*3/2),
		title:   image.Rect(x, 144, right, 270),
		count:   image.Rect(x, 270, right, 310),
		resume:  image.Rect(x, 326, right, 430),
		restart: image.Rect(x, 448, middle-9, 535),
		last:    image.Rect(middle+9, 448, right, 535),
		modes:   grid(image.Rect(60, 640, right, 765), len(readingModes), 1, 18),
		cards:   grid(image.Rect(60, 858, right, a.h-148), 5, 6, 13),
		footer:  a.footerLayout(),
	}
}

type readerMenuLayout struct {
	back, title, close, page, fit, rotate, slider, prev, next image.Rectangle
	contrastMinus, contrastLabel, contrastPlus                image.Rectangle
	modes                                                     []image.Rectangle
}

const readerMenuHeight = 420

func (a *App) readerMenuLayout() readerMenuLayout {
	w, h := a.readerSize()
	bottom := h - readerMenuHeight
	options := grid(image.Rect(40, bottom+7, w-40, bottom+61), 3, 1, 14)
	return readerMenuLayout{
		back:          image.Rect(40, 26, 270, 106),
		title:         image.Rect(290, 14, w-185, 120),
		close:         image.Rect(w-165, 26, w-40, 106),
		page:          options[0],
		fit:           options[1],
		rotate:        options[2],
		contrastMinus: image.Rect(40, bottom+70, 240, bottom+130),
		contrastLabel: image.Rect(250, bottom+70, w-250, bottom+130),
		contrastPlus:  image.Rect(w-240, bottom+70, w-40, bottom+130),
		slider:        image.Rect(80, bottom+135, w-80, bottom+185),
		prev:          image.Rect(40, bottom+200, w/2-10, bottom+277),
		next:          image.Rect(w/2+10, bottom+200, w-40, bottom+277),
		modes:         grid(image.Rect(40, bottom+294, w-40, h-18), len(readingModes), 1, 14),
	}
}

func uiFace(size int, bold bool) font.Face {
	key := struct {
		size int
		bold bool
	}{size, bold}
	if face, ok := faces[key]; ok {
		return face
	}
	f := regularFont
	if bold {
		f = boldFont
	}
	face, err := opentype.NewFace(f, &opentype.FaceOptions{Size: float64(size), DPI: 72, Hinting: font.HintingFull})
	if err != nil {
		panic(err)
	}
	faces[key] = face
	return face
}

// fitLines wraps at word boundaries when possible and ellipsizes long titles.
func fitLines(face font.Face, text string, width, maxLines int) []string {
	measure := func(s string) int { return font.MeasureString(face, s).Ceil() }
	text = strings.Join(strings.Fields(text), " ")
	var lines []string
	for text != "" && len(lines) < maxLines {
		if measure(text) <= width {
			lines = append(lines, text)
			break
		}
		runes := []rune(text)
		end := 0
		for end < len(runes) && measure(string(runes[:end+1])) <= width {
			end++
		}
		if len(lines) == maxLines-1 {
			for end > 0 && measure(string(runes[:end])+"…") > width {
				end--
			}
			lines = append(lines, strings.TrimSpace(string(runes[:end]))+"…")
			break
		}
		end = max(1, end)
		for i := end - 1; i > 0; i-- {
			if runes[i] == ' ' {
				end = i
				break
			}
		}
		lines = append(lines, string(runes[:end]))
		text = strings.TrimSpace(string(runes[end:]))
	}
	return lines
}

func uiText(img *image.Gray, rect image.Rectangle, text string, size int, bold bool, col color.Color, centered bool, maxLines int) {
	face := uiFace(size, bold)
	lines := fitLines(face, text, rect.Dx(), maxLines)
	metrics := face.Metrics()
	lineHeight := metrics.Height.Ceil() + 4
	ascent := metrics.Ascent.Ceil()
	y := rect.Min.Y + (rect.Dy()-len(lines)*lineHeight)/2 + ascent
	d := font.Drawer{Dst: img, Src: image.NewUniform(col), Face: face}
	for _, line := range lines {
		x := rect.Min.X
		if centered {
			x += (rect.Dx() - font.MeasureString(face, line).Ceil()) / 2
		}
		d.Dot = fixed.P(x, y)
		d.DrawString(line)
		y += lineHeight
	}
}

func outline(img *image.Gray, r image.Rectangle, stroke int, col color.Color) {
	fillRect(img, image.Rect(r.Min.X, r.Min.Y, r.Max.X, r.Min.Y+stroke), col)
	fillRect(img, image.Rect(r.Min.X, r.Max.Y-stroke, r.Max.X, r.Max.Y), col)
	fillRect(img, image.Rect(r.Min.X, r.Min.Y, r.Min.X+stroke, r.Max.Y), col)
	fillRect(img, image.Rect(r.Max.X-stroke, r.Min.Y, r.Max.X, r.Max.Y), col)
}

func button(img *image.Gray, r image.Rectangle, label, detail string, primary, enabled bool) {
	bg, fg, border := colWhite, colBlack, colBlack
	if primary && enabled {
		bg, fg = colBlack, colWhite
	}
	if !enabled {
		bg, fg, border = colPale, colMuted, colLine
	}
	fillRect(img, r, bg)
	outline(img, r, 2, border)
	if detail == "" {
		uiText(img, r.Inset(12), label, 34, true, fg, true, 1)
		return
	}
	split := r.Min.Y + r.Dy()*52/100
	uiText(img, image.Rect(r.Min.X+12, r.Min.Y+4, r.Max.X-12, split), label, 33, true, fg, true, 1)
	uiText(img, image.Rect(r.Min.X+12, split, r.Max.X-12, r.Max.Y-5), detail, 27, false, fg, true, 1)
}

func drawFooter(img *image.Gray, layout footerLayout, page, pages int) {
	fillRect(img, image.Rect(60, layout.prev.Min.Y-22, img.Bounds().Dx()-60, layout.prev.Min.Y-20), colLine)
	button(img, layout.prev, "Previous", "", false, page > 0)
	button(img, layout.next, "Next", "", false, page+1 < pages)
	uiText(img, layout.label, fmt.Sprintf("Page %d / %d", page+1, pages), 34, false, colBlack, true, 1)
}

func drawLine(img *image.Gray, x0, y0, x1, y1, width int, col color.Color) {
	dx, dy := x1-x0, y1-y0
	steps := max(abs(dx), abs(dy))
	if steps == 0 {
		return
	}
	for i := 0; i <= steps; i++ {
		x, y := x0+dx*i/steps, y0+dy*i/steps
		fillRect(img, image.Rect(x-width/2, y-width/2, x+(width+1)/2, y+(width+1)/2), col)
	}
}

func abs(n int) int {
	if n < 0 {
		return -n
	}
	return n
}

func drawArrow(img *image.Gray, x0, y0, x1, y1 int, col color.Color) {
	drawLine(img, x0, y0, x1, y1, 4, col)
	if x0 != x1 {
		d := 11
		if x1 < x0 {
			d = -d
		}
		drawLine(img, x1, y1, x1-d, y1-10, 4, col)
		drawLine(img, x1, y1, x1-d, y1+10, 4, col)
	} else {
		drawLine(img, x1, y1, x1-10, y1-11, 4, col)
		drawLine(img, x1, y1, x1+10, y1-11, 4, col)
	}
}

func drawModeIcon(img *image.Gray, cx, cy int, mode string, col color.Color) {
	switch mode {
	case "ltr", "rtl":
		outline(img, image.Rect(cx-34, cy-23, cx+34, cy+23), 3, col)
		drawLine(img, cx, cy-23, cx, cy+23, 3, col)
		if mode == "ltr" {
			drawArrow(img, cx-23, cy, cx+23, cy, col)
		} else {
			drawArrow(img, cx+23, cy, cx-23, cy, col)
		}
	case "vertical":
		outline(img, image.Rect(cx-23, cy-25, cx+10, cy-3), 3, col)
		outline(img, image.Rect(cx-23, cy+3, cx+10, cy+25), 3, col)
		drawArrow(img, cx+25, cy-19, cx+25, cy+19, col)
	case "webtoon":
		outline(img, image.Rect(cx-23, cy-25, cx+10, cy+25), 3, col)
		drawLine(img, cx-23, cy-9, cx+10, cy-9, 3, col)
		drawLine(img, cx-23, cy+9, cx+10, cy+9, 3, col)
		drawArrow(img, cx+25, cy-19, cx+25, cy+19, col)
	case "auto":
		outline(img, image.Rect(cx-20, cy-25, cx+20, cy+25), 3, col)
		uiText(img, image.Rect(cx-18, cy-23, cx+18, cy+23), "A", 32, true, col, true, 1)
	}
}

func drawModes(img *image.Gray, rects []image.Rectangle, selected string) {
	for i, r := range rects {
		m := readingModes[i]
		bg, fg := colWhite, colBlack
		if m.id == selected {
			bg, fg = colBlack, colWhite
		}
		fillRect(img, r, bg)
		outline(img, r, 2, colBlack)
		drawModeIcon(img, (r.Min.X+r.Max.X)/2, r.Min.Y+36, m.id, fg)
		uiText(img, image.Rect(r.Min.X+7, r.Min.Y+70, r.Max.X-7, r.Max.Y-7), m.label, 29, true, fg, true, 1)
	}
}

func (a *App) drawFrame(img *image.Gray, full bool) error {
	return a.drawPixels(fb.GrayToRGB565(img.Pix, a.w, a.h), full)
}

func (a *App) drawPixels(pixels []byte, full bool) error {
	if err := a.ctx.Err(); err != nil {
		return err
	}
	return a.framebufferResult(a.fb.DrawRGB565(pixels, fb.WaveformGC16, full))
}

func (a *App) drawRegion(rect image.Rectangle, pixels []byte, waveform uint32) error {
	if err := a.ctx.Err(); err != nil {
		return err
	}
	return a.framebufferResult(a.fb.DrawRegionRGB565(rect, pixels, waveform))
}

func (a *App) framebufferResult(err error) error {
	if err != nil {
		log.Printf("framebuffer update: %v", err)
		if a.cancel != nil {
			a.cancel()
		}
	}
	return err
}

// Show feedback over the current screen before potentially expensive chapter
// preparation. Keep the refresh small and respect the current page orientation.
func (a *App) drawLoading(title, detail string) error {
	const w, h = 640, 192
	img := newCanvas(w, h)
	outline(img, img.Bounds(), 4, colBlack)
	uiText(img, image.Rect(24, 18, w-24, 96), title, 42, true, colBlack, true, 1)
	uiText(img, image.Rect(24, 104, w-24, h-16), detail, 30, false, colDark, true, 1)
	pixels := fb.GrayToRGB565(img.Pix, w, h)
	width, height := w, h
	if a.view == viewReader && a.info.IsLandscape(a.screen) {
		pixels = rotateRGB565Clockwise(pixels, w, h)
		width, height = h, w
	}
	x, y := (a.w-width)/16*8, (a.h-height)/16*8
	return a.drawRegion(image.Rect(x, y, x+width, y+height), pixels, fb.WaveformGC16)
}

func (a *App) loadCover(ctx context.Context, seriesID string) image.Image {
	key := "cover-" + a.cachePrefix + "-" + seriesID
	data, _ := a.cache.GetFreshJPEG(key, 0, 10*time.Minute)
	if img, err := jpeg.Decode(bytes.NewReader(data)); err == nil {
		return img
	}
	data, err := a.client.FetchCover(ctx, seriesID)
	if err != nil {
		cached, _ := a.cache.GetJPEG(key, 0)
		img, _ := jpeg.Decode(bytes.NewReader(cached))
		return img
	}
	img, err := jpeg.Decode(bytes.NewReader(data))
	if err != nil {
		return nil
	}
	_ = a.cache.PutJPEG(key, 0, data)
	return img
}

// Draw the actual cover in a consistent portrait frame, preserving its aspect ratio.
func drawCover(img *image.Gray, r image.Rectangle, cover image.Image) {
	fillRect(img, r, colPale)
	if cover != nil {
		xdraw.ApproxBiLinear.Scale(img, fitImageRect(r, cover.Bounds()), cover, cover.Bounds(), xdraw.Src, nil)
	} else {
		uiText(img, r.Inset(20), "No cover", 30, false, colMuted, true, 1)
	}
	outline(img, r, 2, colLine)
}

// fitImageRect is the largest centered rectangle that retains the entire image.
func fitImageRect(dst, src image.Rectangle) image.Rectangle {
	w, h := dst.Dx(), dst.Dy()
	if int64(src.Dx())*int64(h) > int64(src.Dy())*int64(w) {
		h = max(1, int(int64(src.Dy())*int64(w)/int64(src.Dx())))
	} else {
		w = max(1, int(int64(src.Dx())*int64(h)/int64(src.Dy())))
	}
	x, y := dst.Min.X+(dst.Dx()-w)/2, dst.Min.Y+(dst.Dy()-h)/2
	return image.Rect(x, y, x+w, y+h)
}

func (a *App) drawSeries() {
	layout := a.homeLayout()
	img := newCanvas(a.w, a.h)
	uiText(img, image.Rect(layout.exit.Max.X+16, 16, layout.settings.Min.X-16, 127), "Yomi Remarkable", 64, true, colBlack, true, 1)
	button(img, layout.exit, "Exit", "", false, true)
	button(img, layout.settings, "Settings", "", false, true)
	fillRect(img, image.Rect(60, 136, a.w-60, 138), colLine)
	for i, tab := range homeTabs {
		button(img, layout.tabs[i], tab.label, "", a.homeTab == tab.id, true)
	}

	start := a.homePage * homePageSize
	end := min(start+homePageSize, len(a.series))
	covers := make([]image.Image, end-start)
	ctx, cancel := context.WithTimeout(a.ctx, 10*time.Second)
	defer cancel()
	var wg sync.WaitGroup
	for i := range covers {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			covers[i] = a.loadCover(ctx, a.series[start+i].ID)
		}(i)
	}
	wg.Wait()

	if len(a.series) == 0 {
		message := "Your library is empty."
		if a.homeTab == tabRecents {
			message = "No recent reading yet."
		} else if a.homeTab == tabUpdates {
			message = "No updates yet."
		}
		uiText(img, image.Rect(60, 250, a.w-60, a.h-250), message, 42, false, colDark, true, 1)
	}
	for i, cover := range covers {
		r := layout.cards[i]
		h := min(r.Dy()-92, (r.Dx()-24)*3/2)
		w := h * 2 / 3
		x := r.Min.X + (r.Dx()-w)/2
		coverRect := image.Rect(x, r.Min.Y+6, x+w, r.Min.Y+6+h)
		drawCover(img, coverRect, cover)
		uiText(img, image.Rect(r.Min.X+6, coverRect.Max.Y+4, r.Max.X-6, r.Max.Y), a.series[start+i].Title, 34, true, colBlack, true, 2)
	}
	drawFooter(img, layout.footer, a.homePage, pageCount(len(a.series), homePageSize))
	_ = a.drawFrame(img, true)
}

func chapterLabel(c api.Chapter) string {
	if c.Number < 0 {
		return c.Title
	}
	return formatNum(c.Number)
}

func (a *App) drawChapters() {
	layout := a.seriesLayout()
	img := newCanvas(a.w, a.h)
	button(img, layout.back, "Library", "", false, true)
	se := a.series[a.selSerie]
	ctx, cancel := context.WithTimeout(a.ctx, 10*time.Second)
	defer cancel()
	drawCover(img, layout.cover, a.loadCover(ctx, se.ID))
	uiText(img, layout.title, se.Title, 52, true, colBlack, false, 2)
	label := fmt.Sprintf("%d chapters", len(a.chapters))
	if len(a.chapters) == 1 {
		label = "1 chapter"
	}
	uiText(img, layout.count, label, 34, false, colDark, false, 1)

	resume := a.resumeChapter()
	detail := "No saved progress"
	if resume >= 0 {
		c := a.chapters[resume]
		detail = fmt.Sprintf("Chapter %s  ·  Page %d", chapterLabel(c), max(0, *c.LastScreen)+1)
	}
	button(img, layout.resume, "Resume", detail, true, resume >= 0)
	button(img, layout.restart, "Start over", "", false, len(a.chapters) > 0)
	lastDetail := ""
	if len(a.chapters) > 0 {
		lastDetail = "Start " + chapterLabel(a.chapters[len(a.chapters)-1])
	}
	button(img, layout.last, "Last chapter", lastDetail, false, len(a.chapters) > 0)

	fillRect(img, image.Rect(60, 566, a.w-60, 568), colLine)
	uiText(img, image.Rect(60, 583, a.w-60, 628), "Reading mode", 36, true, colBlack, false, 1)
	drawModes(img, layout.modes, a.mode)
	uiText(img, image.Rect(60, 790, a.w-60, 849), "Chapters", 42, true, colBlack, false, 1)

	start := a.chapterPage * chapterPageSize
	end := min(start+chapterPageSize, len(a.chapters))
	for i := start; i < end; i++ {
		c := a.chapters[i]
		r := layout.cards[i-start]
		detail := ""
		if c.LastScreen != nil {
			detail = fmt.Sprintf("Page %d", max(0, *c.LastScreen)+1)
		} else if c.Read {
			detail = "Read"
		}
		button(img, r, chapterLabel(c), detail, i == resume, true)
	}
	if len(a.chapters) == 0 {
		uiText(img, image.Rect(60, 858, a.w-60, a.h-148), "No chapters available.", 40, false, colDark, true, 1)
	}
	drawFooter(img, layout.footer, a.chapterPage, pageCount(len(a.chapters), chapterPageSize))
	_ = a.drawFrame(img, true)
}

func (a *App) toggleReaderMenu() error {
	pixels, err := a.loadScreenRGB565(a.chapterID, a.screen, a.screenLayout(a.pageMode), &a.info)
	if err != nil {
		return err
	}
	if a.menu {
		a.menu = false
		return a.drawPixels(pixels, true)
	}
	return a.drawReaderMenu(pixels)
}

func (a *App) drawReaderMenu(pixels []byte) error {
	landscape := a.info.IsLandscape(a.screen)
	w, h := a.readerSize()
	img := a.readerMenuCanvas(pixels)
	layout := a.readerMenuLayout()
	fillRect(img, image.Rect(0, 0, w, 137), colWhite)
	fillRect(img, image.Rect(0, 135, w, 138), colBlack)
	fillRect(img, image.Rect(0, h-readerMenuHeight, w, h), colWhite)
	fillRect(img, image.Rect(0, h-readerMenuHeight, w, h-readerMenuHeight+3), colBlack)
	backLabel := "Series"
	if a.fromRecents {
		backLabel = "Recents"
	}
	button(img, layout.back, backLabel, "", false, true)
	button(img, layout.close, "Close", "", false, true)
	uiText(img, image.Rect(layout.title.Min.X, layout.title.Min.Y, layout.title.Max.X, 76), a.series[a.selSerie].Title, 36, true, colBlack, true, 1)
	chapter := "Chapter " + chapterLabel(a.chapters[a.selChap])
	if a.mode == "auto" {
		for _, m := range readingModes {
			if m.id == a.pageMode {
				chapter += " · " + m.label
				break
			}
		}
	}
	uiText(img, image.Rect(layout.title.Min.X, 76, layout.title.Max.X, layout.title.Max.Y), chapter, 30, false, colDark, true, 1)
	uiText(img, layout.page, fmt.Sprintf("Page %d / %d", a.screen+1, a.info.Count), 34, true, colBlack, true, 1)
	fitLabel := "Whole page off"
	if a.cfg.FitWholePage {
		fitLabel = "Whole page on"
	}
	button(img, layout.fit, fitLabel, "", a.cfg.FitWholePage, true)
	rotateLabel := "Auto-rotate off"
	if a.cfg.AutoRotateSpreads {
		rotateLabel = "Auto-rotate on"
	}
	button(img, layout.rotate, rotateLabel, "", a.cfg.AutoRotateSpreads, true)
	label := "Contrast: Normal"
	if a.cfg.Contrast != 0 {
		label = fmt.Sprintf("Contrast %+d", a.cfg.Contrast)
	}
	button(img, layout.contrastMinus, "-", "", false, a.cfg.Contrast > config.ContrastMin)
	uiText(img, layout.contrastLabel, label, 34, true, colBlack, true, 1)
	button(img, layout.contrastPlus, "+", "", false, a.cfg.Contrast < config.ContrastMax)
	r := layout.slider
	y := (r.Min.Y + r.Max.Y) / 2
	fillRect(img, image.Rect(r.Min.X+12, y-3, r.Max.X-12, y+3), colLine)
	x := r.Min.X + 12
	if a.info.Count > 1 {
		x += a.screen * (r.Dx() - 24) / (a.info.Count - 1)
	}
	fillRect(img, image.Rect(r.Min.X+12, y-3, x+1, y+3), colBlack)
	fillRect(img, image.Rect(x-12, y-17, x+12, y+17), colBlack)
	button(img, layout.prev, "Previous chapter", "", false, a.selChap > 0)
	button(img, layout.next, "Next chapter", "", false, a.selChap+1 < len(a.chapters))
	drawModes(img, layout.modes, a.mode)
	if err := a.drawReaderFrame(fb.GrayToRGB565(img.Pix, w, h), landscape, true); err != nil {
		return err
	}
	a.menu = true
	return nil
}

func (a *App) handleReaderMenu(p image.Point) error {
	layout := a.readerMenuLayout()
	_, h := a.readerSize()
	switch {
	case p.In(layout.back):
		a.leaveReader()
	case p.In(layout.close):
		return a.toggleReaderMenu()
	case p.In(layout.fit):
		options := a.screenLayout(a.mode)
		options.WholePage = !options.WholePage
		return a.changeReaderLayout(options)
	case p.In(layout.rotate):
		options := a.screenLayout(a.mode)
		options.AutoRotate = !options.AutoRotate
		return a.changeReaderLayout(options)
	case p.In(layout.contrastMinus):
		return a.changeContrast(-1)
	case p.In(layout.contrastPlus):
		return a.changeContrast(1)
	case p.In(layout.prev):
		if a.selChap > 0 {
			return a.openReaderAt(a.selChap-1, -1)
		}
	case p.In(layout.next):
		if a.selChap+1 < len(a.chapters) {
			return a.openReaderAt(a.selChap+1, 0)
		}
	case p.In(layout.slider):
		x := max(0, min(p.X-layout.slider.Min.X-12, layout.slider.Dx()-24))
		n := (x*(a.info.Count-1) + (layout.slider.Dx()-24)/2) / (layout.slider.Dx() - 24)
		return a.jumpTo(n)
	default:
		for i, r := range layout.modes {
			if p.In(r) {
				return a.changeReaderLayout(a.screenLayout(readingModes[i].id))
			}
		}
		if p.Y >= 138 && p.Y < h-readerMenuHeight {
			return a.toggleReaderMenu()
		}
	}
	return nil
}
