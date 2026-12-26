package ui

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"log"
	"strings"
	"time"

	"yomi-reader/yomirm/api"
	"yomi-reader/yomirm/cache"
	"yomi-reader/yomirm/config"
	"yomi-reader/yomirm/fb"
	"yomi-reader/yomirm/input"
	"yomi-reader/yomirm/update"
)

// App is the top-level UI state machine.
type App struct {
	cfg     *config.Config
	cfgPath string
	client  *api.Client
	cache   *cache.Store
	fb      fb.Device
	in      input.Device
	ctx     context.Context
	cancel  context.CancelFunc

	w, h int

	series        []api.Series
	chapters      []api.Chapter
	selSerie      int
	selChap       int
	homeTab       string
	homePage      int
	chapterPage   int
	mode          string
	cachePrefix   string
	readSinceOpen bool
	fromRecents   bool

	view viewKind

	chapterID      string
	pageMode       string // effective reading direction of the prepared chapter
	screen         int
	info           api.ScreensInfo
	turns          int
	menu           bool
	cancelPrefetch context.CancelFunc
	prefetchPages  chan int
	prefetchDone   chan struct{}
	nextChapter    *chapterPrefetch

	// Settings / on-screen keyboard.
	settingsSel     settingsField
	settingsMsg     string
	updateMsg       string
	availableUpdate *update.Release
	editTitle       string
	editBuf         string
	editSecret      bool
	kbPage          kbPage
	kbShift         bool
	kbFrame         []byte // previous keyboard frame, only while editing
}

type viewKind int

const (
	viewSeries viewKind = iota
	viewChapters
	viewReader
	viewSettings
	viewKeyboard
)

const (
	homePageSize    = 9
	chapterPageSize = 30
	idleTimeout     = 10 * time.Minute
)

var errExit = errors.New("exit requested")

// New wires UI dependencies. cfgPath is where Save writes Settings.
func New(cfg *config.Config, cfgPath string, client *api.Client, c *cache.Store, device fb.Device, in input.Device) *App {
	w, h := device.Size()
	if cfgPath == "" {
		cfgPath = config.DefaultPath()
	}
	return &App{cfg: cfg, cfgPath: cfgPath, client: client, cache: c, fb: device, in: in, ctx: context.Background(), w: w, h: h, homeTab: tabBrowse}
}

// Run is the main event loop. Restoring xochitl is the caller's job.
func (a *App) Run(ctx context.Context) error {
	runCtx, cancel := context.WithCancel(ctx)
	a.ctx = runCtx
	a.cancel = cancel
	defer a.stopPrefetch()
	defer cancel()
	events := watchInput(runCtx, a.in.Events(runCtx), idleTimeout, cancel)
	if a.cfg.ServerURL == "" || !a.client.Configured() {
		a.openSettings("Set the yomi server URL, then Save & connect")
	} else if err := a.loadSeries(); err != nil {
		if runCtx.Err() != nil {
			return ctx.Err()
		}
		a.openSettings(err.Error())
	} else {
		a.view = viewSeries
		a.drawSeries()
	}

	for {
		if runCtx.Err() != nil {
			return ctx.Err()
		}
		select {
		case <-runCtx.Done():
			return ctx.Err()
		case e, ok := <-events:
			if !ok || runCtx.Err() != nil {
				return ctx.Err()
			}
			if err := a.handle(e); err != nil {
				var restart *update.RestartRequired
				if errors.As(err, &restart) {
					return err
				}
				if errors.Is(err, errExit) {
					log.Print("Exit requested")
					return nil
				}
				if runCtx.Err() != nil {
					return ctx.Err()
				}
				log.Printf("ui: %v", err)
				a.showError(err)
			}
		}
	}
}

// Keep the power button and inactivity timer responsive while the UI is
// waiting for the server. Cancel first, then let Run finish and release
// the input and framebuffer in the caller.
func watchInput(ctx context.Context, source <-chan input.Event, idle time.Duration, cancel context.CancelFunc) <-chan input.Event {
	events := make(chan input.Event, 32)
	go func() {
		defer close(events)
		timer := time.NewTimer(idle)
		defer timer.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-timer.C:
				log.Print("Idle timeout: returning to the stock interface")
				cancel()
				return
			case e, ok := <-source:
				if !ok || e.Kind == input.KeyPower {
					log.Print("Input ended or Power released: returning to the stock interface")
					cancel()
					return
				}
				timer.Reset(idle)
				select {
				case events <- e:
				default:
					// Keep monitoring power and idle time even if the UI is busy.
				}
			}
		}
	}()
	return events
}

