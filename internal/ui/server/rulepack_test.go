package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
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
	var hits atomic.Int32
	gh := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		json.NewEncoder(w).Encode(newer)
	}))
	defer gh.Close()

	for _, on := range []bool{true, false} {
		srv, _, _ := newTestServer(t, func(s *config.Settings) { s.RuleUpdates = on })
		// The rules are read as soon as they have settled, however slow the machine is.
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan struct{})
		go func() { srv.KeepRules(ctx, rulepack.Shipped, gh.URL); close(done) }()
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
