package library

import (
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"os"
	"path/filepath"
	"sync"
)

// reMarkable 1 panel size (physical pixels).
const (
	EinkWidth  = 1404
	EinkHeight = 1872

	// EinkPipelineVersion bumps invalidate on-disk screen caches.
	EinkPipelineVersion = 3

	einkJPEGQuality = 85
)

// Eink format labels returned to the tablet client.
const (
	EinkFormatManga      = "manga"
	EinkFormatMangaLTR   = "manga-ltr"
	EinkFormatVertical   = "vertical"
	EinkFormatWebtoon    = "webtoon"
	EinkFormatAutoRotate = "auto-rotate"
)

// EinkService prepares and caches e-ink screens for chapters.
type EinkService struct {
	store    *Store
	cacheDir string

	mu    sync.Mutex
	locks map[string]*sync.Mutex // per-chapter build locks
}

// NewEinkService creates a service that writes screens under cacheDir.
func NewEinkService(store *Store, cacheDir string) *EinkService {
	return &EinkService{
		store:    store,
		cacheDir: cacheDir,
		locks:    map[string]*sync.Mutex{},
	}
}

func (e *EinkService) chapterLock(chapterID string) *sync.Mutex {
	e.mu.Lock()
	defer e.mu.Unlock()
	if m, ok := e.locks[chapterID]; ok {
		return m
	}
	m := &sync.Mutex{}
	e.locks[chapterID] = m
	return m
}

type einkMeta struct {
	Version          int    `json:"version"`
	ChapterID        string `json:"chapterId"`
	Format           string `json:"format"`
	Count            int    `json:"count"`
	MTime            int64  `json:"mtime"`
	SizeBytes        int64  `json:"sizeBytes"`
	LandscapeScreens []int  `json:"landscapeScreens,omitempty"`
}

func (e *EinkService) chapterDir(chapterID, format string) string {
	return filepath.Join(e.cacheDir, fmt.Sprintf("v%d", EinkPipelineVersion), chapterID, format)
}

func (e *EinkService) metaPath(chapterID, format string) string {
	return filepath.Join(e.chapterDir(chapterID, format), "meta.json")
}

func (e *EinkService) screenPath(chapterID, format string, n int) string {
	return filepath.Join(e.chapterDir(chapterID, format), fmt.Sprintf("%04d.jpg", n))
}

func (e *EinkService) loadMeta(chapterID, format string) (*einkMeta, error) {
	b, err := os.ReadFile(e.metaPath(chapterID, format))
	if err != nil {
		return nil, err
	}
	var m einkMeta
	if err := json.Unmarshal(b, &m); err != nil {
		return nil, err
	}
	return &m, nil
}

func (e *EinkService) saveMeta(m *einkMeta) error {
	dir := e.chapterDir(m.ChapterID, m.Format)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	b, err := json.Marshal(m)
	if err != nil {
		return err
	}
	tmp := e.metaPath(m.ChapterID, m.Format) + ".tmp"
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, e.metaPath(m.ChapterID, m.Format))
}

func (e *EinkService) cacheValid(meta *einkMeta, ref *ChapterRef, format string) bool {
	return meta != nil &&
		meta.Version == EinkPipelineVersion &&
		meta.ChapterID == ref.ID &&
		meta.Format == format &&
		meta.MTime == ref.MTime &&
		meta.SizeBytes == ref.SizeBytes &&
		meta.Count > 0
}

// EnsureScreens builds (or reuses) the screen cache for a chapter and returns the count.
func (e *EinkService) EnsureScreens(ref *ChapterRef, chapterPath, format string) (int, error) {
	meta, err := e.ensureScreens(ref, chapterPath, format)
	if err != nil {
		return 0, err
	}
	return meta.Count, nil
}

func (e *EinkService) ensureScreens(ref *ChapterRef, chapterPath, format string) (*einkMeta, error) {
	if ref.Format == FormatPDF {
		return nil, errors.New("PDF chapters are not supported on e-ink yet")
	}
	lk := e.chapterLock(ref.ID)
	lk.Lock()
	defer lk.Unlock()

	if meta, err := e.loadMeta(ref.ID, format); err == nil && e.cacheValid(meta, ref, format) {
		return meta, nil
	}

	// Drop stale cache before rebuild.
	dir := e.chapterDir(ref.ID, format)
	_ = os.RemoveAll(dir)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}

	var screens []image.Image
	var err error
	switch format {
	case EinkFormatWebtoon:
		screens, err = buildWebtoonScreens(chapterPath, ref.Format)
	default:
		screens, err = buildMangaScreens(chapterPath, ref.Format, format)
	}
	if err != nil {
		_ = os.RemoveAll(dir)
		return nil, err
	}
	if len(screens) == 0 {
		_ = os.RemoveAll(dir)
		return nil, ErrNoPages
	}

	var landscapeScreens []int
	for i, img := range screens {
		if img.Bounds().Dx() > img.Bounds().Dy() {
			landscapeScreens = append(landscapeScreens, i)
		}
		if err := writeEinkJPEG(e.screenPath(ref.ID, format, i), img); err != nil {
			_ = os.RemoveAll(dir)
			return nil, err
		}
	}
	meta := &einkMeta{
		Version:          EinkPipelineVersion,
		ChapterID:        ref.ID,
		Format:           format,
		Count:            len(screens),
		MTime:            ref.MTime,
		SizeBytes:        ref.SizeBytes,
		LandscapeScreens: landscapeScreens,
	}
	if err := e.saveMeta(meta); err != nil {
		_ = os.RemoveAll(dir)
		return nil, err
	}
	return meta, nil
}

// OpenScreen returns an absolute path to screen n (0-based) after ensuring the cache.
func (e *EinkService) OpenScreen(ref *ChapterRef, chapterPath, format string, n int) (string, int, error) {
	count, err := e.EnsureScreens(ref, chapterPath, format)
	if err != nil {
		return "", 0, err
	}
	if n < 0 || n >= count {
		return "", count, ErrPageOutOfRange
	}
	path := e.screenPath(ref.ID, format, n)
	if _, err := os.Stat(path); err != nil {
		return "", count, err
	}
	return path, count, nil
}

func writeEinkJPEG(path string, img image.Image) error {
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	defer f.Close()
	return jpeg.Encode(f, img, &jpeg.Options{Quality: einkJPEGQuality})
}

// newGrayCanvas returns a white W×H grayscale image.
func newGrayCanvas(w, h int) *image.Gray {
	img := image.NewGray(image.Rect(0, 0, w, h))
	for i := range img.Pix {
		img.Pix[i] = 255
	}
	return img
}

func toGray(img image.Image) *image.Gray {
	b := img.Bounds()
	out := image.NewGray(image.Rect(0, 0, b.Dx(), b.Dy()))
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			out.Set(x-b.Min.X, y-b.Min.Y, color.GrayModel.Convert(img.At(x, y)))
		}
	}
	return out
}

// contrastGray stretches midtones slightly so color webtoons stay readable on 16-gray panels.
func contrastGray(g *image.Gray, factor float64) {
	if factor <= 0 {
		return
	}
	mid := 128.0
	for i, p := range g.Pix {
		v := (float64(p)-mid)*factor + mid
		if v < 0 {
			v = 0
		}
		if v > 255 {
			v = 255
		}
		g.Pix[i] = uint8(v)
	}
}
