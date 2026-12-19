package library

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"
)

// displayMergeKey is the identity used to decide whether two series should merge.
// A non-empty alias wins over the displayed title.
func displayMergeKey(title, alias string) string {
	if a := strings.TrimSpace(alias); a != "" {
		return normalizeTitle(a)
	}
	return normalizeTitle(title)
}

// backfillMergeKeys records folder-derived keys for series that predate aliases.
func backfillMergeKeys(db *sql.DB) error {
	rows, err := db.Query(`SELECT id, library_id, normalized_title, title, alias FROM series`)
	if err != nil {
		return err
	}
	type row struct{ id, lib, norm, title, alias string }
	var series []row
	for rows.Next() {
		var r row
		if err := rows.Scan(&r.id, &r.lib, &r.norm, &r.title, &r.alias); err != nil {
			rows.Close()
			return err
		}
		series = append(series, r)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, r := range series {
		for _, key := range []string{r.norm, normalizeTitle(r.title), displayMergeKey(r.title, r.alias)} {
			if err := insertMergeKey(db, r.lib, key, r.id); err != nil {
				return err
			}
		}
	}

	lrows, err := db.Query(`SELECT sl.series_id, s.library_id, sl.local_title
		FROM series_locals sl JOIN series s ON s.id = sl.series_id`)
	if err != nil {
		return err
	}
	defer lrows.Close()
	for lrows.Next() {
		var sid, lib, local string
		if err := lrows.Scan(&sid, &lib, &local); err != nil {
			return err
		}
		if err := insertMergeKey(db, lib, normalizeTitle(local), sid); err != nil {
			return err
		}
	}
	return lrows.Err()
}

func insertMergeKey(db *sql.DB, libraryID, key, seriesID string) error {
	key = strings.TrimSpace(key)
	if key == "" || libraryID == "" || seriesID == "" {
		return nil
	}
	_, err := db.Exec(`INSERT OR IGNORE INTO series_merge_keys(library_id, key_norm, series_id) VALUES(?,?,?)`,
		libraryID, key, seriesID)
	return err
}

// SeriesLibraryID returns the library that owns a series.
func (s *Store) SeriesLibraryID(seriesID string) (string, error) {
	var lib string
	err := s.db.QueryRow(`SELECT library_id FROM series WHERE id = ?`, seriesID).Scan(&lib)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNotFound
	}
	return lib, err
}

// SeriesIDForKey returns the series claimed by a normalized folder title or alias.
func (s *Store) SeriesIDForKey(libraryID, key string) (string, error) {
	key = strings.TrimSpace(key)
	if key == "" {
		return "", nil
	}
	var id string
	err := s.db.QueryRow(`SELECT series_id FROM series_merge_keys WHERE library_id = ? AND key_norm = ?`,
		libraryID, key).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return id, err
}

// ClaimMergeKey binds key to seriesID when the key is free or already owned by it.
// It reports the current owner.
func (s *Store) ClaimMergeKey(libraryID, key, seriesID string) (string, error) {
	key = strings.TrimSpace(key)
	if key == "" {
		return seriesID, nil
	}
	if err := insertMergeKey(s.db, libraryID, key, seriesID); err != nil {
		return "", err
	}
	return s.SeriesIDForKey(libraryID, key)
}

// MergeKeyMap returns every merge key in a library.
func (s *Store) MergeKeyMap(libraryID string) (map[string]string, error) {
	rows, err := s.db.Query(`SELECT key_norm, series_id FROM series_merge_keys WHERE library_id = ?`, libraryID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var key, id string
		if err := rows.Scan(&key, &id); err != nil {
			return nil, err
		}
		out[key] = id
	}
	return out, rows.Err()
}

// LocalPathOwners maps series folder paths to their series id.
func (s *Store) LocalPathOwners(libraryID string) (map[string]string, error) {
	rows, err := s.db.Query(`SELECT sl.fs_path, sl.series_id FROM series_locals sl
		JOIN series s ON s.id = sl.series_id WHERE s.library_id = ?`, libraryID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var path, id string
		if err := rows.Scan(&path, &id); err != nil {
			return nil, err
		}
		out[path] = id
	}
	return out, rows.Err()
}

