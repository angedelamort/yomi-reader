package library

import (
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"os"
	"path/filepath"
	"testing"
)

func TestFitMangaPageLetterbox(t *testing.T) {
	src := image.NewGray(image.Rect(0, 0, 700, 1000))
	for i := range src.Pix {
		src.Pix[i] = 64
	}
	out := fitMangaPage(src)
	b := out.Bounds()
	if b.Dx() != EinkWidth || b.Dy() != EinkHeight {
		t.Fatalf("size %dx%d, want %dx%d", b.Dx(), b.Dy(), EinkWidth, EinkHeight)
	}
	// Corner should stay white letterbox.
	if c, ok := out.At(0, 0).(color.Gray); !ok || c.Y != 255 {
		t.Fatalf("expected white corner, got %v", out.At(0, 0))
	}
}

func TestFitMangaPagePreservesBothEdges(t *testing.T) {
	for _, dimensions := range []image.Point{image.Pt(500, 1000), image.Pt(1000, 500)} {
		src := image.NewGray(image.Rect(0, 0, dimensions.X, dimensions.Y))
		for y := 0; y < dimensions.Y; y++ {
			v := uint8(100)
			if y < dimensions.Y/10 {
				v = 20
			} else if y >= dimensions.Y*9/10 {
				v = 200
			}
			for x := 0; x < dimensions.X; x++ {
				src.SetGray(x, y, color.Gray{Y: v})
			}
		}
		out := fitMangaPage(src).(*image.Gray)
		height := min(EinkHeight, EinkWidth*dimensions.Y/dimensions.X)
		top := (EinkHeight - height) / 2
		if got := out.GrayAt(EinkWidth/2, top+4).Y; got != 20 {
			t.Fatalf("%v: top edge was lost, got %d", dimensions, got)
		}
		if got := out.GrayAt(EinkWidth/2, top+height-5).Y; got != 200 {
			t.Fatalf("%v: bottom edge was lost, got %d", dimensions, got)
		}
	}
}

func TestCutWebtoonScreensProgress(t *testing.T) {
	h := EinkHeight*2 + 200
	strip := image.NewGray(image.Rect(0, 0, EinkWidth, h))
	for i := range strip.Pix {
		strip.Pix[i] = 200
	}
	// Uniform gap around first target so soft-cut isn't forced.
	gapY := EinkHeight - 50
	for y := gapY; y < gapY+20; y++ {
		for x := 0; x < EinkWidth; x++ {
			strip.SetGray(x, y, color.Gray{Y: 255})
		}
	}
	screens := cutWebtoonScreens(strip)
	if len(screens) < 2 {
		t.Fatalf("expected at least 2 screens, got %d", len(screens))
	}
	for i, s := range screens {
		b := s.Bounds()
		if b.Dx() != EinkWidth || b.Dy() != EinkHeight {
			t.Fatalf("screen %d size %dx%d", i, b.Dx(), b.Dy())
		}
	}
}

func TestCollapseBlankRuns(t *testing.T) {
	src := image.NewGray(image.Rect(0, 0, 10, 200))
	for y := 0; y < 200; y++ {
		v := uint8(128)
		if y >= 20 && y < 150 {
			v = 255
		}
		for x := 0; x < 10; x++ {
			src.SetGray(x, y, color.Gray{Y: v})
		}
	}
	out := collapseBlankRuns(src, 80)
	if out.Bounds().Dy() >= 200 {
		t.Fatalf("expected collapsed height, got %d", out.Bounds().Dy())
	}
	if out.Bounds().Dy() > 20+80+50 {
		t.Fatalf("collapse too weak: h=%d", out.Bounds().Dy())
	}
}

func TestInferEinkFormatHeuristic(t *testing.T) {
	if got := inferEinkFormat("webtoon", "", ""); got != EinkFormatWebtoon {
		t.Fatalf("got %s", got)
	}
	if got := inferEinkFormat("rtl", "", ""); got != EinkFormatManga {
		t.Fatalf("got %s", got)
	}
}

