// Package appupdate finds the newest release of the app and installs it when the player asks.
package appupdate

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const (
	// Latest is where GitHub describes the newest release.
	Latest = "https://api.github.com/repos/dani-rodr/gourdian/releases/latest"
	// Page is where a person downloads it.
	Page = "https://github.com/dani-rodr/gourdian/releases/latest"

	asset    = "Gourdian-Setup.exe"
	maxBytes = 200 << 20
)

type Release struct {
	Version string
	url     string
	sum     string
}

// Find asks api, which is Latest outside tests, for the newest release.
func Find(ctx context.Context, api string) (Release, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	body, err := get(ctx, api)
	if err != nil {
		return Release{}, err
	}
	defer body.Close()
	var rel struct {
		TagName string `json:"tag_name"`
		Assets  []struct {
			Name   string `json:"name"`
			URL    string `json:"browser_download_url"`
			Digest string `json:"digest"`
		} `json:"assets"`
	}
	if err := json.NewDecoder(io.LimitReader(body, 4<<20)).Decode(&rel); err != nil {
		return Release{}, err
	}
	if numbers(rel.TagName) == nil {
		return Release{}, fmt.Errorf("release %q has no version number", rel.TagName)
	}
	r := Release{Version: strings.TrimPrefix(rel.TagName, "v")}
	for _, a := range rel.Assets {
		if a.Name == asset {
			r.url, r.sum = a.URL, strings.TrimPrefix(a.Digest, "sha256:")
		}
	}
	return r, nil
}

var version = regexp.MustCompile(`^v?(\d+)\.(\d+)\.(\d+)(-.+)?$`)

// numbers is the version as something to compare; a test build comes before its release.
func numbers(v string) []int {
	m := version.FindStringSubmatch(strings.TrimSpace(v))
	if m == nil {
		return nil
	}
	out := make([]int, 0, 4)
	for _, part := range m[1:4] {
		n, err := strconv.Atoi(part)
		if err != nil {
			return nil
		}
		out = append(out, n)
	}
	if m[4] == "" {
		return append(out, 1)
	}
	return append(out, 0)
}

// NewerThan reports whether r is newer than the running version. A build without a version
// number is somebody's own, and is left alone.
func (r Release) NewerThan(running string) bool {
	have, new := numbers(running), numbers(r.Version)
	if have == nil || new == nil {
		return false
	}
	for i := range new {
		if new[i] != have[i] {
			return new[i] > have[i]
		}
	}
	return false
}

// Download fetches the installer into dir and checks it against GitHub's checksum.
func (r Release) Download(ctx context.Context, dir string) (_ string, err error) {
	if r.url == "" || len(r.sum) != sha256.Size*2 {
		return "", errors.New("the release has no installer that can be checked")
	}
	body, err := get(ctx, r.url)
	if err != nil {
		return "", err
	}
	defer body.Close()
	path := filepath.Join(dir, asset)
	f, err := os.Create(path)
	if err != nil {
		return "", err
	}
	defer func() {
		if err != nil {
			os.Remove(path)
		}
	}()
	h := sha256.New()
	_, err = io.Copy(io.MultiWriter(f, h), io.LimitReader(body, maxBytes))
	if err = errors.Join(err, f.Close()); err != nil {
		return "", err
	}
	if got := hex.EncodeToString(h.Sum(nil)); got != strings.ToLower(r.sum) {
		return "", errors.New("the installer doesn't match its checksum, so it wasn't run")
	}
	return path, nil
}

func get(ctx context.Context, url string) (io.ReadCloser, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		return nil, fmt.Errorf("%s: %s", url, resp.Status)
	}
	return resp.Body, nil
}
