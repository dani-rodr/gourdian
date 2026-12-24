package appupdate

import (
	"crypto/sha256"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
)

func TestNewerThan(t *testing.T) {
	for _, c := range []struct {
		release, running string
		want             bool
	}{
		{"1.11.2", "1.11.1", true}, {"1.11.10", "1.11.9", true}, {"1.12.1", "1.11.30", true},
		{"1.11.1", "1.11.1", false}, {"1.11.1", "1.11.2", false}, {"1.11.2", "1.11.2-test.7", true},
		{"1.11.2", "dev", false},
	} {
		if got := (Release{Version: c.release}).NewerThan(c.running); got != c.want {
			t.Errorf("%s over %s = %v", c.release, c.running, got)
		}
	}
}

func TestFindAndDownload(t *testing.T) {
	const installer = "MZ the installer"
	digest := fmt.Sprintf("sha256:%x", sha256.Sum256([]byte(installer)))
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/setup" {
			fmt.Fprint(w, installer)
			return
		}
		fmt.Fprintf(w, `{"tag_name":"v1.11.2","assets":[{"name":"Gourdian-Setup.exe","browser_download_url":"%s/setup","digest":%q}]}`, srv.URL, digest)
	}))
	defer srv.Close()
	rel, err := Find(t.Context(), srv.URL)
	if err != nil || rel.Version != "1.11.2" {
		t.Fatalf("Find = %+v, %v", rel, err)
	}
	path, err := rel.Download(t.Context(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(path); string(got) != installer {
		t.Errorf("downloaded %q", got)
	}

	dir := t.TempDir()
	for _, bad := range []string{fmt.Sprintf("sha256:%x", sha256.Sum256([]byte("another"))), ""} {
		digest = bad
		rel, err := Find(t.Context(), srv.URL)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := rel.Download(t.Context(), dir); err == nil {
			t.Errorf("checksum %q was accepted", bad)
		}
	}
	if left, _ := os.ReadDir(dir); len(left) != 0 {
		t.Errorf("a bad download was left behind: %v", left)
	}
}
