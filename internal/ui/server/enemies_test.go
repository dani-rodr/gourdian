package server

import (
	"slices"
	"testing"

	"gourdian/internal/ai/prompts"
	"gourdian/internal/coaching/coach"
	"gourdian/internal/sys/config"
)

func heroNumber(id int) string { return map[int]string{2: "Axe", 7: "Earthshaker"}[id] }

func TestEnemyNotesBelongToOneMatch(t *testing.T) {
	var n enemyNotes
	n.set("", []enemyNote{{ID: 2, Items: "Blink Dagger"}, {ID: 7}})
	if got := n.heroes("m1"); !slices.Equal(got, []int{2, 7}) {
		t.Fatalf("notes made before the match should join it: %v", got)
	}
	if got := n.itemLines("m1", heroNumber); !slices.Equal(got, []string{"Axe: Blink Dagger"}) {
		t.Errorf("items = %q", got)
	}
	if got := n.heroes("m2"); got != nil {
		t.Errorf("another match inherited %v", got)
	}
}

func TestEnemyNotesAfterAMatchAreForTheNextOne(t *testing.T) {
	var n enemyNotes
	n.set("m1", []enemyNote{{ID: 2}})
	n.clear("m1")
	if got := n.heroes("m1"); got != nil {
		t.Fatalf("a finished match kept %v", got)
	}
	n.set("m1", []enemyNote{{ID: 7}}) // Dota still shows m1 on the post-game screen
	if got := n.heroes("m1"); !slices.Equal(got, []int{7}) {
		t.Errorf("the page lost what was just typed: %v", got)
	}
	if got := n.heroes("m2"); !slices.Equal(got, []int{7}) {
		t.Errorf("the next match got %v", got)
	}
}

func TestTypedEnemiesReachTheLineup(t *testing.T) {
	srv, _, _ := newTestServer(t, nil)
	srv.enemies.set("m1", []enemyNote{{ID: 2}, {ID: 7}})
	if _, theirs := srv.lineup("m1"); !slices.Equal(theirs, []int{2, 7}) {
		t.Errorf("line-up = %v", theirs)
	}
	if _, theirs := srv.sides("m1"); !slices.Equal(theirs, []int{2, 7}) {
		t.Errorf("pick board = %v", theirs)
	}
}

func TestAQuestionIsAskedAheadOfTheInterval(t *testing.T) {
	set := config.AISettings{Interval: 180, MaxPerMatch: 3}
	var a aiState
	due := func(clock int, died, question bool) string {
		reason, _ := a.due("m1", clock, died, question, true, set)
		return reason
	}
	if got := due(-60, false, true); got != reasonQuestion {
		t.Fatalf("a question before the horn: %q", got)
	}
	if got := due(-50, false, true); got != "" {
		t.Errorf("a second question ten seconds later was asked: %q", got)
	}
	if got := due(200, true, true); got != reasonQuestion {
		t.Errorf("a question should win over a death: %q", got)
	}
	if got := due(230, false, false); got != "" {
		t.Errorf("a check-in came right after a question: %q", got)
	}
	if got := due(400, false, true); got != reasonQuestion {
		t.Errorf("third: %q", got)
	}
	if got := due(600, false, true); got != "" {
		t.Errorf("the match cap was ignored: %q", got)
	}
}

func TestMapHeroesGetReadableNames(t *testing.T) {
	srv, _, _ := newTestServer(t, nil)
	f := &coach.MatchFacts{LaneEnemies: []string{"npc_dota_hero_axe"},
		Map: &coach.MapFacts{Enemies: []coach.MapHero{{Name: "npc_dota_hero_legion_commander"}}}}
	srv.nameMapHeroes(f)
	if f.Map.Enemies[0].Name != "legion commander" || f.LaneEnemies[0] != "axe" {
		t.Errorf("names = %q, %q", f.Map.Enemies[0].Name, f.LaneEnemies)
	}
}

