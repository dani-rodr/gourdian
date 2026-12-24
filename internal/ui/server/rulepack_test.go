package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"gourdian/internal/coaching/rules"
	"gourdian/internal/game/dota"
	"gourdian/internal/sys/config"
	rulepack "gourdian/rules"
)

func TestNewerRulesArriveWithoutAnInstall(t *testing.T) {
	shipped, err := rules.ParsePack(rulepack.Shipped)
	if err != nil {
		t.Fatal(err)
	}
	newer := shipped
	newer.Version++
	newer.Custom = append(newer.Custom[:0:0], shipped.Custom...)
	newer.Custom[0].Then.Text = "Updated from GitHub"
	var hits atomic.Int32
	gh := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/guide" {
			http.NotFound(w, r)
			return
		}
		hits.Add(1)
		json.NewEncoder(w).Encode(newer)
	}))
	defer gh.Close()

	for _, on := range []bool{true, false} {
		srv, _, _ := newTestServer(t, func(s *config.Settings) { s.RuleUpdates = on })
		// The rules are read as soon as they have settled, however slow the machine is.
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan struct{})
		go func() { srv.KeepRules(ctx, rulepack.Shipped, gh.URL+"/rules", gh.URL+"/guide"); close(done) }()
		settled := func() bool {
			got := srv.rules.Get().Custom
			return len(got) == len(shipped.Custom) && (!on || got[0].Then.Text == "Updated from GitHub")
		}
		for i := 0; i < 600 && !settled(); i++ {
			time.Sleep(50 * time.Millisecond)
		}
		cancel()
		<-done
		got := srv.rules.Get().Custom
		if len(got) != len(shipped.Custom) {
			t.Fatalf("updates %v: %d rules, want %d", on, len(got), len(shipped.Custom))
		}
		if updated := got[0].Then.Text == "Updated from GitHub"; updated != on {
			t.Errorf("updates %v: first rule says %q", on, got[0].Then.Text)
		}
	}
	if n := hits.Load(); n != 1 {
		t.Errorf("asked GitHub %d times, want once: not at all when switched off", n)
	}
}

func TestTheCoachingGuide(t *testing.T) {
	srv, _, dir := newTestServer(t, nil)
	if !srv.UseGuide(rulepack.Guide) {
		t.Fatal("the shipped guide was refused")
	}
	shipped := srv.coachingGuide(dota.HardSupport)
	if !strings.HasPrefix(shipped, "# How to coach this player") {
		t.Errorf("guide starts %.60q", shipped)
	}
	if srv.coachingGuide(dota.Carry) != "" {
		t.Error("the guide is for supports only")
	}
	for name, bad := range map[string]string{"an error page": "404: Not Found", "the same version": "<!-- version: 1 -->\nold",
		"too long": "<!-- version: 9 -->\n" + strings.Repeat("a", maxGuide)} {
		if srv.UseGuide([]byte(bad)) {
			t.Errorf("%s was taken into use", name)
		}
	}
	newer := []byte("<!-- version: 1000 -->\n# Newer")
	if !srv.UseGuide(newer) || srv.coachingGuide(dota.SoftSupport) != "# Newer" {
		t.Errorf("a newer guide was not used: %q", srv.coachingGuide(dota.SoftSupport))
	}
	os.WriteFile(filepath.Join(dir, guideFile), newer, 0o644)
	srv.guide.version, srv.guide.text = 0, ""
	if srv.UseGuide(rulepack.Guide) || srv.coachingGuide(dota.HardSupport) != "# Newer" {
		t.Error("a start without a connection should keep the newest guide")
	}
}
