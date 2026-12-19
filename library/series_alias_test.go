package library

import (
	"image"
	"image/png"
	"os"
	"path/filepath"
	"testing"
)

func writeChapterPage(t *testing.T, dir string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(filepath.Join(dir, "1.png"))
	if err != nil {
		t.Fatal(err)
	}
	img := image.NewRGBA(image.Rect(0, 0, 4, 6))
	if err := png.Encode(f, img); err != nil {
		f.Close()
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestDisplayAliasMergesSeriesAndSurvivesRescan(t *testing.T) {
	root := t.TempDir()
	writeChapterPage(t, filepath.Join(root, "mangas", "SrcA", "One Punch Man", "Chapter 1"))
	writeChapterPage(t, filepath.Join(root, "mangas", "SrcB", "Onepunch-Man", "Chapter 2"))

	db, err := OpenDB(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	store := NewStore(db)
	lib, err := store.CreateLibrary("Test", root)
	if err != nil {
		t.Fatal(err)
	}
	sc := NewScanner(store, nil)
	if err := sc.Scan(lib, "test"); err != nil {
		t.Fatal(err)
	}

	admin := Viewer{Username: "admin", IsAdmin: true, MaxRating: RatingExplicit}
	page, err := store.ListSeries(admin, SeriesQuery{Limit: 20})
	if err != nil {
		t.Fatal(err)
	}
	if page.Total != 2 {
		t.Fatalf("before merge: %d series, want 2", page.Total)
	}

	var aliasID, keepID string
	for _, se := range page.Items {
		switch se.Title {
		case "Onepunch-Man":
			aliasID = se.ID
		case "One Punch Man":
			keepID = se.ID
		}
	}
	if aliasID == "" || keepID == "" {
		t.Fatalf("series titles = %#v", page.Items)
	}

	alias := "One Punch Man"
	if err := store.UpdateSeriesMeta(aliasID, SeriesMetaPatch{Alias: &alias}); err != nil {
		t.Fatal(err)
	}
	survivor, err := store.ApplySeriesIdentity(aliasID)
	if err != nil {
		t.Fatal(err)
	}
	if survivor != keepID {
		t.Fatalf("survivor = %s, want %s", survivor, keepID)
	}

	page, err = store.ListSeries(admin, SeriesQuery{Limit: 20})
	if err != nil {
		t.Fatal(err)
	}
	if page.Total != 1 || page.Items[0].ID != keepID {
		t.Fatalf("after merge: %+v", page.Items)
	}
	if page.Items[0].ChapterCount != 2 {
		t.Fatalf("chapter count = %d, want 2", page.Items[0].ChapterCount)
	}
	chs, err := store.ListChapters(keepID)
	if err != nil {
		t.Fatal(err)
	}
	if len(chs) != 2 {
		t.Fatalf("chapters = %d, want 2", len(chs))
	}

	if err := sc.Scan(lib, "rescan"); err != nil {
		t.Fatal(err)
	}
	page, err = store.ListSeries(admin, SeriesQuery{Limit: 20})
	if err != nil {
		t.Fatal(err)
	}
	if page.Total != 1 || page.Items[0].ChapterCount != 2 {
		t.Fatalf("after rescan: total=%d items=%+v", page.Total, page.Items)
	}
	if _, err := os.Stat(filepath.Join(root, "mangas", "SrcB", "Onepunch-Man", "Chapter 2", "1.png")); err != nil {
		t.Fatalf("folder was changed: %v", err)
	}
}

func TestMatchingTitleMergesSeries(t *testing.T) {
	root := t.TempDir()
	writeChapterPage(t, filepath.Join(root, "mangas", "SrcA", "Alpha", "Chapter 1"))
	writeChapterPage(t, filepath.Join(root, "mangas", "SrcB", "Beta", "Chapter 2"))

	db, err := OpenDB(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	store := NewStore(db)
	lib, err := store.CreateLibrary("Test", root)
	if err != nil {
		t.Fatal(err)
	}
	if err := NewScanner(store, nil).Scan(lib, "test"); err != nil {
		t.Fatal(err)
	}

	admin := Viewer{Username: "admin", IsAdmin: true, MaxRating: RatingExplicit}
	page, err := store.ListSeries(admin, SeriesQuery{Limit: 20})
	if err != nil {
		t.Fatal(err)
	}
	var betaID, alphaID string
	for _, se := range page.Items {
		if se.Title == "Beta" {
			betaID = se.ID
		}
		if se.Title == "Alpha" {
			alphaID = se.ID
		}
	}
	title := "Alpha"
	if err := store.UpdateSeriesMeta(betaID, SeriesMetaPatch{Title: &title}); err != nil {
		t.Fatal(err)
	}
	survivor, err := store.ApplySeriesIdentity(betaID)
	if err != nil {
		t.Fatal(err)
	}
	if survivor != alphaID {
		t.Fatalf("survivor = %s, want alpha %s", survivor, alphaID)
	}
}