func TestSeenEnemiesFillTheListIn(t *testing.T) {
	var n enemyNotes
	n.set("m1", []enemyNote{{ID: 2, Items: "Blink Dagger"}, {ID: 3}, {ID: 4}, {ID: 5}, {ID: 6}})
	if !n.saw("m1", []int{2, 7}) {
		t.Fatal("a new hero should change the list")
	}
	if got := n.heroes("m1"); !slices.Equal(got, []int{2, 7, 4, 5, 6}) {
		t.Errorf("heroes = %v: a hero seen replaces one typed by mistake, and items stay", got)
	}
	if n.saw("m1", []int{2, 7}) || n.seenCount("m1") != 2 {
		t.Error("nothing new was seen")
	}
	if !n.saw("m2", []int{9}) || !slices.Equal(n.heroes("m2"), []int{9}) {
		t.Errorf("a new match starts a new list: %v", n.heroes("m2"))
	}
}

func TestTheDraftReadingTopsUpTheList(t *testing.T) {
	if got := joined([]int{1, 2}, []int{2, 3, 4, 5, 6, 7}); !slices.Equal(got, []int{1, 2, 3, 4, 5}) {
		t.Errorf("joined = %v", got)
	}
}

// A death right after another question still gets its answer, once the coach is free again.
func TestDeathQuestionWaitsItsTurn(t *testing.T) {
	a := &aiState{}
	set := config.AISettings{Interval: 600}
	ask := func(clock int, died bool, question string) string {
		question = a.afterDeath("m1", clock, died, question)
		reason, _ := a.due("m1", clock, died, question != "", true, set)
		if reason == "" {
			return ""
		}
		a.deathAsked()
		return question
	}
	if got := ask(250, false, "lane"); got != "lane" {
		t.Fatalf("lane question: got %q", got)
	}
	if got := ask(262, true, "death"); got != "" {
		t.Fatalf("12 seconds later is too soon: got %q", got)
	}
	if got := ask(270, false, ""); got != "death" {
		t.Fatalf("the death should have been asked about by now: got %q", got)
	}
	if got := ask(300, false, ""); got != "" {
		t.Fatalf("asked twice: got %q", got)
	}
	a.busy.Store(true)
	ask(400, true, "late")
	a.busy.Store(false)
	if got := ask(430, false, ""); got != "" {
		t.Fatalf("30 seconds after the death is too late: got %q", got)
	}
}

func TestVoiceDetail(t *testing.T) {
	a := prompts.Advice{Say: "Walk back to Sven. He is strong.", More: "Lion is missing."}
	for detail, want := range map[string]string{
		config.DetailShort:    "Walk back to Sven. He is strong.",
		config.DetailBalanced: "Walk back to Sven. He is strong.",
		config.DetailComplete: "Walk back to Sven. He is strong. Lion is missing.",
	} {
		if got := spoken(a, detail, false); got != want {
			t.Errorf("%s: %q", detail, got)
		}
	}
	if !unhurried(coach.Snapshot{Clock: -60}) || !unhurried(coach.Snapshot{Clock: 600, Hero: &coach.HeroView{}}) || unhurried(coach.Snapshot{Clock: 600, Hero: &coach.HeroView{Alive: true}}) {
		t.Error("there is time to listen only while dead or before the horn")
	}
}

// When the coach can't answer, the rule that left the talking to it is heard after all.
func TestTheRuleSpeaksWhenTheCoachCannot(t *testing.T) {
	silent := coach.Tip{Rule: "custom-a", Quiet: true, Ask: "What now?", Speech: "Go pull."}
	if got, ok := instead([]coach.Tip{{Rule: "x", Speech: "Rune."}, silent}); !ok || got.Speech != "Go pull." {
		t.Errorf("instead = %+v, %v", got, ok)
	}
	for _, tip := range []coach.Tip{{Quiet: true, Speech: "off"}, {Ask: "What now?", Speech: "already heard"}, {Quiet: true, Ask: "What now?"}} {
		if _, ok := instead([]coach.Tip{tip}); ok {
			t.Errorf("%+v should stay as it is", tip)
		}
	}
}