func (a *App) handle(e input.Event) error {
	switch a.view {
	case viewSeries:
		return a.handleSeries(e)
	case viewChapters:
		return a.handleChapters(e)
	case viewReader:
		return a.handleReader(e)
	case viewSettings:
		return a.handleSettings(e)
	case viewKeyboard:
		return a.handleKeyboard(e)
	}
	return nil
}

func (a *App) loadSeries() error {
	if err := a.loadHomeTab(tabRecents); err != nil {
		return err
	}
	if len(a.series) == 0 {
		if err := a.loadHomeTab(tabBrowse); err != nil {
			return err
		}
	}
	sum := sha256.Sum256([]byte(a.cfg.ServerURL + "\x00" + a.cfg.Username))
	a.cachePrefix = fmt.Sprintf("%x", sum[:8])
	return nil
}

func (a *App) loadHomeTab(tab string) error {
	list, err := a.client.ListSeries(a.ctx, tab)
	if err != nil {
		return err
	}
	a.series, a.homeTab = list, tab
	a.selSerie, a.homePage = 0, 0
	return nil
}

func pageCount(total, size int) int {
	return max(1, (total+size-1)/size)
}

func (a *App) changeHomePage(delta int) {
	n := a.homePage + delta
	if n >= 0 && n < pageCount(len(a.series), homePageSize) {
		a.homePage = n
		a.selSerie = n * homePageSize
		a.drawSeries()
	}
}

func (a *App) handleSeries(e input.Event) error {
	switch e.Kind {
	case input.KeyHome:
		a.openSettings("")
	case input.KeyLeft:
		a.changeHomePage(-1)
	case input.KeyRight:
		a.changeHomePage(1)
	case input.Confirm:
		if len(a.series) > 0 {
			return a.openChapters()
		}
	case input.Tap:
		layout := a.homeLayout()
		p := eventPoint(e)
		switch {
		case p.In(layout.exit):
			return errExit
		case p.In(layout.settings):
			a.openSettings("")
		case p.In(layout.footer.prev):
			a.changeHomePage(-1)
		case p.In(layout.footer.next):
			a.changeHomePage(1)
		default:
			for i, tab := range layout.tabs {
				if p.In(tab) {
					if err := a.loadHomeTab(homeTabs[i].id); err != nil {
						return err
					}
					a.drawSeries()
					return nil
				}
			}
			for i, card := range layout.cards {
				idx := a.homePage*homePageSize + i
				if idx < len(a.series) && p.In(card) {
					a.selSerie = idx
					return a.openChapters()
				}
			}
		}
	}
	return nil
}

func (a *App) openChapters() error {
	se := a.series[a.selSerie]
	list, err := a.client.ListChapters(a.ctx, se.ID)
	if err != nil {
		return err
	}
	a.chapters = list
	a.mode = seriesMode(se)
	a.readSinceOpen = false
	a.fromRecents = false
	a.selChap, a.chapterPage = 0, 0
	if i := a.resumeChapter(); i >= 0 {
		a.selChap = i
		a.chapterPage = i / chapterPageSize
		if a.homeTab == tabRecents {
			a.fromRecents = true
			return a.resumeReader(i)
		}
	}
	a.view = viewChapters
	a.drawChapters()
	return nil
}

func (a *App) resumeChapter() int {
	for i, c := range a.chapters {
		if c.LastScreen != nil {
			return i
		}
	}
	return -1
}

func (a *App) backToHome() {
	if a.homeTab == tabRecents && a.readSinceOpen {
		if err := a.loadHomeTab(tabRecents); err != nil {
			log.Printf("refresh recents: %v", err)
		}
	}
	a.view = viewSeries
	a.drawSeries()
}

func (a *App) changeChapterPage(delta int) {
	n := a.chapterPage + delta
	if n >= 0 && n < pageCount(len(a.chapters), chapterPageSize) {
		a.chapterPage = n
		a.selChap = n * chapterPageSize
		a.drawChapters()
	}
}

