package ui

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/jpeg"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"yomi-reader/yomirm/api"
	"yomi-reader/yomirm/cache"
	"yomi-reader/yomirm/config"
	"yomi-reader/yomirm/fb"
	"yomi-reader/yomirm/input"
)

type testFramebuffer struct {
	frames   int
	last     []byte
	full     bool
	region   image.Rectangle
	waveform uint32
	regions  int
}

func (f *testFramebuffer) Size() (int, int) { return 1404, 1872 }
func (f *testFramebuffer) DrawRGB565(pixels []byte, _ uint32, full bool) error {
	if len(pixels) != 1404*1872*2 {
		return fmt.Errorf("unexpected framebuffer length: %d", len(pixels))
	}
	f.frames++
	f.last, f.full = pixels, full
	return nil
}

func (f *testFramebuffer) DrawRegionRGB565(rect image.Rectangle, pixels []byte, waveform uint32) error {
	if rect.Empty() || !rect.In(image.Rect(0, 0, 1404, 1872)) || len(pixels) != rect.Dx()*rect.Dy()*2 {
		return fmt.Errorf("invalid framebuffer region: %v", rect)
	}
	f.frames++
	f.regions++
	f.region, f.waveform, f.full = rect, waveform, false
	return nil
}

func TestKeyboardUsesPartialRefreshes(t *testing.T) {
	f := &testFramebuffer{}
	a := New(config.Default(), "", nil, nil, f, nil)
	a.beginEdit("Username", "ab", false)
	if !f.full || f.regions != 0 {
		t.Fatal("opening the keyboard should perform one full refresh")
	}
	_, keysTop := a.kbGeometry()
	a.tapKeyboard(50, keysTop+kbRowH/2)
	if a.editBuf != "abq" || f.full || f.regions != 1 || f.region.Dy() > 80 || f.waveform != fb.WaveformDU {
		t.Fatalf("typing should refresh only the changed text line: %v", f.region)
	}
	actionTop, _ := a.kbGeometry()
	a.tapKeyboard(a.w*5/8, actionTop+kbActionH/2)
	if a.kbPage != kbSymbols || f.full || f.regions != 2 || f.region.Min.Y < keysTop || f.waveform != fb.WaveformGC16 {
		t.Fatalf("changing keyboard layout should refresh the keys: %v", f.region)
	}
}

