package cache

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
)

func TestGetOrDecodeSharesAnInFlightFrame(t *testing.T) {
	s, err := New(t.TempDir(), 0)
	if err != nil {
		t.Fatal(err)
	}
	started, release := make(chan struct{}), make(chan struct{})
	var calls atomic.Int32
	frame := []byte{1, 2, 3, 4}
	type result struct {
		pixels []byte
		err    error
	}
	results := make(chan result, 2)
	go func() {
		pixels, err := s.GetOrDecode(context.Background(), "chapter", 1, func() ([]byte, error) {
			calls.Add(1)
			close(started)
			<-release
			return frame, nil
		})
		results <- result{pixels, err}
	}()
	<-started
	go func() {
		pixels, err := s.GetOrDecode(context.Background(), "chapter", 1, func() ([]byte, error) {
			calls.Add(1)
			return frame, nil
		})
		results <- result{pixels, err}
	}()
	close(release)
	for range 2 {
		got := <-results
		if got.err != nil || len(got.pixels) != len(frame) || &got.pixels[0] != &frame[0] {
			t.Fatalf("expected the shared decoded buffer, got %v (%v)", got.pixels, got.err)
		}
	}
	if calls.Load() != 1 {
		t.Fatalf("frame decoded %d times", calls.Load())
	}
}

func TestCancelledDecodeCanBeRetried(t *testing.T) {
	s, err := New(t.TempDir(), 0)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	started, done := make(chan struct{}), make(chan error, 1)
	go func() {
		_, err := s.GetOrDecode(ctx, "chapter", 1, func() ([]byte, error) {
			close(started)
			<-ctx.Done()
			return nil, ctx.Err()
		})
		done <- err
	}()
	<-started
	cancel()
	frame := []byte{9, 8}
	pixels, err := s.GetOrDecode(context.Background(), "chapter", 1, func() ([]byte, error) {
		return frame, nil
	})
	if err != nil || len(pixels) != len(frame) || &pixels[0] != &frame[0] {
		t.Fatalf("retry failed: %v (%v)", pixels, err)
	}
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled decode returned %v", err)
	}
}

func TestDecodedCacheRetainsRecentlyUsedFrames(t *testing.T) {
	s, err := New(t.TempDir(), 0)
	if err != nil {
		t.Fatal(err)
	}
	for i := range 4 {
		s.PutDecoded("chapter", i, []byte{byte(i)})
	}
	if s.GetDecoded("chapter", 0) == nil {
		t.Fatal("first frame already evicted")
	}
	s.PutDecoded("chapter", 4, []byte{4})
	if s.GetDecoded("chapter", 0) == nil || s.GetDecoded("chapter", 1) != nil || len(s.mem) != 4 {
		t.Fatal("decoded cache did not preserve the recently accessed frame within its four-frame limit")
	}
}