func (a *App) handleChapters(e input.Event) error {
	switch e.Kind {
	case input.KeyHome:
		a.backToHome()
	case input.KeyLeft:
		a.changeChapterPage(-1)
	case input.KeyRight:
		a.changeChapterPage(1)
	case input.Confirm:
		if len(a.chapters) > 0 {
			return a.resumeReader(a.selChap)
		}
	case input.Tap:
		layout := a.seriesLayout()
		p := eventPoint(e)
		switch {
		case p.In(layout.back):
			a.backToHome()
		case p.In(layout.resume):
			if i := a.resumeChapter(); i >= 0 {
				return a.resumeReader(i)
			}
		case p.In(layout.restart):
			if len(a.chapters) > 0 {
				return a.openReaderAt(0, 0)
			}
		case p.In(layout.last):
			if len(a.chapters) > 0 {
				return a.openReaderAt(len(a.chapters)-1, 0)
			}
		case p.In(layout.footer.prev):
			a.changeChapterPage(-1)
		case p.In(layout.footer.next):
			a.changeChapterPage(1)
		default:
			for i, button := range layout.modes {
				if p.In(button) {
					if err := a.setMode(readingModes[i].id); err != nil {
						return err
					}
					a.drawChapters()
					return nil
				}
			}
			for i, card := range layout.cards {
				idx := a.chapterPage*chapterPageSize + i
				if idx < len(a.chapters) && p.In(card) {
					return a.resumeReader(idx)
				}
			}
		}
	}
	return nil
}

func (a *App) resumeReader(chapter int) error {
	screen := 0
	if a.chapters[chapter].LastScreen != nil {
		screen = max(0, *a.chapters[chapter].LastScreen)
	}
	return a.openReaderAt(chapter, screen)
}

func (a *App) setMode(mode string) error {
	if mode == a.mode {
		return nil
	}
	if err := a.client.PutReaderMode(a.ctx, a.series[a.selSerie].ID, mode); err != nil {
		return err
	}
	a.mode = mode
	a.series[a.selSerie].ReaderMode = mode
	return nil
}

// openReaderAt opens a chapter at the requested screen (-1 means the last screen).
func (a *App) openReaderAt(chapter, screen int) error {
	ch := a.chapters[chapter]
	next := a.nextChapter
	if next != nil && next.chapterID == ch.ID {
		// Skip the loading refresh when the requested frame is already prepared.
		select {
		case <-next.done:
			if next.loader != nil {
				n := chapterScreen(screen, next.loader.info.Count)
				if a.cache.GetDecoded(next.loader.decodedKey, n) != nil {
					return a.displayChapter(chapter, n, &next.loader.info, next.loader.layout.Mode)
				}
			}
		default:
		}
	}
	if err := a.drawLoading("Opening chapter…", "Chapter "+chapterLabel(ch)); err != nil {
		return err
	}
	if next != nil && next.chapterID == ch.ID {
		// Reuse any preparation already underway. Keep the page worker alive
		// until displayChapter has obtained the frame it may be decoding.
		select {
		case <-a.ctx.Done():
			return a.ctx.Err()
		case <-next.done:
			if next.loader != nil {
				n := chapterScreen(screen, next.loader.info.Count)
				return a.displayChapter(chapter, n, &next.loader.info, next.loader.layout.Mode)
			}
		}
	}
	a.stopPrefetch()
	info, err := a.client.Screens(a.ctx, ch.ID, a.screenLayout(a.mode))
	if err != nil {
		return err
	}
	if info.Count <= 0 {
		return fmt.Errorf("chapter has no reading pages")
	}
	return a.displayChapter(chapter, chapterScreen(screen, info.Count), info, effectivePageMode(a.mode, info))
}

func chapterScreen(screen, count int) int {
	if screen == -1 {
		return count - 1
	}
	return min(screen, count-1)
}

func (a *App) screenLayout(mode string) api.ScreenLayout {
	return api.ScreenLayout{Mode: mode, WholePage: a.cfg.FitWholePage, AutoRotate: a.cfg.AutoRotateSpreads}
}

func effectivePageMode(mode string, info *api.ScreensInfo) string {
	if mode != "auto" {
		return mode
	}
	if info.ReaderMode != "" && info.ReaderMode != "auto" {
		return info.ReaderMode
	}
	switch info.Format {
	case "webtoon", "vertical":
		return info.Format
	case "manga-ltr":
		return "ltr"
	default:
		return "rtl"
	}
}

