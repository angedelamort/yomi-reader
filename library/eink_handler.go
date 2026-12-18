package library

import (
	"errors"
	"net/http"
	"strconv"
)

// SetEink attaches the e-ink screen service (optional until wired in main).
func (h *Handler) SetEink(e *EinkService) { h.eink = e }

// EinkSeriesItem is one series in GET /eink/series.
type EinkSeriesItem struct {
	ID         string `json:"id"`
	Title      string `json:"title"`
	Format     string `json:"format"` // manga | webtoon
	ReaderMode string `json:"readerMode"`
}

// EinkChapterItem is one chapter in GET /eink/series/{id}/chapters.
type EinkChapterItem struct {
	ID         string  `json:"id"`
	Number     float64 `json:"number"`
	Title      string  `json:"title"`
	Read       bool    `json:"read"`
	LastScreen *int    `json:"lastScreen,omitempty"`
	PageCount  int     `json:"pageCount"`
}

func (h *Handler) requireEink(w http.ResponseWriter) bool {
	if h.eink == nil {
		writeErr(w, http.StatusServiceUnavailable, "e-ink API is not configured")
		return false
	}
	return true
}

// The tablet can infer a layout from the source page dimensions when no mode
// is pinned. The web reader keeps its existing default behavior.
func (h *Handler) resolveEinkReaderMode(username, seriesID string) (string, error) {
	mode, err := h.store.GetSeriesReaderMode(username, seriesID)
	if err != nil {
		return "", err
	}
	if ValidReaderModes[mode] {
		return mode, nil
	}
	def, _ := h.store.GetSetting(SettingDefaultReaderMode, "auto")
	if ValidReaderModes[def] {
		return def, nil
	}
	return "auto", nil
}

func (h *Handler) einkFormatFor(username string, se *Series, chapterPath, format, requestedMode string) (string, error) {
	if ValidReaderModes[requestedMode] {
		return inferEinkFormat(requestedMode, chapterPath, format), nil
	}
	mode, err := h.resolveEinkReaderMode(username, se.ID)
	if err != nil {
		return "", err
	}
	return inferEinkFormat(mode, chapterPath, format), nil
}

func einkLayoutFormat(format string, wholePage, autoRotate bool) string {
	// A paged layout can rotate a spread before it is split or resized.
	if autoRotate && (wholePage || format != EinkFormatWebtoon) {
		return EinkFormatAutoRotate
	}
	if wholePage {
		return EinkFormatVertical
	}
	return format
}

// EinkListSeries returns series visible to the user with an inferred e-ink format.
func (h *Handler) EinkListSeries(w http.ResponseWriter, r *http.Request) {
	if !h.requireEink(w) {
		return
	}
	v, ok := h.viewer(w, r)
	if !ok {
		return
	}
	limit := 200
	if n, err := strconv.Atoi(r.URL.Query().Get("limit")); err == nil && n > 0 && n <= 2000 {
		limit = n
	}
	offset := queryInt(r, "offset", 0)
	var items []*Series
	var err error
	if r.URL.Query().Get("tab") == "recents" {
		items, err = h.store.ListRecentlyRead(v, offset, limit)
	} else {
		sort, order := "title", "asc"
		if r.URL.Query().Get("tab") == "updates" {
			sort, order = "updated", "desc"
		}
		var page *SeriesPage
		page, err = h.store.ListSeries(v, SeriesQuery{
			Q: r.URL.Query().Get("q"), Sort: sort, Order: order, Offset: offset, Limit: limit,
		})
		if err == nil {
			items = page.Items
		}
	}
	if err != nil {
		h.internalErr(w, err)
		return
	}
	out := make([]EinkSeriesItem, 0, len(items))
	for _, se := range items {
		mode, err := h.resolveEinkReaderMode(v.Username, se.ID)
		if err != nil {
			h.internalErr(w, err)
			return
		}
		format := EinkFormatManga
		if mode == "webtoon" {
			format = EinkFormatWebtoon
		}
		out = append(out, EinkSeriesItem{ID: se.ID, Title: se.Title, Format: format, ReaderMode: mode})
	}
	writeJSONOK(w, out)
}

// EinkListChapters returns chapters with read state and last e-ink screen when known.
func (h *Handler) EinkListChapters(w http.ResponseWriter, r *http.Request) {
	if !h.requireEink(w) {
		return
	}
	v, ok := h.viewer(w, r)
	if !ok {
		return
	}
	se, err := h.store.GetSeries(v, r.PathValue("id"))
	if errors.Is(err, ErrNotFound) {
		writeErr(w, http.StatusNotFound, "series not found")
		return
	}
	if err != nil {
		h.internalErr(w, err)
		return
	}
	all, err := h.store.ListChaptersEffective(se.ID)
	if err != nil {
		h.internalErr(w, err)
		return
	}
	merged := MergeChapters(all)
	prog, err := h.store.GetProgress(v.Username, se.ID)
	if err != nil {
		h.internalErr(w, err)
		return
	}

	out := make([]EinkChapterItem, 0, len(merged))
	for _, c := range merged {
		chapterDisplayTitle(c)
		item := EinkChapterItem{
			ID: c.ID, Number: c.Number, Title: c.Title, PageCount: c.PageCount,
		}
		if prog != nil {
			if prog.ChapterID == c.ID {
				screen := prog.PageIndex
				item.LastScreen = &screen
				item.Read = prog.Completed
			} else if c.Number >= 0 && prog.ChapterNumber >= 0 && c.Number < prog.ChapterNumber {
				item.Read = true
			} else if prog.Completed && c.Number >= 0 && c.Number <= prog.ChapterNumber {
				item.Read = true
			}
		}
		out = append(out, item)
	}
	writeJSONOK(w, out)
}

