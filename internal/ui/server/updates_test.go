package server

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"gourdian/internal/sys/buildinfo"
	rulepack "gourdian/rules"
)

func TestCheckForUpdatesThenInstall(t *testing.T) {
	const installer = "MZ"
	running := buildinfo.Version
	buildinfo.Version = "1.11.1"
	defer func() { buildinfo.Version = running }()

	var gh *httptest.Server
	gh = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/pack":
			w.Write(rulepack.Shipped)
		case "/guide":
			w.Write(rulepack.Guide)
		case "/setup":
			fmt.Fprint(w, installer)
		default:
			fmt.Fprintf(w, `{"tag_name":"v1.11.2","assets":[{"name":"Gourdian-Setup.exe","browser_download_url":"%s/setup","digest":"sha256:%x"}]}`, gh.URL, sha256.Sum256([]byte(installer)))
		}
	}))
	defer gh.Close()

	srv, _, _ := newTestServer(t, nil)
	ran := ""
	srv.updates.pack, srv.updates.guide, srv.updates.latest = gh.URL+"/pack", gh.URL+"/guide", gh.URL+"/latest"
	srv.updates.install = func(path string) error { ran = path; return nil }
	post := func(path string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		srv.Handler().ServeHTTP(w, httptest.NewRequest(http.MethodPost, path, nil))
		return w
	}
	check := func() (st updateStatus) {
		if err := json.Unmarshal(post("/api/updates").Body.Bytes(), &st); err != nil {
			t.Fatal(err)
		}
		return st
	}
	if st := check(); !st.Newer || st.Latest != "1.11.2" || st.Rules != "updated" {
		t.Fatalf("first check = %+v", st)
	}
	if st := check(); st.Rules != "current" {
		t.Fatalf("second check = %+v", st)
	}
	if w := post("/api/updates/install"); w.Code != http.StatusOK || filepath.Base(ran) != "Gourdian-Setup.exe" {
		t.Fatalf("install = %d %s, ran %q", w.Code, w.Body, ran)
	}
	os.RemoveAll(filepath.Dir(ran))

	ran, buildinfo.Version = "", "1.11.2"
	if w := post("/api/updates/install"); w.Code != http.StatusConflict || ran != "" {
		t.Fatalf("installing the version that runs = %d, ran %q", w.Code, ran)
	}
}