func TestAutoFitAndWholePageOverride(t *testing.T) {
	chapter := t.TempDir()
	for i, height := range []int{180, 180, 180, 180, 180} {
		if err := writeEinkJPEG(filepath.Join(chapter, fmt.Sprintf("%02d.jpg", i)), image.NewGray(image.Rect(0, 0, 120, height))); err != nil {
			t.Fatal(err)
		}
	}
	if got := inferEinkFormat("auto", chapter, FormatFolder); got != EinkFormatManga {
		t.Fatalf("ordinary manga should use full pages, got %s", got)
	}
	service := NewEinkService(nil, t.TempDir())
	ref := &ChapterRef{Chapter: Chapter{ID: "portrait", Format: FormatFolder}}
	if count, err := service.EnsureScreens(ref, chapter, EinkFormatManga); err != nil || count != 5 {
		t.Fatalf("expected one screen per portrait page, got %d (%v)", count, err)
	}
	// The first image is a portrait cover; the remaining images are tall strips.
	for i := 1; i < 5; i++ {
		if err := writeEinkJPEG(filepath.Join(chapter, fmt.Sprintf("%02d.jpg", i)), image.NewGray(image.Rect(0, 0, 120, 600))); err != nil {
			t.Fatal(err)
		}
	}
	if got := inferEinkFormat("auto", chapter, FormatFolder); got != EinkFormatWebtoon {
		t.Fatalf("tall strips should use Webtoon layout, got %s", got)
	}
	format := einkLayoutFormat(EinkFormatWebtoon, true, false)
	if format != EinkFormatVertical {
		t.Fatalf("whole-page override returned %q", format)
	}
	if count, err := service.EnsureScreens(ref, chapter, format); err != nil || count != 5 {
		t.Fatalf("whole-page override must preserve the five source images, got %d (%v)", count, err)
	}
}

func TestEinkReadingModeCachesAndSpreadOrder(t *testing.T) {
	chapter := t.TempDir()
	spread := image.NewGray(image.Rect(0, 0, 400, 250))
	for y := 0; y < 250; y++ {
		for x := 0; x < 400; x++ {
			v := uint8(30)
			if x >= 200 {
				v = 210
			}
			spread.SetGray(x, y, color.Gray{Y: v})
		}
	}
	if err := writeEinkJPEG(filepath.Join(chapter, "01.jpg"), spread); err != nil {
		t.Fatal(err)
	}
	service := NewEinkService(nil, t.TempDir())
	ref := &ChapterRef{Chapter: Chapter{ID: "spread", Format: FormatFolder}}
	for _, tc := range []struct {
		mode  string
		count int
		light bool
	}{
		{"rtl", 2, true},
		{"ltr", 2, false},
		{"vertical", 1, true},
		{"rtl", 2, true},
	} {
		format := inferEinkFormat(tc.mode, chapter, ref.Format)
		path, count, err := service.OpenScreen(ref, chapter, format, 0)
		if err != nil || count != tc.count {
			t.Fatalf("%s: count %d, err %v", tc.mode, count, err)
		}
		f, err := os.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		img, err := jpeg.Decode(f)
		f.Close()
		if err != nil {
			t.Fatal(err)
		}
		r, _, _, _ := img.At(EinkWidth*3/4, EinkHeight/2).RGBA()
		if (r > 128*257) != tc.light {
			t.Fatalf("%s: wrong first page order", tc.mode)
		}
	}
}

func TestAutoRotateSpreadsKeepTheWholeImage(t *testing.T) {
	for _, tc := range []struct {
		format      string
		fit, rotate bool
		want        string
	}{
		{EinkFormatManga, false, false, EinkFormatManga},
		{EinkFormatManga, false, true, EinkFormatAutoRotate},
		{EinkFormatMangaLTR, true, true, EinkFormatAutoRotate},
		{EinkFormatVertical, false, true, EinkFormatAutoRotate},
		{EinkFormatWebtoon, false, true, EinkFormatWebtoon},
		{EinkFormatWebtoon, true, true, EinkFormatAutoRotate},
	} {
		if got := einkLayoutFormat(tc.format, tc.fit, tc.rotate); got != tc.want {
			t.Fatalf("layout %v: got %s, want %s", tc, got, tc.want)
		}
	}
	chapter := t.TempDir()
	for i, dimensions := range []image.Point{image.Pt(200, 300), image.Pt(400, 240), image.Pt(200, 300)} {
		img := image.NewGray(image.Rect(0, 0, dimensions.X, dimensions.Y))
		for y := 0; y < dimensions.Y; y++ {
			for x := 0; x < dimensions.X; x++ {
				v := uint8(30)
				if x >= dimensions.X/2 {
					v = 210
				}
				img.SetGray(x, y, color.Gray{Y: v})
			}
		}
		if err := writeEinkJPEG(filepath.Join(chapter, fmt.Sprintf("%02d.jpg", i)), img); err != nil {
			t.Fatal(err)
		}
	}
	service := NewEinkService(nil, t.TempDir())
	ref := &ChapterRef{Chapter: Chapter{ID: "mixed", Format: FormatFolder}}
	if count, err := service.EnsureScreens(ref, chapter, EinkFormatManga); err != nil || count != 4 {
		t.Fatalf("split layout: expected four screens, got %d (%v)", count, err)
	}
	for range 2 { // Also verifies the cached metadata retains the rotation indices.
		meta, err := service.ensureScreens(ref, chapter, EinkFormatAutoRotate)
		if err != nil || meta.Count != 3 || len(meta.LandscapeScreens) != 1 || meta.LandscapeScreens[0] != 1 {
			t.Fatalf("auto-rotate layout: got %+v (%v)", meta, err)
		}
	}
	for i := 0; i < 3; i++ {
		path, _, err := service.OpenScreen(ref, chapter, EinkFormatAutoRotate, i)
		if err != nil {
			t.Fatal(err)
		}
		f, err := os.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		img, err := jpeg.Decode(f)
		f.Close()
		if err != nil {
			t.Fatal(err)
		}
		w, h := EinkWidth, EinkHeight
		if i == 1 {
			w, h = h, w
		}
		if img.Bounds().Dx() != w || img.Bounds().Dy() != h {
			t.Fatalf("screen %d: got bounds %v, want %dx%d", i, img.Bounds(), w, h)
		}
		if i == 1 {
			left, _, _, _ := img.At(w/4, h/2).RGBA()
			right, _, _, _ := img.At(w*3/4, h/2).RGBA()
			if left >= 128*257 || right <= 128*257 {
				t.Fatal("landscape spread did not retain both halves in their original order")
			}
		}
	}
}