// EinkScreensCount ensures screens are prepared and returns {count}.
func (h *Handler) EinkScreensCount(w http.ResponseWriter, r *http.Request) {
	if !h.requireEink(w) {
		return
	}
	ref, full, v, ok := h.loadChapter(w, r)
	if !ok {
		return
	}
	se, err := h.store.GetSeries(v, ref.SeriesID)
	if err != nil {
		h.internalErr(w, err)
		return
	}
	query := r.URL.Query()
	format, err := h.einkFormatFor(v.Username, se, full, ref.Format, query.Get("mode"))
	if err != nil {
		h.internalErr(w, err)
		return
	}
	readerMode := einkModeForFormat(format)
	format = einkLayoutFormat(format, query.Get("fit") == "page", query.Get("rotate") == "auto")
	meta, err := h.eink.ensureScreens(ref, full, format)
	if err != nil {
		h.archiveError(w, err)
		return
	}
	writeJSONOK(w, map[string]any{"count": meta.Count, "format": format, "readerMode": readerMode,
		"width": EinkWidth, "height": EinkHeight, "landscapeScreens": meta.LandscapeScreens})
}

func einkModeForFormat(format string) string {
	switch format {
	case EinkFormatMangaLTR:
		return "ltr"
	case EinkFormatVertical:
		return "vertical"
	case EinkFormatWebtoon:
		return "webtoon"
	default:
		return "rtl"
	}
}

// EinkScreen serves a prepared screen image (JPEG grayscale).
func (h *Handler) EinkScreen(w http.ResponseWriter, r *http.Request) {
	if !h.requireEink(w) {
		return
	}
	ref, full, v, ok := h.loadChapter(w, r)
	if !ok {
		return
	}
	n, err := strconv.Atoi(r.PathValue("n"))
	if err != nil || n < 0 {
		writeErr(w, http.StatusBadRequest, "invalid screen number")
		return
	}
	se, err := h.store.GetSeries(v, ref.SeriesID)
	if err != nil {
		h.internalErr(w, err)
		return
	}
	query := r.URL.Query()
	format, err := h.einkFormatFor(v.Username, se, full, ref.Format, query.Get("mode"))
	if err != nil {
		h.internalErr(w, err)
		return
	}
	format = einkLayoutFormat(format, query.Get("fit") == "page", query.Get("rotate") == "auto")
	path, count, err := h.eink.OpenScreen(ref, full, format, n)
	if errors.Is(err, ErrPageOutOfRange) {
		writeErr(w, http.StatusNotFound, "screen out of range")
		return
	}
	if err != nil {
		h.archiveError(w, err)
		return
	}
	etag := `W/"eink-` + strconv.Itoa(EinkPipelineVersion) + `-` + ref.ID + `-` + format + `-` + strconv.Itoa(n) + `-` + strconv.FormatInt(ref.MTime, 10) + `-` + strconv.Itoa(count) + `"`
	if match := r.Header.Get("If-None-Match"); match != "" && match == etag {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	w.Header().Set("Content-Type", "image/jpeg")
	w.Header().Set("Cache-Control", "private, max-age=86400")
	w.Header().Set("ETag", etag)
	w.Header().Set("X-Eink-Screen-Count", strconv.Itoa(count))
	http.ServeFile(w, r, path)
}

// EinkPutSeriesReaderMode additionally allows automatic page detection.
func (h *Handler) EinkPutSeriesReaderMode(w http.ResponseWriter, r *http.Request) {
	h.putSeriesReaderMode(w, r, true)
}

// EinkPutProgress stores the current screen index for a chapter (as progress.pageIndex).
func (h *Handler) EinkPutProgress(w http.ResponseWriter, r *http.Request) {
	if !h.requireEink(w) {
		return
	}
	ref, _, v, ok := h.loadChapter(w, r)
	if !ok {
		return
	}
	var in struct {
		Screen    int  `json:"screen"`
		Completed bool `json:"completed"`
	}
	if !decodeJSON(w, r, &in) {
		return
	}
	if in.Screen < 0 {
		in.Screen = 0
	}
	// Optional completed flag; also mark complete when client says so.
	p := &Progress{
		SeriesID:      ref.SeriesID,
		ChapterID:     ref.ID,
		ChapterNumber: ref.Number,
		PageIndex:     in.Screen,
		ScrollRatio:   0,
		Completed:     in.Completed,
	}
	if err := h.store.PutProgress(v.Username, p); err != nil {
		h.internalErr(w, err)
		return
	}
	writeJSONOK(w, map[string]any{
		"chapterId": ref.ID,
		"screen":    in.Screen,
		"completed": in.Completed,
	})
}