// SeriesNorms maps series id to normalized_title for a library.
func (s *Store) SeriesNorms(libraryID string) (map[string]string, error) {
	rows, err := s.db.Query(`SELECT id, normalized_title FROM series WHERE library_id = ?`, libraryID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var id, norm string
		if err := rows.Scan(&id, &norm); err != nil {
			return nil, err
		}
		out[id] = norm
	}
	return out, rows.Err()
}

// ApplySeriesIdentity stores the display alias, then merges this series into
// another one in the same library when their display title or alias matches.
// The returned id is the surviving series.
func (s *Store) ApplySeriesIdentity(seriesID string) (string, error) {
	var libraryID, title, alias string
	err := s.db.QueryRow(`SELECT library_id, title, alias FROM series WHERE id = ?`, seriesID).
		Scan(&libraryID, &title, &alias)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNotFound
	}
	if err != nil {
		return "", err
	}
	alias = strings.TrimSpace(alias)
	if alias != "" && title != alias {
		title = alias
		if _, err := s.db.Exec(`UPDATE series SET title = ?, sort_title = ?, alias = ?, meta_locked = 1, updated_at = ? WHERE id = ?`,
			title, sortTitle(title), alias, nowUnix(), seriesID); err != nil {
			return "", err
		}
	}

	key := displayMergeKey(title, alias)
	other, err := s.findDisplayMatch(libraryID, key, seriesID)
	if err != nil {
		return "", err
	}
	survivor := seriesID
	if other != "" {
		if err := s.MergeSeries(other, seriesID); err != nil {
			return "", err
		}
		survivor = other
	}
	if err := s.registerSeriesKeys(survivor); err != nil {
		return "", err
	}
	return survivor, nil
}

func (s *Store) findDisplayMatch(libraryID, key, selfID string) (string, error) {
	if key == "" {
		return "", nil
	}
	if owner, err := s.SeriesIDForKey(libraryID, key); err != nil {
		return "", err
	} else if owner != "" && owner != selfID {
		return owner, nil
	}
	rows, err := s.db.Query(`SELECT id, title, alias FROM series WHERE library_id = ? AND id != ?`, libraryID, selfID)
	if err != nil {
		return "", err
	}
	defer rows.Close()
	for rows.Next() {
		var id, title, alias string
		if err := rows.Scan(&id, &title, &alias); err != nil {
			return "", err
		}
		if displayMergeKey(title, alias) == key {
			return id, nil
		}
	}
	return "", rows.Err()
}