func (a *App) displayChapter(chapter, screen int, info *api.ScreensInfo, mode string) error {
	ch := a.chapters[chapter]
	pixels, err := a.loadScreenRGB565(ch.ID, screen, a.screenLayout(mode), info)
	if err != nil {
		return err
	}
	if err := a.drawPixels(pixels, true); err != nil {
		return err
	}
	a.stopPrefetch()
	a.selChap = chapter
	a.chapterPage = chapter / chapterPageSize
	a.chapterID, a.screen, a.info = ch.ID, screen, *info
	a.pageMode = mode
	a.turns, a.menu = 0, false
	a.view = viewReader
	a.startPrefetch()
	a.recordProgress()
	return nil
}

func (a *App) leaveReader() {
	a.stopPrefetch()
	a.menu = false
	if a.fromRecents {
		a.backToHome()
		return
	}
	a.view = viewChapters
	a.drawChapters()
}

func (a *App) handleReader(e input.Event) error {
	next, prev := input.KeyRight, input.KeyLeft
	if a.cfg.InvertButtons {
		next, prev = prev, next
	}
	switch e.Kind {
	case input.KeyHome:
		a.leaveReader()
	case next:
		return a.turn(1)
	case prev:
		return a.turn(-1)
	case input.Confirm:
		return a.toggleReaderMenu()
	case input.Tap:
		p := a.readerPoint(eventPoint(e))
		w, h := a.readerSize()
		if a.menu {
			return a.handleReaderMenu(p)
		}
		if a.pageMode == "vertical" || a.pageMode == "webtoon" {
			if p.Y < h/3 {
				return a.turn(-1)
			}
			if p.Y >= h*2/3 {
				return a.turn(1)
			}
		} else {
			delta := 1
			if a.pageMode == "rtl" {
				delta = -1
			}
			if p.X < w/3 {
				return a.turn(-delta)
			}
			if p.X >= w*2/3 {
				return a.turn(delta)
			}
		}
		return a.toggleReaderMenu()
	}
	return nil
}

func (a *App) turn(delta int) error {
	n := a.screen + delta
	if n < 0 && a.selChap > 0 {
		return a.openReaderAt(a.selChap-1, -1)
	}
	if n >= a.info.Count && a.selChap+1 < len(a.chapters) {
		return a.openReaderAt(a.selChap+1, 0)
	}
	if n < 0 || n >= a.info.Count {
		if a.menu {
			return a.toggleReaderMenu()
		}
		return nil
	}
	return a.jumpTo(n)
}

func (a *App) jumpTo(n int) error {
	n = max(0, min(n, a.info.Count-1))
	pixels, err := a.loadScreenRGB565(a.chapterID, n, a.screenLayout(a.pageMode), &a.info)
	if err != nil {
		return err
	}
	a.turns++
	landscape := a.info.IsLandscape(n)
	full := a.menu || landscape != a.info.IsLandscape(a.screen) || (a.cfg.FullRefreshEvery > 0 && a.turns%a.cfg.FullRefreshEvery == 0)
	if err := a.drawPixels(pixels, full); err != nil {
		return err
	}
	a.screen, a.menu = n, false
	a.startPrefetch()
	a.recordProgress()
	return nil
}

func (a *App) changeReaderLayout(layout api.ScreenLayout) error {
	if layout == a.screenLayout(a.mode) {
		return a.toggleReaderMenu()
	}
	if err := a.drawLoading("Preparing layout…", "Please wait"); err != nil {
		return err
	}
	a.stopPrefetch()
	info, err := a.client.Screens(a.ctx, a.chapterID, layout)
	if err != nil {
		return err
	}
	if info.Count <= 0 {
		return fmt.Errorf("chapter has no reading pages")
	}
	screen := mapReaderScreen(a.screen, &a.info, info)
	mode := layout.Mode
	pageMode := effectivePageMode(mode, info)
	layout.Mode = pageMode
	if _, err := a.loadScreenRGB565(a.chapterID, screen, layout, info); err != nil {
		return err
	}
	if err := a.setMode(mode); err != nil {
		return err
	}
	if layout.WholePage != a.cfg.FitWholePage || layout.AutoRotate != a.cfg.AutoRotateSpreads {
		updated := *a.cfg
		updated.FitWholePage = layout.WholePage
		updated.AutoRotateSpreads = layout.AutoRotate
		if err := config.Save(a.cfgPath, &updated); err != nil {
			return err
		}
		*a.cfg = updated
	}
	return a.displayChapter(a.selChap, screen, info, pageMode)
}

