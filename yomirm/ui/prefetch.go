package ui

import (
	"bytes"
	"context"
	"image"
	"image/jpeg"

	xdraw "golang.org/x/image/draw"

	"yomi-reader/yomirm/api"
	"yomi-reader/yomirm/cache"
	"yomi-reader/yomirm/fb"
)

const prefetchAhead = 3

// screenLoader captures a chapter's layout and prepares complete physical
// framebuffer images, including the rotation of landscape spreads.
type screenLoader struct {
	client    *api.Client
	cache     *cache.Store
	chapterID string
	key       string
	layout    api.ScreenLayout
	info      api.ScreensInfo
	w, h      int
}

func (a *App) newScreenLoader(chapterID string, layout api.ScreenLayout, info *api.ScreensInfo) screenLoader {
	return screenLoader{
		client: a.client, cache: a.cache, chapterID: chapterID,
		key:    a.screenCacheKey(chapterID, layout, info.Format),
		layout: layout, info: *info, w: a.w, h: a.h,
	}
}

func (a *App) loadScreenRGB565(chapterID string, n int, layout api.ScreenLayout, info *api.ScreensInfo) ([]byte, error) {
	return a.newScreenLoader(chapterID, layout, info).load(context.Background(), n)
}

func (l screenLoader) load(ctx context.Context, n int) ([]byte, error) {
	var downloaded []byte
	pixels, err := l.cache.GetOrDecode(ctx, l.key, n, func() ([]byte, error) {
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

func (a *App) stopPrefetch() {
	if a.cancelPrefetch != nil {
		a.cancelPrefetch()
		<-a.prefetchDone
		a.cancelPrefetch = nil
		a.prefetchPages, a.prefetchDone = nil, nil
	}
}

func (a *App) startPrefetch() {
	if a.cancelPrefetch == nil {
		ctx, cancel := context.WithCancel(context.Background())
		pages, done := make(chan int, 1), make(chan struct{})
		a.cancelPrefetch, a.prefetchPages, a.prefetchDone = cancel, pages, done
		loader := a.newScreenLoader(a.chapterID, a.screenLayout(a.pageMode), &a.info)
		// Connection settings may change once the reader is closed.
		client := *loader.client
		loader.client = &client
		go func() {
			defer close(done)
			loader.prefetch(ctx, pages)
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

func (l screenLoader) prefetch(ctx context.Context, pages <-chan int) {
	for {
		var from int
		select {
		case <-ctx.Done():
			return
		case from = <-pages:
		}
		// Retain the displayed frame alongside the three upcoming ones.
		l.cache.GetDecoded(l.key, from-1)
		next, end := from, min(from+prefetchAhead, l.info.Count)
		for next < end {
			select {
			case <-ctx.Done():
				return
			case from = <-pages:
				l.cache.GetDecoded(l.key, from-1)
				next, end = from, min(from+prefetchAhead, l.info.Count)
				continue
			default:
			}
			if _, err := l.load(ctx, next); err != nil {
				break
			}
			next++
		}
	}
}
