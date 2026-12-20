// Package api is the HTTP client for yomi's /eink endpoints.
package api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path"
	"slices"
	"strconv"
	"time"
)

// Series is one catalog entry from GET /eink/series.
type Series struct {
	ID         string `json:"id"`
	Title      string `json:"title"`
	Format     string `json:"format"`
	ReaderMode string `json:"readerMode"`
}

// Chapter is one chapter from GET /eink/series/{id}/chapters.
type Chapter struct {
	ID         string  `json:"id"`
	Number     float64 `json:"number"`
	Title      string  `json:"title"`
	Read       bool    `json:"read"`
	LastScreen *int    `json:"lastScreen"`
	PageCount  int     `json:"pageCount"`
}

// ScreensInfo is GET /eink/chapters/{id}/screens.
type ScreensInfo struct {
	Count            int    `json:"count"`
	Format           string `json:"format"`
	ReaderMode       string `json:"readerMode"`
	Width            int    `json:"width"`
	Height           int    `json:"height"`
	LandscapeScreens []int  `json:"landscapeScreens"`
}

func (i *ScreensInfo) IsLandscape(screen int) bool {
	return slices.Contains(i.LandscapeScreens, screen)
}

// ScreenLayout selects the server's page preparation options.
type ScreenLayout struct {
	Mode       string
	WholePage  bool
	AutoRotate bool
}

// Client talks to a yomi server.
type Client struct {
	base     *url.URL
	http     *http.Client
	user     string
	password string
}

// New builds a client. proxyURL may be empty (phase 1) or a Tailscale userspace proxy.
// serverURL may be empty until Configure is called from Settings.
func New(serverURL, proxyURL, user, password string) (*Client, error) {
	c := &Client{}
	if err := c.Configure(serverURL, proxyURL, user, password); err != nil {
		return nil, err
	}
	return c, nil
}

// Configure updates base URL, optional HTTP proxy, and basic-auth credentials.
func (c *Client) Configure(serverURL, proxyURL, user, password string) error {
	if serverURL == "" {
		c.base = nil
		c.user = user
		c.password = password
		return nil
	}
	u, err := url.Parse(serverURL)
	if err != nil {
		return err
	}
	if u.Scheme == "" || u.Host == "" {
		return fmt.Errorf("server_url must include scheme and host (e.g. http://192.168.1.10:8098)")
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	if proxyURL != "" {
		pu, err := url.Parse(proxyURL)
		if err != nil {
			return fmt.Errorf("proxy_url: %w", err)
		}
		transport.Proxy = http.ProxyURL(pu)
	}
	c.base = u
	c.http = &http.Client{Timeout: 120 * time.Second, Transport: transport}
	c.user = user
	c.password = password
	return nil
}

// Configured reports whether a server URL is set.
func (c *Client) Configured() bool {
	return c.base != nil
}

func (c *Client) url(parts ...string) string {
	if c.base == nil {
		return ""
	}
	u := *c.base
	u.Path = path.Join(append([]string{u.Path}, parts...)...)
	return u.String()
}

func (c *Client) requireConfigured() error {
	if c.base == nil {
		return fmt.Errorf("no server configured — open Settings and set server URL")
	}
	return nil
}

func (c *Client) do(req *http.Request) (*http.Response, error) {
	if err := c.requireConfigured(); err != nil {
		return nil, err
	}
	if c.user != "" {
		req.SetBasicAuth(c.user, c.password)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode == http.StatusUnauthorized {
		resp.Body.Close()
		return nil, fmt.Errorf("unauthorized — check username/password in config")
	}
	if resp.StatusCode >= 400 {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 2<<10))
		resp.Body.Close()
		return nil, fmt.Errorf("%s: %s", resp.Status, bytes.TrimSpace(b))
	}
	return resp, nil
}

func (c *Client) getJSON(ctx context.Context, rawURL string, v any) error {
	if err := c.requireConfigured(); err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return err
	}
	resp, err := c.do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	return json.NewDecoder(resp.Body).Decode(v)
}

// ListSeries returns all entries in an e-ink library tab.
func (c *Client) ListSeries(ctx context.Context, tab string) ([]Series, error) {
	const limit = 200
	var out []Series
	seen := make(map[string]bool)
	for offset := 0; ; offset += limit {
		var page []Series
		query := url.Values{"tab": {tab}, "limit": {strconv.Itoa(limit)}, "offset": {strconv.Itoa(offset)}}
		if err := c.getJSON(ctx, c.url("eink", "series")+"?"+query.Encode(), &page); err != nil {
			return nil, err
		}
		before := len(out)
		for _, series := range page {
			if !seen[series.ID] {
				out = append(out, series)
				seen[series.ID] = true
			}
		}
		if len(page) < limit || len(out) == before {
			return out, nil
		}
	}
}

// FetchCover downloads the same series cover used by the web library.
func (c *Client) FetchCover(ctx context.Context, seriesID string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.url("eink", "covers", seriesID), nil)
	if err != nil {
		return nil, err
	}
	resp, err := c.do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	return io.ReadAll(io.LimitReader(resp.Body, 8<<20))
}

// PutReaderMode saves the series preference shared with the web reader.
func (c *Client) PutReaderMode(ctx context.Context, seriesID, mode string) error {
	body, _ := json.Marshal(map[string]string{"readerMode": mode})
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, c.url("eink", "series", seriesID, "reader-mode"), bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.do(req)
	if err != nil {
		return err
	}
	return resp.Body.Close()
}

// ListChapters returns chapters for a series.
func (c *Client) ListChapters(ctx context.Context, seriesID string) ([]Chapter, error) {
	var out []Chapter
	err := c.getJSON(ctx, c.url("eink", "series", seriesID, "chapters"), &out)
	return out, err
}

// Screens triggers preparation and returns the screen count.
func (c *Client) Screens(ctx context.Context, chapterID string, layout ScreenLayout) (*ScreensInfo, error) {
	var out ScreensInfo
	err := c.getJSON(ctx, c.url("eink", "chapters", chapterID, "screens")+screenQuery(layout), &out)
	return &out, err
}

// FetchScreen downloads screen n as JPEG bytes.
func (c *Client) FetchScreen(ctx context.Context, chapterID string, n int, layout ScreenLayout) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.url("eink", "chapters", chapterID, "screens", strconv.Itoa(n))+screenQuery(layout), nil)
	if err != nil {
		return nil, err
	}
	resp, err := c.do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	return io.ReadAll(resp.Body)
}

func screenQuery(layout ScreenLayout) string {
	query := url.Values{"mode": {layout.Mode}}
	if layout.WholePage {
		query.Set("fit", "page")
	}
	if layout.AutoRotate {
		query.Set("rotate", "auto")
	}
	return "?" + query.Encode()
}

// PutProgress saves the current screen.
func (c *Client) PutProgress(chapterID string, screen int, completed bool) error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	body, _ := json.Marshal(map[string]any{"screen": screen, "completed": completed})
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, c.url("eink", "chapters", chapterID, "progress"), bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.do(req)
	if err != nil {
		return err
	}
	resp.Body.Close()
	return nil
}
