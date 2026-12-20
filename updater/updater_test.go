package updater

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/go-github/v93/github"
)

func TestCheck(t *testing.T) {
	const releases = `[
		{"tag_name": "v2.14.0-rc.1", "prerelease": true, "body": "rc"},
		{"tag_name": "v2.12.2", "body": "- patch\r\n\r\n\r\n#### SHA256 Checksum\r\n` + "```" + `\r\nabc  tpc.exe\r\n` + "```" + `\r\n"},
		{"tag_name": "v2.13.0", "body": "minor", "assets": [
			{"name": "checksums.txt", "browser_download_url": "https://example.com/checksums.txt"},
			{"name": "tpc.exe", "browser_download_url": "https://example.com/tpc.exe", "digest": "sha256:abc", "size": 5}
		]},
		{"tag_name": "nightly", "body": "not a version"},
		{"tag_name": "v3.0.0", "draft": true, "body": "draft"},
		{"tag_name": "v2.12.1", "body": "old"}
	]`
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/repos/djohts/tpc-truckersmp/releases" {
			t.Errorf("unexpected request: %s", r.URL)
		}
		fmt.Fprint(w, releases)
	}))
	defer server.Close()
	client, err := github.NewClient(github.WithURLs(new(server.URL+"/"), nil))
	if err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		current string
		tags    string
	}{
		{"2.12.1", "v2.13.0 v2.12.2"},
		{"2.12.2", "v2.13.0"},
		{"2.13.0-rc.1", "v2.13.0"},
		{"2.13.0", ""},
		{"2.14.0-rc.1", ""},
	}
	for _, test := range tests {
		latest, update, err := check(context.Background(), client, test.current)
		if err != nil || latest != "v2.13.0" {
			t.Fatalf("%s: latest = %q, err = %v", test.current, latest, err)
		}
		var tags []string
		if update != nil {
			for _, r := range update.Releases {
				tags = append(tags, r.Tag)
				if r.Tag == "v2.12.2" && r.Notes != "- patch" {
					t.Errorf("notes = %q, want them without the checksum block", r.Notes)
				}
			}
			if update.url != "https://example.com/tpc.exe" || update.digest != "sha256:abc" || update.size != 5 {
				t.Errorf("%s: wrong file: %+v", test.current, update)
			}
		}
		if got := strings.Join(tags, " "); got != test.tags {
			t.Errorf("%s: releases = %q, want %q", test.current, got, test.tags)
		}
	}
}

func TestDownload(t *testing.T) {
	const content = "new version"
	digest := fmt.Sprintf("sha256:%x", sha256.Sum256([]byte(content)))
	started := make(chan struct{}, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/ok":
			fmt.Fprint(w, content)
		case "/dropped":
			w.Header().Set("Content-Length", "100")
			fmt.Fprint(w, content)
		case "/stalled":
			w.Header().Set("Content-Length", "100")
			fmt.Fprint(w, content)
			w.(http.Flusher).Flush()
			started <- struct{}{}
			<-r.Context().Done()
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	tests := []struct {
		path, digest, want string
	}{
		{"/ok", digest, ""},
		{"/ok", "sha256:bad", "checksum mismatch"},
		{"/ok", "", "no checksum"},
		{"/dropped", digest, "unexpected EOF"},
		{"/missing", digest, "404"},
		{"/stalled", digest, "context canceled"},
	}
	for _, test := range tests {
		ctx, cancel := context.WithCancel(context.Background())
		if test.path == "/stalled" {
			go func() { <-started; cancel() }()
		}
		var last float64
		update := &Update{Releases: []Release{{Tag: "v2.0.0"}}, url: server.URL + test.path, digest: test.digest, size: int64(len(content))}
		err := update.download(ctx, filepath.Join(t.TempDir(), "new.exe"), func(done float64) { last = done })
		cancel()

		if test.want == "" {
			if err != nil || last != 1 {
				t.Errorf("%s: err = %v, progress = %v", test.path, err, last)
			}
		} else if err == nil || !strings.Contains(err.Error(), test.want) {
			t.Errorf("%s: err = %v, want %q", test.path, err, test.want)
		}
		if test.path == "/stalled" && !errors.Is(err, context.Canceled) {
			t.Errorf("cancelling should be recognizable, got %v", err)
		}
	}
}

func TestReplace(t *testing.T) {
	dir := t.TempDir()
	executable, downloaded, backup := filepath.Join(dir, "tpc.exe"), filepath.Join(dir, "new.exe"), filepath.Join(dir, "old.exe")
	write := func(path, content string) {
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	read := func(path string) string {
		content, _ := os.ReadFile(path)
		return string(content)
	}

	// The new version can't be moved in: the old one has to come back
	write(executable, "old")
	if err := replace(executable, downloaded, backup); err == nil {
		t.Fatal("expected an error")
	}
	if got := read(executable); got != "old" {
		t.Fatalf("executable after a failed update = %q, want the old version", got)
	}

	write(downloaded, "new")
	if err := replace(executable, downloaded, backup); err != nil {
		t.Fatal(err)
	}
	if read(executable) != "new" || read(backup) != "old" {
		t.Errorf("executable = %q, backup = %q", read(executable), read(backup))
	}
}
