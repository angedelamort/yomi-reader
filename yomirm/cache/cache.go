// Package cache stores downloaded e-ink screens on disk and keeps a small
// decoded RGB565 ring in memory for the reader.
package cache

import (
	"context"
	"errors"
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

	diskMu   sync.Mutex
	mu       sync.Mutex
	mem      map[string][]byte // key -> RGB565 pixels
	order    []string
	maxMem   int
	decoding map[string]*decodedLoad
}

type decodedLoad struct {
	done   chan struct{}
	pixels []byte
	err    error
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
		maxMem:   4, // current page + three upcoming pages, ~5 MiB each on rM1
		decoding: map[string]*decodedLoad{},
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
	s.diskMu.Lock()
	defer s.diskMu.Unlock()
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
	k := s.key(chapterID, n)
	pixels := s.mem[k]
	if pixels != nil {
		s.touchDecodedLocked(k)
	}
	return pixels
}

// PutDecoded keeps a decoded RGB565 frame (evicts least recently used when over maxMem).
func (s *Store) PutDecoded(chapterID string, n int, rgb565 []byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.putDecodedLocked(s.key(chapterID, n), rgb565)
}

func (s *Store) touchDecodedLocked(key string) {
	for i, k := range s.order {
		if k == key {
			copy(s.order[i:], s.order[i+1:])
			s.order = s.order[:len(s.order)-1]
			break
		}
	}
	s.order = append(s.order, key)
}

func (s *Store) putDecodedLocked(k string, rgb565 []byte) {
	s.mem[k] = rgb565
	s.touchDecodedLocked(k)
	for len(s.order) > s.maxMem {
		old := s.order[0]
		s.order = s.order[1:]
		delete(s.mem, old)
	}
}

// GetOrDecode shares a frame preparation between the reader and its prefetcher.
// A reader arriving during a background decode can use that result immediately.
func (s *Store) GetOrDecode(ctx context.Context, chapterID string, n int, decode func() ([]byte, error)) ([]byte, error) {
	k := s.key(chapterID, n)
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		s.mu.Lock()
		if pixels := s.mem[k]; pixels != nil {
			s.touchDecodedLocked(k)
			s.mu.Unlock()
			return pixels, nil
		}
		if pending := s.decoding[k]; pending != nil {
			s.mu.Unlock()
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-pending.done:
				if err := ctx.Err(); err != nil {
					return nil, err
				}
				if errors.Is(pending.err, context.Canceled) || errors.Is(pending.err, context.DeadlineExceeded) {
					continue
				}
				if pending.err == nil {
					s.PutDecoded(chapterID, n, pending.pixels)
				}
				return pending.pixels, pending.err
			}
		}
		pending := &decodedLoad{done: make(chan struct{})}
		s.decoding[k] = pending
		s.mu.Unlock()

		pixels, err := decode()
		if ctxErr := ctx.Err(); ctxErr != nil {
			pixels, err = nil, ctxErr
		}
		s.mu.Lock()
		if err == nil {
			s.putDecodedLocked(k, pixels)
		}
		pending.pixels, pending.err = pixels, err
		delete(s.decoding, k)
		close(pending.done)
		s.mu.Unlock()
		return pixels, err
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