func TestAutoRotateSpreadNavigation(t *testing.T) {
	portrait := new(bytes.Buffer)
	if err := jpeg.Encode(portrait, image.NewGray(image.Rect(0, 0, 1404, 1872)), nil); err != nil {
		t.Fatal(err)
	}
	landscape := new(bytes.Buffer)
	spread := image.NewGray(image.Rect(0, 0, 1872, 1404))
	for y := 0; y < spread.Bounds().Dy(); y++ {
		for x := spread.Bounds().Dx() / 2; x < spread.Bounds().Dx(); x++ {
			spread.Pix[y*spread.Stride+x] = 255
		}
	}
	if err := jpeg.Encode(landscape, spread, nil); err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /eink/chapters/{id}/screens", func(w http.ResponseWriter, r *http.Request) {
		info := api.ScreensInfo{Count: 4, Format: "manga", ReaderMode: "rtl"}
		if r.URL.Query().Get("rotate") == "auto" {
			info.Count, info.Format, info.LandscapeScreens = 3, "auto-rotate", []int{1}
		}
		json.NewEncoder(w).Encode(info)
	})
	mux.HandleFunc("GET /eink/chapters/{id}/screens/{n}", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("rotate") == "auto" && r.PathValue("n") == "1" {
			w.Write(landscape.Bytes())
			return
		}
		w.Write(portrait.Bytes())
	})
	mux.HandleFunc("PUT /eink/chapters/{id}/progress", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})
	server := httptest.NewServer(mux)
	defer server.Close()
	client, err := api.New(server.URL, "", "", "")
	if err != nil {
		t.Fatal(err)
	}
	store, err := cache.New(t.TempDir(), 0)
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.Default()
	cfg.ServerURL = server.URL
	framebuffer := &testFramebuffer{}
	cfgPath := filepath.Join(t.TempDir(), "config.json")
	a := New(cfg, cfgPath, client, store, framebuffer, nil)
	defer a.stopPrefetch()
	a.series = []api.Series{{ID: "series", Title: "Test Series", ReaderMode: "rtl"}}
	a.chapters = []api.Chapter{{ID: "chapter", Number: 1}}
	a.mode = "rtl"
	if err := a.openReaderAt(0, 2); err != nil {
		t.Fatal(err)
	}
	press := func() {
		t.Helper()
		if err := a.handle(input.Event{Kind: input.Confirm}); err != nil {
			t.Fatal(err)
		}
	}
	tap := func(p image.Point) {
		t.Helper()
		// Convert a point in the visible reading orientation to a physical tap.
		if a.info.IsLandscape(a.screen) {
			p = image.Pt(a.w-1-p.Y, p.X)
		}
		if err := a.handle(input.Event{Kind: input.Tap, X: p.X, Y: p.Y}); err != nil {
			t.Fatal(err)
		}
	}
	center := func(r image.Rectangle) image.Point {
		return image.Pt((r.Min.X+r.Max.X)/2, (r.Min.Y+r.Max.Y)/2)
	}
	press()
	tap(center(a.readerMenuLayout().rotate))
	if !cfg.AutoRotateSpreads || a.screen != 1 || a.info.Count != 3 || !a.info.IsLandscape(a.screen) || a.menu {
		t.Fatal("auto-rotate did not combine both halves of the current spread")
	}
	restored, err := config.Load(cfgPath)
	if err != nil || !restored.AutoRotateSpreads {
		t.Fatalf("auto-rotate setting did not persist: %v", err)
	}
	if w, h := a.readerSize(); w != 1872 || h != 1404 {
		t.Fatalf("landscape reader size is %dx%d", w, h)
	}
	// The landscape image has a black left half and white right half. After
	// clockwise rotation those halves occupy the physical top and bottom.
	top := ((a.h/4)*a.w + a.w/2) * 2
	bottom := ((a.h*3/4)*a.w + a.w/2) * 2
	if framebuffer.last[top] != 0 || framebuffer.last[bottom] != 255 || !framebuffer.full {
		t.Fatal("landscape pixels were not rotated to fill the physical panel")
	}
	tap(image.Pt(936, 702))
	if !a.menu {
		t.Fatal("center touch did not open the landscape menu")
	}
	tap(center(a.readerMenuLayout().close))
	if a.menu {
		t.Fatal("landscape Close button did not work")
	}
	tap(image.Pt(100, 702)) // Visual left is forward in RTL.
	if a.screen != 2 || a.info.IsLandscape(a.screen) || !framebuffer.full {
		t.Fatal("landscape page turn did not return to portrait on the following page")
	}
	tap(image.Pt(a.w-100, a.h/2)) // Right is backward in RTL.
	if a.screen != 1 || !a.info.IsLandscape(a.screen) {
		t.Fatal("returning to the previous spread did not restore landscape")
	}
	press()
	tap(center(a.readerMenuLayout().rotate))
	if cfg.AutoRotateSpreads || a.info.IsLandscape(a.screen) || a.info.Count != 4 || a.screen != 1 {
		t.Fatal("turning auto-rotate off did not resume the matching split spread")
	}
}

func TestRotateRGB565Clockwise(t *testing.T) {
	pixels := []byte{1, 11, 2, 22, 3, 33, 4, 44, 5, 55, 6, 66}
	want := []byte{4, 44, 1, 11, 5, 55, 2, 22, 6, 66, 3, 33}
	if got := rotateRGB565Clockwise(pixels, 3, 2); !bytes.Equal(got, want) {
		t.Fatalf("rotated pixels %v, want %v", got, want)
	}
}
func (f *testFramebuffer) DrawImage(_ image.Image, _ uint32, _ bool) error {
	f.frames++
	return nil
}
func (f *testFramebuffer) Clear() error { return nil }
func (f *testFramebuffer) Close() error { return nil }

type exitTestInput struct{ events chan input.Event }

