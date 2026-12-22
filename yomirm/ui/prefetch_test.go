package ui

import (
	"bytes"
	"encoding/json"
	"image"
	"image/jpeg"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"yomi-reader/yomirm/api"
	"yomi-reader/yomirm/cache"
	"yomi-reader/yomirm/config"
)

func TestPrefetchPreparesFramebufferReadyPages(t *testing.T) {
	portrait := new(bytes.Buffer)
	if err := jpeg.Encode(portrait, image.NewGray(image.Rect(0, 0, 90, 120)), nil); err != nil {
		t.Fatal(err)
	}
	landscape := image.NewGray(image.Rect(0, 0, 120, 90))
	for y := 0; y < landscape.Bounds().Dy(); y++ {
		for x := landscape.Bounds().Dx() / 2; x < landscape.Bounds().Dx(); x++ {
			landscape.Pix[y*landscape.Stride+x] = 255
		}
	}
	spread := new(bytes.Buffer)
	if err := jpeg.Encode(spread, landscape, nil); err != nil {
		t.Fatal(err)
	}
	info := api.ScreensInfo{Count: 5, Format: "auto-rotate", ReaderMode: "rtl", LandscapeScreens: []int{1, 3}}
	var downloads [5]atomic.Int32
	mux := http.NewServeMux()
	mux.HandleFunc("GET /eink/chapters/{id}/screens", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(info)
	})
	mux.HandleFunc("GET /eink/chapters/{id}/screens/{n}", func(w http.ResponseWriter, r *http.Request) {
		n, err := strconv.Atoi(r.PathValue("n"))
		if err != nil || n < 0 || n >= len(downloads) {
			http.NotFound(w, r)
			return
		}
		downloads[n].Add(1)
		if info.IsLandscape(n) {
			w.Write(spread.Bytes())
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
	cfg.ServerURL, cfg.AutoRotateSpreads = server.URL, true
	framebuffer := &testFramebuffer{}
	a := New(cfg, filepath.Join(t.TempDir(), "config.json"), client, store, framebuffer, nil)
	defer a.stopPrefetch()
	a.series = []api.Series{{ID: "series", Title: "Test Series", ReaderMode: "rtl"}}
	a.chapters = []api.Chapter{{ID: "chapter", Number: 1}}
	a.mode = "rtl"
	key := a.screenCacheKey("chapter", a.screenLayout("rtl"), info.Format)
	if err := store.PutJPEG(key, 2, portrait.Bytes()); err != nil {
		t.Fatal(err)
	}
	if err := a.openReaderAt(0, 0); err != nil {
		t.Fatal(err)
	}
	worker := a.prefetchDone
	waitForFrame := func(n int) []byte {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			if p := store.GetDecoded(key, n); p != nil {
				return p
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatalf("page %d was not pre-decoded", n)
		return nil
	}
	for n := 1; n <= prefetchAhead; n++ {
		if p := waitForFrame(n); len(p) != a.w*a.h*2 {
			t.Fatalf("page %d has a %d-byte buffer", n, len(p))
		}
	}
	if downloads[1].Load() != 1 || downloads[2].Load() != 0 || downloads[3].Load() != 1 {
		t.Fatal("prefetch did not reuse the disk JPEG and download each missing image once")
	}
	prepared := waitForFrame(1)
	top := ((a.h/4)*a.w + a.w/2) * 2
	bottom := ((a.h*3/4)*a.w + a.w/2) * 2
	if prepared[top] != 0 || prepared[bottom] != 255 {
		t.Fatal("prefetched landscape frame is not in physical framebuffer orientation")
	}
	if err := a.jumpTo(1); err != nil {
		t.Fatal(err)
	}
	if &framebuffer.last[0] != &prepared[0] || downloads[1].Load() != 1 || a.prefetchDone != worker {
		t.Fatal("turning to the prefetched spread did not draw the original ready buffer and retain the prefetch worker")
	}
	menu := a.readerMenuCanvas(prepared)
	if menu.GrayAt(menu.Bounds().Dx()/4, menu.Bounds().Dy()/2).Y != 0 || menu.GrayAt(menu.Bounds().Dx()*3/4, menu.Bounds().Dy()/2).Y != 255 {
		t.Fatal("reader menu did not restore the landscape orientation")
	}
	if p := waitForFrame(4); len(p) != a.w*a.h*2 {
		t.Fatal("prefetch window did not advance after turning the page")
	}
	if store.GetDecoded(key, 0) != nil || store.GetDecoded(key, 1) == nil {
		t.Fatal("decoded frame cache did not retain the current page alongside the three upcoming pages")
	}
	a.stopPrefetch()
	select {
	case <-worker:
	default:
		t.Fatal("prefetch worker did not stop")
	}
	if err := a.toggleReaderMenu(); err != nil {
		t.Fatal(err)
	}
	r := a.readerMenuLayout().contrastPlus
	if err := a.handleReaderMenu(image.Pt((r.Min.X+r.Max.X)/2, (r.Min.Y+r.Max.Y)/2)); err != nil {
		t.Fatal(err)
	}
	if cfg.Contrast != 1 || !a.menu || a.screen != 1 || downloads[1].Load() != 1 {
		t.Fatal("contrast should retain the current screen and menu without redownloading the page")
	}
	restored, err := config.Load(a.cfgPath)
	if err != nil || restored.Contrast != 1 {
		t.Fatalf("contrast setting did not persist: %v", err)
	}
}

func TestPrefetchCrossesChapterBoundary(t *testing.T) {
	jpg := new(bytes.Buffer)
	if err := jpeg.Encode(jpg, image.NewGray(image.Rect(0, 0, 90, 120)), nil); err != nil {
		t.Fatal(err)
	}
	currentInfo := api.ScreensInfo{Count: 5, Format: "manga", ReaderMode: "rtl"}
	nextInfo := api.ScreensInfo{Count: 2, Format: "webtoon", ReaderMode: "webtoon"}
	nextStarted, releaseNext := make(chan struct{}, 1), make(chan struct{})
	var nextPreparations, nextDownloads atomic.Int32
	mux := http.NewServeMux()
	mux.HandleFunc("GET /eink/chapters/{id}/screens", func(w http.ResponseWriter, r *http.Request) {
		if r.PathValue("id") == "next" {
			nextPreparations.Add(1)
			select {
			case nextStarted <- struct{}{}:
			default:
			}
			select {
			case <-releaseNext:
			case <-r.Context().Done():
				return
			}
			json.NewEncoder(w).Encode(nextInfo)
			return
		}
		json.NewEncoder(w).Encode(currentInfo)
	})
	mux.HandleFunc("GET /eink/chapters/{id}/screens/{n}", func(w http.ResponseWriter, r *http.Request) {
		if r.PathValue("id") == "next" {
			if r.URL.Query().Get("mode") != "webtoon" {
				http.Error(w, "wrong reading mode", http.StatusBadRequest)
				return
			}
			nextDownloads.Add(1)
		}
		w.Write(jpg.Bytes())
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
	cfg.ServerURL, cfg.Contrast = server.URL, 1
	framebuffer := &testFramebuffer{}
	a := New(cfg, "", client, store, framebuffer, nil)
	defer a.stopPrefetch()
	a.chapters = []api.Chapter{{ID: "current", Number: 1}, {ID: "next", Number: 2}}
	a.mode = "auto"
	if err := a.openReaderAt(0, 0); err != nil {
		t.Fatal(err)
	}
	select {
	case <-nextStarted:
	case <-time.After(5 * time.Second):
		t.Fatal("next chapter preparation did not start upon opening the current chapter")
	}
	current := a.newScreenLoader("current", a.screenLayout("rtl"), &currentInfo, cfg.Contrast)
	next := a.newScreenLoader("next", a.screenLayout("webtoon"), &nextInfo, cfg.Contrast)
	waitForFrame := func(loader screenLoader, n int) []byte {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			if p := store.GetDecoded(loader.decodedKey, n); p != nil {
				return p
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatalf("chapter %s screen %d was not prefetched", loader.chapterID, n)
		return nil
	}
	// Current pages must continue to prefetch while the next chapter is being
	// prepared on the server.
	waitForFrame(current, 3)
	close(releaseNext)
	if err := a.jumpTo(2); err != nil {
		t.Fatal(err)
	}
	waitForFrame(next, 0)
	if store.GetDecoded(current.decodedKey, 2) == nil || store.GetDecoded(current.decodedKey, 3) == nil || store.GetDecoded(current.decodedKey, 4) == nil {
		t.Fatal("prefetch did not retain the current and remaining screens")
	}
	if err := a.jumpTo(4); err != nil {
		t.Fatal(err)
	}
	waitForFrame(next, 1)
	prepared := waitForFrame(next, 0)
	regions := framebuffer.regions
	if err := a.turn(1); err != nil {
		t.Fatal(err)
	}
	if a.selChap != 1 || a.screen != 0 || a.pageMode != "webtoon" || a.info.Count != nextInfo.Count {
		t.Fatal("chapter turn did not adopt the prefetched chapter's layout")
	}
	if &framebuffer.last[0] != &prepared[0] || framebuffer.regions != regions || nextPreparations.Load() != 1 || nextDownloads.Load() != 2 {
		t.Fatal("chapter turn did not reuse the prefetched metadata and ready frame")
	}
}

func TestAdjustContrast(t *testing.T) {
	normal := []byte{0, 64, 128, 192, 255}
	high := append([]byte(nil), normal...)
	low := append([]byte(nil), normal...)
	adjustContrast(high, 2)
	adjustContrast(low, -2)
	if high[0] != 0 || high[4] != 255 || high[1] >= normal[1] || high[3] <= normal[3] {
		t.Fatalf("high contrast should strengthen midtones and preserve endpoints: %v", high)
	}
	if low[0] != 0 || low[4] != 255 || low[1] <= normal[1] || low[3] >= normal[3] {
		t.Fatalf("low contrast should soften midtones and preserve endpoints: %v", low)
	}
}
