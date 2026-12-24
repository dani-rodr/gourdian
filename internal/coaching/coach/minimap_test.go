package coach

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"gourdian/internal/game/gsi"
)

// A feed as Dota writes it: the player top as Lich, one ally beside them, one far away, an
// enemy in sight and creeps of both teams and the jungle.
const minimapFeed = `{"player":{"team_name":"radiant"},"hero":{"name":"npc_dota_hero_lich","alive":true,"xpos":-6400,"ypos":2700},"minimap":{
 "o1":{"xpos":-6400,"ypos":2700,"image":"minimap_herocircle_self","team":2,"unitname":"npc_dota_hero_lich"},
 "o2":{"xpos":-6000,"ypos":3000,"image":"minimap_herocircle","team":2,"unitname":"npc_dota_hero_juggernaut"},
 "o3":{"xpos":6200,"ypos":-3000,"image":"minimap_herocircle","team":2,"unitname":"npc_dota_hero_axe"},
 "o4":{"xpos":-1700,"ypos":5800,"image":"minimap_enemyicon","team":3,"unitname":"npc_dota_hero_earthshaker"},
 "o5":{"xpos":-1600,"ypos":5900,"image":"minimap_enemyicon","team":3,"unitname":"npc_dota_hero_earthshaker"},
 "o6":{"xpos":-6300,"ypos":5200,"image":"minimap_creep","team":2,"unitname":"npc_dota_creep_goodguys_melee"},
 "o7":{"xpos":300,"ypos":5900,"image":"minimap_creep","team":2,"unitname":"npc_dota_creep_goodguys_melee"},
 "o8":{"xpos":500,"ypos":500,"image":"minimap_creep","team":3,"unitname":"npc_dota_creep_badguys_melee"},
 "o9":{"xpos":6100,"ypos":4000,"image":"minimap_creep","team":4,"unitname":"npc_dota_neutral_kobold"}}}`

func feed(t *testing.T, raw string) *gsi.State {
	t.Helper()
	var s gsi.State
	if err := json.Unmarshal([]byte(raw), &s); err != nil {
		t.Fatal(err)
	}
	return &s
}

func TestMinimapFacts(t *testing.T) {
	f := mapFacts(feed(t, minimapFeed))
	if f == nil || f.Zone != "top lane, on the player's own half" {
		t.Fatalf("facts = %+v", f)
	}
	if len(f.Allies) != 2 || f.Allies[0].Name != "npc_dota_hero_juggernaut" || f.Allies[0].Distance != 500 || !strings.HasPrefix(f.Allies[1].Zone, "bottom lane") {
		t.Errorf("allies = %+v", f.Allies)
	}
	if len(f.Enemies) != 1 || f.Enemies[0].Name != "npc_dota_hero_earthshaker" {
		t.Errorf("an illusion should not make a second enemy: %+v", f.Enemies)
	}
	if len(f.Waves) != 1 || f.Waves[0] != (WaveFact{"top", "on the enemy half"}) {
		t.Errorf("waves = %+v, want only the player's own creeps", f.Waves)
	}
}

func TestTheMinimapReadsTheSameFromDire(t *testing.T) {
	if z := zone(6000, 6000, 3); z != "in the player's own base" {
		t.Errorf("zone = %q", z)
	}
	if z := zone(-6400, 2700, 3); z != "top lane, on the enemy half" {
		t.Errorf("zone = %q", z)
	}
}

func TestAlone(t *testing.T) {
	s := feed(t, minimapFeed)
	if alone(s) {
		t.Error("an ally stands beside the player")
	}
	delete(s.Minimap, "o2")
	if !alone(s) {
		t.Error("the nearest ally is across the map")
	}
	s.Hero.Alive = false
	if alone(s) {
		t.Error("a dead player isn't alone")
	}
	s.Hero.Alive, s.Minimap = true, nil
	if alone(s) || mapFacts(s) != nil {
		t.Error("without a minimap nobody knows")
	}
}

func TestARuleCarriesItsQuestion(t *testing.T) {
	spec := RuleSpec{ID: "custom-ask", Name: "Leave lane", Category: "map", Enabled: true, Match: "all",
		When: Trigger{Type: WhenSchedule, First: 60},
		Then: AlertSpec{Text: "Think", Severity: "info", Ask: "At {clock}, where should I go?"}}
	if err := spec.Validate(); err != nil {
		t.Fatal(err)
	}
	e := customEngine(t, spec)
	asked := ""
	for _, tip := range play(e, settings("hard"), 50, 70, nil) {
		asked += tip.Ask
	}
	if asked != "At 1:00, where should I go?" {
		t.Errorf("asked %q", asked)
	}
	for _, bad := range []string{"What about {nonsense}?", strings.Repeat("a", maxAsk+1)} {
		spec.Then.Ask = bad
		if spec.Validate() == nil {
			t.Errorf("accepted %.30q", bad)
		}
	}
}