func (i exitTestInput) Events(context.Context) <-chan input.Event { return i.events }
func (i exitTestInput) Close() error                              { return nil }

func TestExitButtonClosesApp(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode([]api.Series{})
	}))
	defer server.Close()
	for _, tc := range []struct {
		name, serverURL string
		exit            input.Event
	}{
		{"library", server.URL, input.Event{Kind: input.Tap, X: 150, Y: 70}},
		{"settings", "", input.Event{Kind: input.Tap, X: 100, Y: settingsTop + int(fieldExit)*settingsRowH + settingsRowH/2}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := config.Default()
			cfg.ServerURL = tc.serverURL
			client, err := api.New(tc.serverURL, "", "", "")
			if err != nil {
				t.Fatal(err)
			}
			store, err := cache.New(t.TempDir(), 0)
			if err != nil {
				t.Fatal(err)
			}
			in := exitTestInput{events: make(chan input.Event, 1)}
			in.events <- tc.exit
			a := New(cfg, filepath.Join(t.TempDir(), "config.json"), client, store, &testFramebuffer{}, in)
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			if err := a.Run(ctx); err != nil {
				t.Fatalf("tapping Exit should end the event loop: %v", err)
			}
		})
	}
}

func TestPowerButtonCancelsBlockedStartup(t *testing.T) {
	started := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(started)
		<-r.Context().Done()
	}))
	defer server.Close()
	client, err := api.New(server.URL, "", "", "")
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.Default()
	cfg.ServerURL = server.URL
	in := exitTestInput{events: make(chan input.Event, 1)}
	a := New(cfg, "", client, nil, &testFramebuffer{}, in)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- a.Run(ctx) }()
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal("library request did not start")
	}
	in.events <- input.Event{Kind: input.KeyPower}
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("power button should exit cleanly: %v", err)
		}
	case <-ctx.Done():
		t.Fatal("power button did not interrupt the blocked library request")
	}
}

func TestChapterShowsLoadingBeforeServerPreparation(t *testing.T) {
	f := &testFramebuffer{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "unavailable", http.StatusServiceUnavailable)
	}))
	defer server.Close()
	client, err := api.New(server.URL, "", "", "")
	if err != nil {
		t.Fatal(err)
	}
	a := New(config.Default(), "", client, nil, f, nil)
	a.chapters = []api.Chapter{{ID: "chapter", Number: 1}}
	if err := a.openReaderAt(0, 0); err == nil {
		t.Fatal("chapter request should fail with the server error")
	}
	if f.regions != 1 || f.region.Dy() != 192 || f.full {
		t.Fatal("chapter opening should draw a loading card even when preparation fails")
	}
}

func TestInputIdleTimeoutCancelsReader(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	source := make(chan input.Event, 1)
	events := watchInput(ctx, source, 50*time.Millisecond, cancel)
	source <- input.Event{Kind: input.KeyRight}
	select {
	case e := <-events:
		if e.Kind != input.KeyRight {
			t.Fatal("input must be forwarded while the reader is active")
		}
	case <-time.After(time.Second):
		t.Fatal("input was not forwarded")
	}
	select {
	case <-ctx.Done():
	case <-time.After(time.Second):
		t.Fatal("inactivity should cancel the reader")
	}
}

