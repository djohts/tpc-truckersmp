// Package updater finds newer releases on GitHub and installs them over the running executable.
package updater

import (
	"cmp"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/coreos/go-semver/semver"
	"github.com/google/go-github/v94/github"
)

const (
	owner = "djohts"
	repo  = "tpc-truckersmp"
	asset = "tpc.exe"

	checkTimeout = 10 * time.Second
)

// Release is a published version and its notes.
type Release struct {
	Tag   string
	Notes string
}

// Update describes how to get from the running version to the latest one.
type Update struct {
	Current string
	// Releases holds every release newer than the running version, newest first.
	Releases []Release

	url    string
	digest string
	size   int64
}

// Latest is the tag this update installs.
func (u *Update) Latest() string { return u.Releases[0].Tag }

// Check looks up the latest release. The update is nil when current is already up to date.
func Check(ctx context.Context, current string) (latest string, update *Update, err error) {
	client, err := github.NewClient()
	if err != nil {
		return "", nil, err
	}
	return check(ctx, client, current)
}

func check(ctx context.Context, client *github.Client, current string) (string, *Update, error) {
	ctx, cancel := context.WithTimeout(ctx, checkTimeout)
	defer cancel()

	installed, err := semver.NewVersion(current)
	if err != nil {
		return "", nil, fmt.Errorf("invalid app version %q: %w", current, err)
	}

	list, _, err := client.Repositories.ListReleases(ctx, owner, repo, &github.ListOptions{PerPage: 100})
	if err != nil {
		return "", nil, err
	}

	type candidate struct {
		version *semver.Version
		release *github.RepositoryRelease
	}
	var stable []candidate
	for _, r := range list {
		version, err := semver.NewVersion(strings.TrimPrefix(r.TagName, "v"))
		if err != nil || r.Draft || r.Prerelease {
			continue
		}
		stable = append(stable, candidate{version, r})
	}
	if len(stable) == 0 {
		return "", nil, errors.New("no releases found")
	}
	slices.SortFunc(stable, func(a, b candidate) int { return b.version.Compare(*a.version) })

	latest := stable[0].release
	update := &Update{Current: "v" + current}
	for _, c := range stable {
		if installed.LessThan(*c.version) {
			// Releases up to v2.12.1 end their notes with a checksum block
			notes, _, _ := strings.Cut(c.release.GetBody(), "#### SHA256 Checksum")
			update.Releases = append(update.Releases, Release{Tag: c.release.TagName, Notes: strings.TrimSpace(notes)})
		}
	}
	if len(update.Releases) == 0 {
		return latest.TagName, nil, nil
	}

	for _, a := range latest.Assets {
		if a.GetName() == asset {
			update.url = a.GetBrowserDownloadURL()
			update.digest = a.GetDigest()
			update.size = int64(a.GetSize())
		}
	}
	return latest.TagName, update, nil
}

// Install downloads the latest release, verifies it and swaps it in for the running executable.
// The old executable is kept next to it. progress is called with a value from 0 to 1.
func (u *Update) Install(ctx context.Context, progress func(float64)) error {
	executable, err := os.Executable()
	if err != nil {
		return fmt.Errorf("failed to find the running executable: %w", err)
	}
	dir := filepath.Dir(executable)
	downloaded := filepath.Join(dir, "tpc-"+u.Latest()+".exe")

	if err := u.download(ctx, downloaded, progress); err != nil {
		os.Remove(downloaded)
		return err
	}
	if err := replace(executable, downloaded, filepath.Join(dir, "tpc-"+strings.TrimPrefix(u.Current, "v")+"-old.exe")); err != nil {
		os.Remove(downloaded)
		return err
	}
	return nil
}

func (u *Update) download(ctx context.Context, path string, progress func(float64)) error {
	if u.url == "" {
		return fmt.Errorf("%s has no %s", u.Latest(), asset)
	}
	want, ok := strings.CutPrefix(u.digest, "sha256:")
	if !ok {
		return fmt.Errorf("%s has no checksum", u.Latest())
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.url, nil)
	if err != nil {
		return err
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return fmt.Errorf("failed to download: %w", err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("failed to download: server answered %s", res.Status)
	}

	file, err := os.Create(path)
	if err != nil {
		return err
	}
	hash := sha256.New()
	counter := &progressWriter{total: u.size, report: progress}
	_, err = io.Copy(io.MultiWriter(file, hash, counter), res.Body)
	if err := cmp.Or(err, file.Close()); err != nil {
		return fmt.Errorf("failed to download: %w", err)
	}

	if got := fmt.Sprintf("%x", hash.Sum(nil)); got != want {
		return fmt.Errorf("checksum mismatch: expected %s, got %s", want, got)
	}
	return ctx.Err()
}

// replace moves downloaded over executable, keeping the original at backup.
func replace(executable, downloaded, backup string) error {
	if err := os.Rename(executable, backup); err != nil {
		return fmt.Errorf("failed to move the old version away: %w", err)
	}
	if err := os.Rename(downloaded, executable); err != nil {
		err = fmt.Errorf("failed to move the new version in: %w", err)
		if restoreErr := os.Rename(backup, executable); restoreErr != nil {
			return errors.Join(err, fmt.Errorf("failed to restore the old version, it is at %s: %w", backup, restoreErr))
		}
		return err
	}
	return nil
}

type progressWriter struct {
	total, done int64
	report      func(float64)
}

func (w *progressWriter) Write(p []byte) (int, error) {
	w.done += int64(len(p))
	if w.total > 0 {
		w.report(min(float64(w.done)/float64(w.total), 1))
	}
	return len(p), nil
}
