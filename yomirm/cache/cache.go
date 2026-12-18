// Package cache stores downloaded e-ink screens on disk and keeps a small
// decoded RGB565 ring in memory for the reader.
package cache

import (
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// Store is a simple chapter/screen JPEG cache with optional decoded slots.
type Store struct {
	dir      string
	maxBytes int64

	mu     sync.Mutex
	mem    map[string][]byte // key -> RGB565 pixels
	order  []string
	maxMem int
}

// New creates a disk cache under dir.
func New(dir string, maxDiskBytes int64) (*Store, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	if maxDiskBytes <= 0 {
		maxDiskBytes = 200 << 20
	}
	return &Store{
		dir:      dir,
		maxBytes: maxDiskBytes,
		mem:      map[string][]byte{},
		maxMem:   4, // ~5 MiB each on rM1
	}, nil
}

func (s *Store) key(chapterID string, n int) string {
	return fmt.Sprintf("%s/%04d", chapterID, n)
}

func (s *Store) jpegPath(chapterID string, n int) string {
	return filepath.Join(s.dir, chapterID, fmt.Sprintf("%04d.jpg", n))
}

// GetJPEG returns cached JPEG bytes, or nil if missing.
func (s *Store) GetJPEG(chapterID string, n int) ([]byte, error) {
	p := s.jpegPath(chapterID, n)
	b, err := os.ReadFile(p)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	return b, nil
}

// GetFreshJPEG returns a cached image only while it is within maxAge.
// Covers can change independently of a chapter, so they expire periodically.
func (s *Store) GetFreshJPEG(chapterID string, n int, maxAge time.Duration) ([]byte, error) {
	info, err := os.Stat(s.jpegPath(chapterID, n))
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if time.Since(info.ModTime()) > maxAge {
		return nil, nil
	}
	return s.GetJPEG(chapterID, n)
}

// PutJPEG writes JPEG bytes for a screen.
func (s *Store) PutJPEG(chapterID string, n int, data []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	dir := filepath.Join(s.dir, chapterID)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp := s.jpegPath(chapterID, n) + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return err
	}
	if err := os.Rename(tmp, s.jpegPath(chapterID, n)); err != nil {
		return err
	}
	s.enforceSize()
	return nil
}

// GetDecoded returns an in-memory RGB565 buffer if present.
func (s *Store) GetDecoded(chapterID string, n int) []byte {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.mem[s.key(chapterID, n)]
}

// PutDecoded keeps a decoded RGB565 frame (evicts oldest when over maxMem).
func (s *Store) PutDecoded(chapterID string, n int, rgb565 []byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	k := s.key(chapterID, n)
	if _, ok := s.mem[k]; !ok {
		s.order = append(s.order, k)
	}
	s.mem[k] = rgb565
	for len(s.order) > s.maxMem {
		old := s.order[0]
		s.order = s.order[1:]
		delete(s.mem, old)
	}
}

func (s *Store) enforceSize() {
	// Best-effort: if over budget, remove oldest chapter dirs by mtime.
	entries, err := os.ReadDir(s.dir)
	if err != nil {
		return
	}
	var total int64
	type ent struct {
		name string
		mod  int64
		size int64
	}
	var list []ent
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		var size int64
		_ = filepath.Walk(filepath.Join(s.dir, e.Name()), func(_ string, info os.FileInfo, err error) error {
			if err == nil && !info.IsDir() {
				size += info.Size()
			}
			return nil
		})
		info, _ := e.Info()
		mod := int64(0)
		if info != nil {
			mod = info.ModTime().Unix()
		}
		list = append(list, ent{e.Name(), mod, size})
		total += size
	}
	for total > s.maxBytes && len(list) > 0 {
		oldest := 0
		for i := 1; i < len(list); i++ {
			if list[i].mod < list[oldest].mod {
				oldest = i
			}
		}
		_ = os.RemoveAll(filepath.Join(s.dir, list[oldest].name))
		total -= list[oldest].size
		list = append(list[:oldest], list[oldest+1:]...)
	}
}