func (s *Store) registerSeriesKeys(seriesID string) error {
	var libraryID, title, alias, norm string
	err := s.db.QueryRow(`SELECT library_id, title, alias, normalized_title FROM series WHERE id = ?`, seriesID).
		Scan(&libraryID, &title, &alias, &norm)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	keys := []string{norm, normalizeTitle(title), displayMergeKey(title, alias)}
	rows, err := s.db.Query(`SELECT local_title FROM series_locals WHERE series_id = ?`, seriesID)
	if err != nil {
		return err
	}
	for rows.Next() {
		var local string
		if err := rows.Scan(&local); err != nil {
			rows.Close()
			return err
		}
		keys = append(keys, normalizeTitle(local))
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, key := range keys {
		owner, err := s.ClaimMergeKey(libraryID, key, seriesID)
		if err != nil {
			return err
		}
		if owner != "" && owner != seriesID {
			return fmt.Errorf("%w: merge key %q belongs to another series", ErrBadRequest, key)
		}
	}
	return nil
}

// MergeSeries absorbs absorbID into keepID. Folders stay on disk; catalog rows,
// progress, favorites and reader preferences move to the surviving series.
func (s *Store) MergeSeries(keepID, absorbID string) error {
	if keepID == "" || absorbID == "" || keepID == absorbID {
		return fmt.Errorf("%w: cannot merge a series into itself", ErrBadRequest)
	}
	var keepLib, absorbLib string
	if err := s.db.QueryRow(`SELECT library_id FROM series WHERE id = ?`, keepID).Scan(&keepLib); errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	} else if err != nil {
		return err
	}
	if err := s.db.QueryRow(`SELECT library_id FROM series WHERE id = ?`, absorbID).Scan(&absorbLib); errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	} else if err != nil {
		return err
	}
	if keepLib != absorbLib {
		return fmt.Errorf("%w: series belong to different libraries", ErrBadRequest)
	}

	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	if _, err := tx.Exec(`UPDATE series_locals SET series_id = ? WHERE series_id = ?`, keepID, absorbID); err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE chapters SET series_id = ? WHERE series_id = ?`, keepID, absorbID); err != nil {
		return err
	}
	if _, err := tx.Exec(`INSERT OR IGNORE INTO series_merge_keys(library_id, key_norm, series_id)
		SELECT library_id, key_norm, ? FROM series_merge_keys WHERE series_id = ?`, keepID, absorbID); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM series_merge_keys WHERE series_id = ?`, absorbID); err != nil {
		return err
	}

	if _, err := tx.Exec(`INSERT OR IGNORE INTO favorites(username, series_id, created_at)
		SELECT username, ?, created_at FROM favorites WHERE series_id = ?`, keepID, absorbID); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM favorites WHERE series_id = ?`, absorbID); err != nil {
		return err
	}

	if _, err := tx.Exec(`INSERT OR IGNORE INTO series_preferences(username, series_id, reader_mode)
		SELECT username, ?, reader_mode FROM series_preferences WHERE series_id = ?`, keepID, absorbID); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM series_preferences WHERE series_id = ?`, absorbID); err != nil {
		return err
	}

	if err := mergeProgress(tx, keepID, absorbID); err != nil {
		return err
	}

	var keepAge, absorbAge string
	var keepLocked int
	if err := tx.QueryRow(`SELECT age_rating, age_locked FROM series WHERE id = ?`, keepID).Scan(&keepAge, &keepLocked); err != nil {
		return err
	}
	if err := tx.QueryRow(`SELECT age_rating FROM series WHERE id = ?`, absorbID).Scan(&absorbAge); err != nil {
		return err
	}
	if keepLocked == 0 {
		keepAge = maxRating(normalizeRatingOr(keepAge, RatingTeen), normalizeRatingOr(absorbAge, RatingTeen))
	}

	var chapterCount int
	if err := tx.QueryRow(`SELECT COUNT(DISTINCT CASE WHEN number >= 0 THEN number END)
		+ COALESCE(SUM(CASE WHEN number < 0 THEN 1 ELSE 0 END), 0) FROM chapters WHERE series_id = ?`, keepID).
		Scan(&chapterCount); err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE series SET age_rating = ?, chapter_count = ?, updated_at = ? WHERE id = ?`,
		keepAge, chapterCount, nowUnix(), keepID); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM series WHERE id = ?`, absorbID); err != nil {
		return err
	}
	return tx.Commit()
}

func mergeProgress(tx *sql.Tx, keepID, absorbID string) error {
	rows, err := tx.Query(`SELECT username, chapter_id, chapter_number, page_index, scroll_ratio, completed, updated_at
		FROM reading_progress WHERE series_id = ?`, absorbID)
	if err != nil {
		return err
	}
	type prog struct {
		user, chapter  string
		number, scroll float64
		page           int
		completed      int
		updated        int64
	}
	var list []prog
	for rows.Next() {
		var p prog
		if err := rows.Scan(&p.user, &p.chapter, &p.number, &p.page, &p.scroll, &p.completed, &p.updated); err != nil {
			rows.Close()
			return err
		}
		list = append(list, p)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, p := range list {
		var keepUpdated int64
		err := tx.QueryRow(`SELECT updated_at FROM reading_progress WHERE username = ? AND series_id = ?`,
			p.user, keepID).Scan(&keepUpdated)
		switch {
		case errors.Is(err, sql.ErrNoRows):
			if _, err := tx.Exec(`UPDATE reading_progress SET series_id = ? WHERE username = ? AND series_id = ?`,
				keepID, p.user, absorbID); err != nil {
				return err
			}
		case err != nil:
			return err
		case p.updated > keepUpdated:
			if _, err := tx.Exec(`DELETE FROM reading_progress WHERE username = ? AND series_id = ?`, p.user, keepID); err != nil {
				return err
			}
			if _, err := tx.Exec(`UPDATE reading_progress SET series_id = ? WHERE username = ? AND series_id = ?`,
				keepID, p.user, absorbID); err != nil {
				return err
			}
		default:
			if _, err := tx.Exec(`DELETE FROM reading_progress WHERE username = ? AND series_id = ?`, p.user, absorbID); err != nil {
				return err
			}
		}
	}
	return nil
}