func TestLibraryNavigationAndReaderActions(t *testing.T) {
	var series []api.Series
	for i := 0; i < homePageSize+1; i++ {
		series = append(series, api.Series{ID: fmt.Sprintf("series-%d", i), Title: fmt.Sprintf("Series %d", i+1), ReaderMode: "rtl"})
	}
	var chapters []api.Chapter
	for i := 0; i < chapterPageSize+2; i++ {
		chapters = append(chapters, api.Chapter{ID: fmt.Sprintf("chapter-%d", i), Number: float64(i + 1)})
	}
	saved := 3
	chapters[4].LastScreen = &saved
	jpg := new(bytes.Buffer)
	if err := jpeg.Encode(jpg, image.NewGray(image.Rect(0, 0, 40, 60)), nil); err != nil {
		t.Fatal(err)
	}
	pageJPEG := new(bytes.Buffer)
	if err := jpeg.Encode(pageJPEG, image.NewGray(image.Rect(0, 0, 1404, 1872)), nil); err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /eink/series", func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Query().Get("tab") {
		case tabRecents:
			json.NewEncoder(w).Encode(series[:2])
		case tabUpdates:
			json.NewEncoder(w).Encode([]api.Series{series[len(series)-1], series[0]})
		default:
			json.NewEncoder(w).Encode(series)
		}
	})
	mux.HandleFunc("GET /eink/covers/{seriesId}", func(w http.ResponseWriter, r *http.Request) {
		w.Write(jpg.Bytes())
	})
	mux.HandleFunc("GET /eink/series/{id}/chapters", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(chapters)
	})
	mux.HandleFunc("PUT /eink/series/{id}/reader-mode", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("GET /eink/chapters/{id}/screens", func(w http.ResponseWriter, r *http.Request) {
		count := 5
		mode := r.URL.Query().Get("mode")
		if mode == "webtoon" {
			count = 9
		}
		if mode == "auto" {
			mode = "rtl"
		}
		if r.URL.Query().Get("fit") == "page" {
			count = 3
		}
		json.NewEncoder(w).Encode(api.ScreensInfo{Count: count, ReaderMode: mode})
	})
	mux.HandleFunc("GET /eink/chapters/{id}/screens/{n}", func(w http.ResponseWriter, r *http.Request) {
		w.Write(pageJPEG.Bytes())
	})
	mux.HandleFunc("PUT /eink/chapters/{id}/progress", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})
	server := httptest.NewServer(mux)
	defer server.Close()
	client, err := api.New(server.URL, "", "", "")
	if err != nil {
		t.Fatal(err)
	}
	store, err := cache.New(t.TempDir(), 0)
	if err != nil {
		t.Fatal(err)
	}
	framebuffer := &testFramebuffer{}
	cfg := config.Default()
	cfg.ServerURL = server.URL
	cfgPath := filepath.Join(t.TempDir(), "config.json")
	a := New(cfg, cfgPath, client, store, framebuffer, nil)
	defer a.stopPrefetch()
	if err := a.loadSeries(); err != nil {
		t.Fatal(err)
	}
	a.drawSeries()

	press := func(kind input.Kind) {
		t.Helper()
		if err := a.handle(input.Event{Kind: kind}); err != nil {
			t.Fatal(err)
		}
	}
	tap := func(r image.Rectangle) {
		t.Helper()
		if err := a.handle(input.Event{Kind: input.Tap, X: (r.Min.X + r.Max.X) / 2, Y: (r.Min.Y + r.Max.Y) / 2}); err != nil {
			t.Fatal(err)
		}
	}
	if a.homeTab != tabRecents || len(a.series) != 2 {
		t.Fatal("library did not start with the recent reading history")
	}
	tap(a.homeLayout().cards[0])
	if a.view != viewReader || a.selChap != 4 || a.screen != saved {
		t.Fatal("recents did not resume directly at the saved page")
	}
	press(input.KeyHome)
	if a.view != viewSeries || a.homeTab != tabRecents {
		t.Fatal("back did not return directly to recents")
	}
	press(input.Confirm)
	press(input.Confirm)
	tap(a.readerMenuLayout().back)
	if a.view != viewSeries || a.homeTab != tabRecents {
		t.Fatal("reader menu did not return directly to recents")
	}
	tap(a.homeLayout().tabs[1])
	if a.homeTab != tabUpdates || a.series[0].ID != series[len(series)-1].ID {
		t.Fatal("updates tab did not display recent updates")
	}
	tap(a.homeLayout().tabs[2])
	if a.homeTab != tabBrowse || len(a.series) != len(series) || a.homePage != 0 {
		t.Fatal("browse tab did not display the full catalog")
	}

	frames := framebuffer.frames
	press(input.KeyLeft)
	if a.homePage != 0 || framebuffer.frames != frames {
		t.Fatal("previous should do nothing on the first library page")
	}
	tap(a.homeLayout().footer.next)
	frames = framebuffer.frames
	press(input.KeyRight)
	if a.homePage != 1 || framebuffer.frames != frames {
		t.Fatal("next should do nothing on the final library page")
	}
	tap(a.homeLayout().cards[1])
	if a.view != viewSeries {
		t.Fatal("empty cover cell opened a series")
	}
	tap(a.homeLayout().cards[0])
	if a.view != viewChapters || a.selSerie != homePageSize {
		t.Fatal("cover on the second library page opened the wrong series")
	}
	press(input.KeyHome)
	if a.view != viewSeries || a.homePage != 1 {
		t.Fatal("returning to the library lost its page")
	}
	tap(a.homeLayout().cards[0])
	tap(a.seriesLayout().resume)
	if a.view != viewReader || a.selChap != 4 || a.screen != saved {
		t.Fatal("resume did not open the saved chapter and page")
	}
	tap(image.Rect(a.w/2-20, a.h/2-20, a.w/2+20, a.h/2+20))
	if !a.menu {
		t.Fatal("center tap did not open the reader controls")
	}
	tap(a.readerMenuLayout().modes[3])
	if a.menu || a.mode != "webtoon" || a.screen != 6 || a.info.Count != 9 {
		t.Fatalf("mode change did not preserve relative position: %+v", a)
	}
	tap(image.Rect(0, a.h-100, a.w, a.h-1))
	if a.screen != 7 {
		t.Fatal("bottom touch did not advance webtoon")
	}
	press(input.KeyHome)
	if i := a.resumeChapter(); i != 4 || *a.chapters[i].LastScreen != 7 {
		t.Fatal("series page did not update resume position")
	}
	tap(a.seriesLayout().restart)
	if a.selChap != 0 || a.screen != 0 {
		t.Fatal("start over did not open the first page")
	}
	press(input.KeyHome)
	tap(a.seriesLayout().last)
	if a.selChap != len(chapters)-1 || a.screen != 0 {
		t.Fatal("last chapter did not open its first page")
	}
	press(input.KeyHome)
	if a.chapterPage != 1 {
		t.Fatal("returning from last chapter did not show its chapter grid page")
	}
	tap(a.seriesLayout().footer.prev)
	tap(a.seriesLayout().modes[0])
	tap(a.seriesLayout().cards[2])
	if a.mode != "ltr" || a.selChap != 2 || a.screen != 0 {
		t.Fatal("selected mode or chapter grid selection was not applied")
	}
	press(input.Confirm)
	tap(a.readerMenuLayout().modes[4])
	if a.mode != "auto" || a.pageMode != "rtl" {
		t.Fatal("automatic mode did not use the server's detected reading direction")
	}
	press(input.Confirm)
	tap(a.readerMenuLayout().fit)
	if !cfg.FitWholePage || a.info.Count != 3 || a.menu || a.pageMode != "rtl" {
		t.Fatal("whole-page fit did not keep the reading direction and use the new page count")
	}
	restored, err := config.Load(cfgPath)
	if err != nil || !restored.FitWholePage {
		t.Fatalf("whole-page setting did not persist: %v", err)
	}
	if a.screenCacheKey(a.chapterID, api.ScreenLayout{Mode: a.pageMode, WholePage: true}, "vertical") == a.screenCacheKey(a.chapterID, api.ScreenLayout{Mode: a.pageMode}, "manga") {
		t.Fatal("whole pages and normal pages share a cache key")
	}
}

func TestFitImageRectPreservesAspectRatio(t *testing.T) {
	dst := image.Rect(0, 0, 1404, 1872)
	for _, tc := range []struct{ src, want image.Rectangle }{
		{image.Rect(0, 0, 600, 1200), image.Rect(234, 0, 1170, 1872)},
		{image.Rect(0, 0, 1200, 600), image.Rect(0, 585, 1404, 1287)},
		{image.Rect(0, 0, 1404, 1872), dst},
	} {
		if got := fitImageRect(dst, tc.src); got != tc.want {
			t.Fatalf("fit %v: got %v, want %v", tc.src, got, tc.want)
		}
	}
}
