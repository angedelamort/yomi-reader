package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
)

func TestListSeriesAcrossServerPages(t *testing.T) {
	const total = 405
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		offset, _ := strconv.Atoi(r.URL.Query().Get("offset"))
		limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
		page := make([]Series, 0, limit)
		for i := offset; i < min(offset+limit, total); i++ {
			page = append(page, Series{ID: strconv.Itoa(i), Title: fmt.Sprintf("Series %d", i)})
		}
		json.NewEncoder(w).Encode(page)
	}))
	defer server.Close()
	client, err := New(server.URL, "", "", "")
	if err != nil {
		t.Fatal(err)
	}
	series, err := client.ListSeries(context.Background(), "browse")
	if err != nil {
		t.Fatal(err)
	}
	if len(series) != total {
		t.Fatalf("got %d series, want %d", len(series), total)
	}
	for i, item := range series {
		if item.ID != strconv.Itoa(i) {
			t.Fatalf("series %d has incorrect ID %s", i, item.ID)
		}
	}
}