func TestRowNearlyUniform(t *testing.T) {
	g := image.NewGray(image.Rect(0, 0, 8, 2))
	for x := 0; x < 8; x++ {
		g.SetGray(x, 0, color.Gray{Y: 250})
		g.SetGray(x, 1, color.Gray{Y: uint8(x * 40)})
	}
	if !rowNearlyUniform(g, 0, 12) {
		t.Fatal("row 0 should be uniform")
	}
	if rowNearlyUniform(g, 1, 12) {
		t.Fatal("row 1 should not be uniform")
	}
}

func TestEinkLibraryOrderingAndDefaultMode(t *testing.T) {
	db, err := OpenDB(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	_, err = db.Exec(`
		INSERT INTO libraries(id, name, root_path) VALUES ('visible', 'Visible', 'visible'), ('other', 'Other', 'other');
		INSERT INTO users(username, max_age_rating) VALUES ('reader', 'T'), ('someone', 'T');
		INSERT INTO library_access(library_id, username) VALUES ('visible', 'reader');
		INSERT INTO series(id, library_id, title, sort_title, normalized_title, chapter_count, age_rating, updated_at) VALUES
			('a', 'visible', 'A', 'A', 'a', 1, 'T', 1),
			('b', 'visible', 'B', 'B', 'b', 1, 'T', 2),
			('c', 'visible', 'C', 'C', 'c', 1, 'T', 3),
			('age', 'visible', 'Age Restricted', 'Age Restricted', 'age', 1, 'X', 4),
			('hidden', 'other', 'Hidden', 'Hidden', 'hidden', 1, 'T', 5);
		INSERT INTO reading_progress(username, series_id, updated_at) VALUES
			('reader', 'a', 10), ('reader', 'b', 20), ('someone', 'c', 30), ('reader', 'age', 40), ('reader', 'hidden', 50);
	`)
	if err != nil {
		t.Fatal(err)
	}
	store := NewStore(db)
	v := Viewer{Username: "reader", MaxRating: "T"}
	for i, want := range []string{"b", "a"} {
		items, err := store.ListRecentlyRead(v, i, 1)
		if err != nil || len(items) != 1 || items[0].ID != want {
			t.Fatalf("recents page %d: expected %s, got %v (%v)", i, want, items, err)
		}
	}
	items, err := store.ListRecentlyRead(v, 2, 1)
	if err != nil || len(items) != 0 {
		t.Fatalf("other users or restricted titles appeared in recents: %v (%v)", items, err)
	}
	for _, tc := range []struct{ sort, want string }{{"updated", "c"}, {"title", "a"}} {
		page, err := store.ListSeries(v, SeriesQuery{Sort: tc.sort, Limit: 3})
		if err != nil || len(page.Items) != 3 || page.Items[0].ID != tc.want {
			t.Fatalf("%s ordering: expected %s, got %v (%v)", tc.sort, tc.want, page, err)
		}
	}
	h := NewHandler(store, nil, nil)
	if mode, err := h.resolveEinkReaderMode(v.Username, "a"); err != nil || mode != "auto" {
		t.Fatalf("expected automatic tablet layout without a pinned mode, got %q (%v)", mode, err)
	}
	if mode, err := h.resolveReaderMode(v.Username, "a"); err != nil || mode != "webtoon" {
		t.Fatalf("web reader default changed, got %q (%v)", mode, err)
	}
	if err := store.SetSeriesReaderMode(v.Username, "a", "ltr"); err != nil {
		t.Fatal(err)
	}
	if mode, err := h.resolveEinkReaderMode(v.Username, "a"); err != nil || mode != "ltr" {
		t.Fatalf("pinned reading mode was ignored, got %q (%v)", mode, err)
	}
}
