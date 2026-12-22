package update

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func TestCheckRelease(t *testing.T) {
	tag := "v0.10.0"
	digest := fmt.Sprintf("sha256:%x", sha256.Sum256([]byte("binary")))
	for _, tc := range []struct {
		name, current, asset, checksum string
		wantUpdate, wantError          bool
	}{
		{"newer", "v0.2.1", assetName, digest, true, false},
		{"same", tag, assetName, digest, false, false},
		{"older", "v1.0.0", assetName, digest, false, false},
		{"local", "dev", assetName, digest, true, false},
		{"local newer release", "v0.2.1-dev", assetName, digest, true, false},
		{"local same release", tag + "-dev", assetName, digest, false, false},
		{"missing binary", "v0.2.1", "server.tar.gz", digest, false, true},
		{"missing digest", "v0.2.1", assetName, "", false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_ = json.NewEncoder(w).Encode(map[string]any{
					"tag_name": tag,
					"assets": []map[string]any{{
						"name":                 tc.asset,
						"browser_download_url": "https://github.com/angedelamort/renamed-repo/releases/download/" + tag + "/" + tc.asset,
						"size":                 6,
						"digest":               tc.checksum,
					}},
				})
			}))
			defer server.Close()
			got, err := check(context.Background(), server.Client(), server.URL, tc.current)
			if (err != nil) != tc.wantError || (got != nil) != tc.wantUpdate {
				t.Fatalf("check returned %v, %v", got, err)
			}
			if got != nil && (got.Tag != tag || got.Size != 6 || got.URL != repoURL+"/releases/download/"+tag+"/"+assetName) {
				t.Fatalf("unexpected release: %+v", got)
			}
		})
	}
}

func TestInstallVerifiesBeforeReplacing(t *testing.T) {
	// Minimal ELF32 ARM header. The installer checks the format before it
	// replaces the executable, and GitHub's digest covers the whole file.
	arm := make([]byte, 52)
	copy(arm, []byte{0x7f, 'E', 'L', 'F', 1, 1, 1})
	binary.LittleEndian.PutUint16(arm[16:], 2)  // ET_EXEC
	binary.LittleEndian.PutUint16(arm[18:], 40) // EM_ARM
	binary.LittleEndian.PutUint32(arm[20:], 1)
	binary.LittleEndian.PutUint16(arm[40:], 52)
	binary.LittleEndian.PutUint16(arm[42:], 32)
	binary.LittleEndian.PutUint16(arm[46:], 40)
	wrongArch := bytes.Clone(arm)
	binary.LittleEndian.PutUint16(wrongArch[18:], 3) // EM_386
	for _, tc := range []struct {
		name           string
		body, expected []byte
		wantError      bool
	}{
		{"valid", arm, arm, false},
		{"short", arm[:len(arm)-1], arm, true},
		{"wrong digest", wrongArch, arm, true},
		{"wrong architecture", wrongArch, wrongArch, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = w.Write(tc.body)
			}))
			defer server.Close()
			path := filepath.Join(t.TempDir(), "yomi-rm")
			old := []byte("original executable")
			if err := os.WriteFile(path, old, 0o755); err != nil {
				t.Fatal(err)
			}
			info, err := os.Stat(path)
			if err != nil {
				t.Fatal(err)
			}
			digest := sha256.Sum256(tc.expected)
			release := &Release{URL: server.URL, Size: int64(len(tc.expected)), digest: digest[:]}
			err = install(context.Background(), server.Client(), path, info, release)
			if (err != nil) != tc.wantError {
				t.Fatalf("install returned %v", err)
			}
			want := tc.body
			if tc.wantError {
				want = old
			} else {
				backup, err := os.ReadFile(path + ".previous")
				if err != nil || !bytes.Equal(backup, old) {
					t.Fatalf("original binary was not preserved: %v", err)
				}
			}
			got, err := os.ReadFile(path)
			if err != nil || !bytes.Equal(got, want) {
				t.Fatalf("unexpected installed executable: %v", err)
			}
			files, err := filepath.Glob(filepath.Join(filepath.Dir(path), ".yomi-rm-update-*"))
			if err != nil || len(files) != 0 {
				t.Fatalf("temporary downloads left behind: %v, %v", files, err)
			}
		})
	}
}
