package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"gourdian/internal/coaching/rules"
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
	hits := 0
	gh := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits++
		json.NewEncoder(w).Encode(newer)
	}))
	defer gh.Close()

	for _, on := range []bool{true, false} {
		srv, _, _ := newTestServer(t, func(s *config.Settings) { s.RuleUpdates = on })
		ctx, cancel := context.WithTimeout(t.Context(), 700*time.Millisecond)
		srv.KeepRules(ctx, rulepack.Shipped, gh.URL)
		cancel()
		got := srv.rules.Get().Custom
		if len(got) != len(shipped.Custom) {
			t.Fatalf("updates %v: %d rules, want %d", on, len(got), len(shipped.Custom))
		}
		if updated := got[0].Then.Text == "Updated from GitHub"; updated != on {
			t.Errorf("updates %v: first rule says %q", on, got[0].Then.Text)
		}
	}
	if hits != 1 {
		t.Errorf("asked GitHub %d times, want once: not at all when switched off", hits)
	}
}