func TestLaneFoesAreTheEnemiesWhoStay(t *testing.T) {
	s := feed(t, minimapFeed)
	s.Map = &gsi.Map{}
	s.Minimap = map[string]gsi.Blip{
		"a": {XPos: -6300, YPos: 3500, Team: 3, UnitName: "npc_dota_hero_visage"},
		"b": {XPos: 6000, YPos: -6000, Team: 3, UnitName: "npc_dota_hero_pudge"},
	}
	s.Minimap["d"] = gsi.Blip{XPos: -6000, YPos: 3000, Team: 2, UnitName: "npc_dota_hero_juggernaut"}
	s.Minimap["e"] = gsi.Blip{XPos: -6400, YPos: 2700, Team: 2, UnitName: "npc_dota_hero_lich"}
	var l laneFoes
	for clock := 20; clock < 60; clock++ {
		s.Map.ClockTime = clock
		if clock == 40 {
			s.Minimap["c"] = gsi.Blip{XPos: -6300, YPos: 3500, Team: 3, UnitName: "npc_dota_hero_ember_spirit"}
		}
		if clock == 45 {
			delete(s.Minimap, "c")
		}
		l.observe(s)
		l.observe(s) // the same second again
	}
	if got := l.names(); len(got) != 1 || got[0] != "npc_dota_hero_visage" || !l.has("visage") {
		t.Errorf("lane enemies = %v, want only the one who stayed", got)
	}
	if l.partner() != "npc_dota_hero_juggernaut" {
		t.Errorf("partner = %q, want the ally beside them and not the player", l.partner())
	}
	if l.seen["npc_dota_hero_visage"] != 40 {
		t.Errorf("seen for %d seconds, want 40", l.seen["npc_dota_hero_visage"])
	}
}

func TestOwnLaneDependsOnTheSide(t *testing.T) {
	for _, c := range []struct{ role, team, want string }{
		{"hard_support", "dire", "top lane, their safe lane"}, {"hard_support", "radiant", "bottom lane, their safe lane"},
		{"soft_support", "dire", "bottom lane, their off lane"}, {"mid", "dire", "middle lane"},
	} {
		if got := ownLane(c.role, c.team); got != c.want {
			t.Errorf("%s on %s = %q, want %q", c.role, c.team, got, c.want)
		}
	}
}

func TestDeathsRememberTheirScene(t *testing.T) {
	s := feed(t, minimapFeed)
	s.Minimap["k"] = gsi.Blip{XPos: -6300, YPos: 2600, Team: 3, UnitName: "npc_dota_hero_pudge"}
	if got := deathScene(s); got.Zone != "top lane, on the player's own half" || got.Allies != 1 || !slices.Equal(got.Enemies, []string{"npc_dota_hero_pudge"}) {
		t.Errorf("scene = %+v", got)
	}
	s.Minimap = nil
	if got := deathScene(s); got.Zone != "" {
		t.Errorf("without a minimap the scene is unknown, got %+v", got)
	}
}

func TestOutnumbered(t *testing.T) {
	s := feed(t, minimapFeed) // one ally beside the player
	foe := func(id, name string) {
		s.Minimap[id] = gsi.Blip{XPos: -5400, YPos: 2700, Team: 3, UnitName: "npc_dota_hero_" + name}
	}
	foe("x1", "pudge")
	foe("x2", "clinkz")
	if outnumbered(s) {
		t.Error("two against two is even")
	}
	foe("x3", "visage")
	if !outnumbered(s) || enemiesNear(s) != 3 {
		t.Errorf("three against two is outnumbered; %d near", enemiesNear(s))
	}
	s.Hero.Alive = false
	if outnumbered(s) {
		t.Error("a dead player has nothing to step back from")
	}
}

func TestRosterRemembersEnemiesAndIgnoresIllusions(t *testing.T) {
	s := feed(t, minimapFeed)
	s.Map = &gsi.Map{ClockTime: 60}
	s.Minimap["i"] = gsi.Blip{XPos: -6100, YPos: 3000, Team: 3, UnitName: "npc_dota_hero_juggernaut"}
	var r roster
	r.observe(s)
	if len(r.enemies) != 1 || len(r.allies) != 2 {
		t.Fatalf("enemies %v, allies %v: an enemy illusion of an ally is not an enemy", r.enemies, r.allies)
	}
	if got := mapFacts(s); len(got.Enemies) != 1 || len(got.Allies) != 2 {
		t.Errorf("minimap counts the illusion: %+v", got)
	}
	if got := r.missing(60); len(got) != 0 {
		t.Errorf("in sight this second is not missing: %v", got)
	}
	if got := r.missing(61); len(got) != 1 || got[0].Ago != 1 {
		t.Errorf("an enemy gone for a second belongs on one list or the other: %v", got)
	}
	got := r.missing(100)
	if len(got) != 1 || got[0].Name != "npc_dota_hero_earthshaker" || got[0].Ago != 40 || got[0].Zone == "" {
		t.Errorf("missing = %+v", got)
	}
}

func TestEnemyTowersStillStanding(t *testing.T) {
	s := feed(t, minimapFeed)
	if got := mapFacts(s).Towers; got != nil {
		t.Errorf("no buildings on the minimap says nothing about towers: %v", got)
	}
	for i, name := range []string{"badguys_tower2_top", "badguys_tower3_top", "badguys_tower1_mid", "badguys_tower2_mid", "badguys_tower4"} {
		s.Minimap["t"+string(rune('a'+i))] = gsi.Blip{Image: "minimap_tower90", Team: 3, UnitName: "npc_dota_" + name}
	}
	s.Minimap["own"] = gsi.Blip{Image: "minimap_tower90", Team: 2, UnitName: "npc_dota_goodguys_tower1_bot"}
	if got := mapFacts(s).Towers; !slices.Equal(got, []string{"top tier 2", "middle tier 1", "bottom all down"}) {
		t.Errorf("towers = %v", got)
	}
}
