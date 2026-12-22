package ui

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"image/jpeg"
	"math"

	xdraw "golang.org/x/image/draw"

	"yomi-reader/yomirm/api"
	"yomi-reader/yomirm/cache"
	"yomi-reader/yomirm/fb"
)

const prefetchAhead = 3

// chapterPrefetch prepares the following chapter's layout on the server. The
// loader is published when done is closed, or remains nil if preparation fails.
type chapterPrefetch struct {
	chapterID string
	done      chan struct{}
	loader    *screenLoader
}

// screenLoader captures a chapter's layout and prepares complete physical
// framebuffer images, including the rotation of landscape spreads.
type screenLoader struct {
	client     *api.Client
	cache      *cache.Store
	chapterID  string
	key        string
	decodedKey string
	layout     api.ScreenLayout
	info       api.ScreensInfo
	w, h       int
	contrast   int
}

func (a *App) newScreenLoader(chapterID string, layout api.ScreenLayout, info *api.ScreensInfo, contrast int) screenLoader {
	key := a.screenCacheKey(chapterID, layout, info.Format)
	decodedKey := key
	if contrast != 0 {
		decodedKey = fmt.Sprintf("contrast-%d-%s", contrast, key)
	}
	return screenLoader{
		client: a.client, cache: a.cache, chapterID: chapterID,
		key: key, decodedKey: decodedKey,
		layout: layout, info: *info, w: a.w, h: a.h, contrast: contrast,
	}
}

func (a *App) loadScreenRGB565(chapterID string, n int, layout api.ScreenLayout, info *api.ScreensInfo) ([]byte, error) {
	return a.newScreenLoader(chapterID, layout, info, a.cfg.Contrast).load(a.ctx, n)
}

func (l screenLoader) load(ctx context.Context, n int) ([]byte, error) {
	var downloaded []byte
	pixels, err := l.cache.GetOrDecode(ctx, l.decodedKey, n, func() ([]byte, error) {
		jpegBytes, _ := l.cache.GetJPEG(l.key, n)
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		img, err := jpeg.Decode(bytes.NewReader(jpegBytes))
		if err != nil {
			jpegBytes, err = l.client.FetchScreen(ctx, l.chapterID, n, l.layout)
			if err != nil {
				return nil, err
			}
			img, err = jpeg.Decode(bytes.NewReader(jpegBytes))
			if err != nil {
				return nil, err
			}
			downloaded = jpegBytes
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		landscape := l.info.IsLandscape(n)
		w, h := l.w, l.h
		if landscape {
			w, h = h, w
		}
		canvas, ok := img.(*image.Gray)
		if !ok || canvas.Bounds().Dx() != w || canvas.Bounds().Dy() != h || canvas.Stride != w || len(canvas.Pix) != w*h {
			canvas = newCanvas(w, h)
			xdraw.ApproxBiLinear.Scale(canvas, fitImageRect(canvas.Bounds(), img.Bounds()), img, img.Bounds(), xdraw.Src, nil)
		}
		adjustContrast(canvas.Pix, l.contrast)
		pixels := fb.GrayToRGB565(canvas.Pix, w, h)
		if landscape {
			pixels = rotateRGB565Clockwise(pixels, w, h)
		}
		return pixels, nil
	})
	// Publish the ready frame before writing downloaded JPEG bytes to disk.
	if err == nil && downloaded != nil && ctx.Err() == nil {
		_ = l.cache.PutJPEG(l.key, n, downloaded)
	}
	return pixels, err
}

// Adjust midtones using a symmetric contrast curve that preserves pure black
// and white, including white margins in the fitted page.
func adjustContrast(gray []byte, level int) {
	if level == 0 {
		return
	}
	power := 1 + float64(level)*0.25
	var lut [256]byte
	for i := range lut {
		t := float64(i) / 255
		if t < 0.5 {
			t = 0.5 * math.Pow(2*t, power)
		} else {
			t = 1 - 0.5*math.Pow(2*(1-t), power)
		}
		lut[i] = byte(math.Round(t * 255))
	}
	for i, g := range gray {
		gray[i] = lut[g]
	}
}

func (a *App) stopPrefetch() {
	if a.cancelPrefetch != nil {
		a.cancelPrefetch()
		<-a.prefetchDone
		if a.nextChapter != nil {
			<-a.nextChapter.done
			a.nextChapter = nil
		}
		a.cancelPrefetch = nil
		a.prefetchPages, a.prefetchDone = nil, nil
	}
}

func (a *App) startPrefetch() {
	if a.cancelPrefetch == nil {
		ctx, cancel := context.WithCancel(a.ctx)
		pages, done := make(chan int, 1), make(chan struct{})
		a.cancelPrefetch, a.prefetchPages, a.prefetchDone = cancel, pages, done
		loader := a.newScreenLoader(a.chapterID, a.screenLayout(a.pageMode), &a.info, a.cfg.Contrast)
		// Connection settings may change once the reader is closed.
		client := *loader.client
		loader.client = &client
		next := a.prepareNextChapter(ctx, &client)
		a.nextChapter = next
		go func() {
			defer close(done)
			loader.prefetch(ctx, pages, next)
		}()
	}
	// Keep the same worker on page turns. Only the requested range changes,
	// so an in-flight decode can finish and be shared with the reader.
	select {
	case <-a.prefetchPages:
	default:
	}
	a.prefetchPages <- a.screen + 1
}

func (a *App) prepareNextChapter(ctx context.Context, client *api.Client) *chapterPrefetch {
	if a.selChap+1 >= len(a.chapters) {
		return nil
	}
	next := &chapterPrefetch{chapterID: a.chapters[a.selChap+1].ID, done: make(chan struct{})}
	layout, contrast := a.screenLayout(a.mode), a.cfg.Contrast
	// Server-side screen preparation can take a long time. Run it alongside
	// the current chapter's prefetch so page turns remain responsive.
	go func() {
		defer close(next.done)
		info, err := client.Screens(ctx, next.chapterID, layout)
		if err != nil || info.Count <= 0 {
			return
		}
		layout.Mode = effectivePageMode(layout.Mode, info)
		loader := a.newScreenLoader(next.chapterID, layout, info, contrast)
		loader.client = client
		next.loader = &loader
	}()
	return next
}

func (l screenLoader) prefetch(ctx context.Context, pages <-chan int, following *chapterPrefetch) {
	for {
		var from int
		select {
		case <-ctx.Done():
			return
		case from = <-pages:
		}
	window:
		for {
			// Retain the displayed frame alongside the three upcoming ones,
			// even if those pages span two chapters.
			l.cache.GetDecoded(l.decodedKey, from-1)
			for n := from; n < from+prefetchAhead; n++ {
				select {
				case <-ctx.Done():
					return
				case from = <-pages:
					continue window
				default:
				}
				loader, screen := l, n
				if n >= l.info.Count {
					if following == nil {
						break
					}
					select {
					case <-ctx.Done():
						return
					case from = <-pages:
						continue window
					case <-following.done:
					}
					screen = n - l.info.Count
					if following.loader == nil || screen >= following.loader.info.Count {
						break
					}
					loader = *following.loader
				}
				if _, err := loader.load(ctx, screen); err != nil {
					break
				}
			}
			break
		}
	}
}