func (a *App) changeContrast(delta int) error {
	level := max(config.ContrastMin, min(config.ContrastMax, a.cfg.Contrast+delta))
	if level == a.cfg.Contrast {
		return nil
	}
	a.stopPrefetch()
	loader := a.newScreenLoader(a.chapterID, a.screenLayout(a.pageMode), &a.info, level)
	pixels, err := loader.load(a.ctx, a.screen)
	if err != nil {
		a.startPrefetch()
		return err
	}
	updated := *a.cfg
	updated.Contrast = level
	if err := config.Save(a.cfgPath, &updated); err != nil {
		a.startPrefetch()
		return err
	}
	*a.cfg = updated
	a.startPrefetch()
	return a.drawReaderMenu(pixels)
}

// mapReaderScreen keeps the same source image when a spread becomes one screen
// or two. Other layout changes retain the relative chapter position.
func mapReaderScreen(screen int, old, next *api.ScreensInfo) int {
	isSplit := func(format string) bool { return format == "manga" || format == "manga-ltr" }
	if isSplit(old.Format) && next.Format == "auto-rotate" && old.Count == next.Count+len(next.LandscapeScreens) {
		for _, spread := range next.LandscapeScreens {
			if screen > spread {
				screen--
			}
		}
		return screen
	}
	if old.Format == "auto-rotate" && isSplit(next.Format) && next.Count == old.Count+len(old.LandscapeScreens) {
		index := screen
		for _, spread := range old.LandscapeScreens {
			if spread < screen {
				index++
			}
		}
		return index
	}
	if old.Count <= 1 {
		return 0
	}
	return (screen*(next.Count-1) + (old.Count-1)/2) / (old.Count - 1)
}

func (a *App) recordProgress() {
	a.readSinceOpen = true
	// Keep the resume information current when the user returns to the series.
	for i := range a.chapters {
		a.chapters[i].LastScreen = nil
		a.chapters[i].Read = a.chapters[i].Number >= 0 && a.chapters[a.selChap].Number >= 0 && a.chapters[i].Number < a.chapters[a.selChap].Number
	}
	screen := a.screen
	done := screen >= a.info.Count-1
	a.chapters[a.selChap].LastScreen = &screen
	a.chapters[a.selChap].Read = done
	// Send in display order so a late request cannot overwrite a newer page.
	if err := a.client.PutProgress(a.chapterID, screen, done); err != nil {
		log.Printf("progress: %v", err)
	}
}

func (a *App) screenCacheKey(chapterID string, layout api.ScreenLayout, format string) string {
	mode := layout.Mode
	if layout.WholePage {
		mode = "full-page"
	}
	if format == "auto-rotate" {
		mode = format
	}
	return "screen-v3-" + a.cachePrefix + "-" + mode + "-" + chapterID
}

func (a *App) showError(err error) {
	msg := err.Error()
	if strings.Contains(msg, "server") || strings.Contains(msg, "connect") ||
		strings.Contains(msg, "unauthorized") || strings.Contains(msg, "timeout") ||
		strings.Contains(msg, "no such host") || strings.Contains(msg, "connection refused") {
		a.stopPrefetch()
		a.openSettings(msg)
		return
	}
	img := newCanvas(a.w, a.h)
	drawCentered(img, a.h/2-20, "Error", colBlack)
	for i, line := range wrap(msg, 60) {
		drawCentered(img, a.h/2+20+i*48, line, colBlack)
	}
	drawCentered(img, a.h/2+170, "Home = back", colDark)
	_ = a.drawFrame(img, true)
}

func truncate(s string, n int) string {
	runes := []rune(s)
	if len(runes) <= n {
		return s
	}
	if n < 1 {
		return ""
	}
	return string(runes[:n-1]) + "…"
}

func formatNum(n float64) string {
	if n < 0 {
		return "?"
	}
	if n == float64(int(n)) {
		return fmt.Sprintf("#%d", int(n))
	}
	return fmt.Sprintf("#%g", n)
}

func wrap(s string, width int) []string {
	var lines []string
	runes := []rune(s)
	for len(runes) > width {
		lines = append(lines, string(runes[:width]))
		runes = runes[width:]
	}
	if len(runes) > 0 {
		lines = append(lines, string(runes))
	}
	return lines
}
