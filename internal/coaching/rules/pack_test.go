package rules

import (
	"testing"

	"gourdian/internal/coaching/coach"
	rulepack "gourdian/rules"
)

func packRule(id, text string) coach.RuleSpec {
	return coach.RuleSpec{ID: "custom-lane-" + id, Name: id, Enabled: true, Category: "map", Match: "all",
		When: coach.Trigger{Type: coach.WhenSchedule, First: 60}, Then: coach.AlertSpec{Text: text, Severity: "info"}}
}

func texts(s *Store) map[string]string {
	out := map[string]string{}
	for _, r := range s.Get().Custom {
		out[r.Name] = r.Then.Text
		if !r.Enabled {
			out[r.Name] += " (off)"
		}
	}
	return out
}

func TestAPackUpdatesItsRulesAndKeepsThePlayersChanges(t *testing.T) {
	dir := t.TempDir()
	s, _ := openTest(t, dir)
	own := packRule("own", "mine")
	own.ID = "custom-own-123456"
	s.SaveCustom(own)
	s.SaveCustom(packRule("respawn", "handed out before packs"))

	var one Pack
	one.Version = 1
	for _, id := range []string{"plain", "edited", "off", "deleted", "dropped"} {
		one.Custom = append(one.Custom, packRule(id, "v1"))
	}
	if changed, err := s.SyncPack(one, dir); !changed || err != nil {
		t.Fatalf("first sync: %v %v", changed, err)
	}
	if got := texts(s); len(got) != 6 || got["respawn"] != "" || got["own"] != "mine" {
		t.Fatalf("after the first pack: %v", got)
	}
	if changed, _ := s.SyncPack(one, dir); changed {
		t.Error("the same version was applied twice")
	}

	s.SaveCustom(packRule("edited", "my words"))
	off := packRule("off", "v1")
	off.Enabled = false
	s.SaveCustom(off)
	s.DeleteCustom("custom-lane-deleted")

	var two Pack
	two.Version = 2
	for _, id := range []string{"plain", "edited", "off", "deleted", "new"} {
		two.Custom = append(two.Custom, packRule(id, "v2"))
	}
	broken := packRule("future", "v2")
	broken.If = []coach.Cond{{Field: "something_newer", Op: "true"}}
	two.Custom = append(two.Custom, broken)
	changed, err := s.SyncPack(two, dir)
	if !changed || err == nil {
		t.Errorf("a rule this version can't run should be reported: %v %v", changed, err)
	}
	want := map[string]string{"plain": "v2", "edited": "my words", "off": "v2 (off)", "new": "v2", "own": "mine"}
	got := texts(s)
	if len(got) != len(want) {
		t.Errorf("rules = %v, want %v", got, want)
	}
	for name, text := range want {
		if got[name] != text {
			t.Errorf("%s = %q, want %q", name, got[name], text)
		}
	}
	if changed, _ := s.SyncPack(one, dir); changed {
		t.Error("an older pack replaced a newer one")
	}
}

func TestAPackLeavesThePlayersOverridesAlone(t *testing.T) {
	dir := t.TempDir()
	s, _ := openTest(t, dir)
	s.SetOverride("runes", coach.RuleOverride{Voice: "silent"})
	p := Pack{Version: 1, File: File{Custom: []coach.RuleSpec{packRule("a", "v1")},
		Overrides: map[string]coach.RuleOverride{"runes": {Voice: "speak"}, "power_runes": {Severity: "warn"}}}}
	if _, err := s.SyncPack(p, dir); err != nil {
		t.Fatal(err)
	}
	if o := s.Get().Overrides; o["runes"].Voice != "silent" || o["power_runes"].Severity != "warn" {
		t.Errorf("overrides = %+v", o)
	}
}

func TestTheShippedPackLoads(t *testing.T) {
	p, err := ParsePack(rulepack.Shipped)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	s, _ := openTest(t, dir)
	if changed, err := s.SyncPack(p, dir); !changed || err != nil {
		t.Fatalf("%v %v", changed, err)
	}
	if n := len(s.Get().Custom); n != len(p.Custom) {
		t.Errorf("%d of %d rules", n, len(p.Custom))
	}
	if _, err := ParsePack([]byte(`<html>404</html>`)); err == nil {
		t.Error("an error page is not a pack")
	}
}
