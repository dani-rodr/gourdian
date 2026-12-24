package coach

import (
	"cmp"
	"maps"
	"math"
	"regexp"
	"slices"
	"strings"

	"gourdian/internal/game/dota"
	"gourdian/internal/game/gsi"
)

// aloneRange is how far away an ally can be and still help in a fight within a few seconds.
const aloneRange = 1800

// MapFacts is what the player's minimap shows at one moment, worked out for the AI coach.
type MapFacts struct {
	// Zone is where the player stands.
	Zone string
	// Allies are the other heroes of the player's team, the nearest first.
	Allies []MapHero
	// Enemies are only those the player's team can see right now, the nearest first.
	Enemies []MapHero
	// Waves says how far the player's creeps have got in each lane that has any.
	Waves []WaveFact
	// Towers is the first enemy tower still standing in each lane.
	Towers []string
}

type MapHero struct {
	Name     string // npc_dota_hero_axe
	Zone     string
	Distance int
}

type WaveFact struct{ Lane, Where string }

// mapFacts is nil when Dota sent no minimap, which an install from before it was asked for won't.
func mapFacts(s *gsi.State) *MapFacts {
	if s == nil || s.Hero == nil || s.Player == nil || len(s.Minimap) == 0 {
		return nil
	}
	team := gsi.TeamNumber(s.Player.TeamName)
	if team == 0 {
		return nil
	}
	f := &MapFacts{Zone: zone(s.Hero.XPos, s.Hero.YPos, team), Towers: enemyTowers(s, team)}
	// An illusion or a clone shows as a second icon of the same hero, so the nearest is kept.
	near := map[string]MapHero{}
	sides := map[string]bool{}
	fronts := map[string]float64{}
	ours := ownHeroes(s, team)
	for _, b := range s.Minimap {
		switch {
		case b.Hero():
			// The enemy can make illusions of the player's own team, which are no extra enemies.
			if b.UnitName == s.Hero.Name || b.Team != team && ours[b.UnitName] {
				continue
			}
			d := int(math.Hypot(float64(b.XPos-s.Hero.XPos), float64(b.YPos-s.Hero.YPos)))
			if old, ok := near[b.UnitName]; ok && old.Distance <= d {
				continue
			}
			near[b.UnitName] = MapHero{Name: b.UnitName, Zone: zone(b.XPos, b.YPos, team), Distance: d}
			sides[b.UnitName] = b.Team == team
		case b.LaneCreep() && b.Team == team:
			lane := laneOf(b.XPos, b.YPos)
			if lane == "" {
				continue
			}
			depth := depth(b.XPos, b.YPos, team)
			if old, ok := fronts[lane]; !ok || depth > old {
				fronts[lane] = depth
			}
		}
	}
	for name, h := range near {
		if sides[name] {
			f.Allies = append(f.Allies, h)
		} else {
			f.Enemies = append(f.Enemies, h)
		}
	}
	byDistance := func(a, b MapHero) int {
		return cmp.Or(cmp.Compare(a.Distance, b.Distance), cmp.Compare(a.Name, b.Name))
	}
	slices.SortFunc(f.Allies, byDistance)
	slices.SortFunc(f.Enemies, byDistance)
	for _, lane := range []string{"top", "middle", "bottom"} {
		if d, ok := fronts[lane]; ok {
			f.Waves = append(f.Waves, WaveFact{Lane: lane, Where: half(d)})
		}
	}
	return f
}

// depth is how far a spot is toward the enemy base: negative on the player's own half, about
// ±7000 at the two ancients. The river runs from the top left to the bottom right corner.
func depth(x, y, team int) float64 {
	d := float64(x+y) / 2
	if team == gsi.TeamNumber("dire") {
		return -d
	}
	return d
}

func half(depth float64) string {
	switch {
	case depth > 1200:
		return "on the enemy half"
	case depth < -1200:
		return "on the player's own half"
	}
	return "around the river"
}

// laneOf is the lane a spot is on, or "" for the jungle, the river and the bases.
func laneOf(x, y int) string {
	switch {
	case x < -5000 && y < -5000, x > 5000 && y > 5000:
		return ""
	case x < -5000, y > 5000:
		return "top"
	case y < -5000, x > 5000:
		return "bottom"
	case x-y < 1200 && y-x < 1200:
		return "middle"
	}
	return ""
}

func zone(x, y, team int) string {
	d := depth(x, y, team)
	switch {
	case d < -5000:
		return "in the player's own base"
	case d > 5000:
		return "in the enemy base"
	}
	if lane := laneOf(x, y); lane != "" {
		return lane + " lane, " + half(d)
	}
	if half(d) == "around the river" {
		return "at the river"
	}
	return "in the jungle, " + half(d)
}

// alone is whether the minimap shows no living ally close enough to help. Without a minimap
// nobody knows, and it is false.
func alone(s *gsi.State) bool {
	f := mapFacts(s)
	return f != nil && s.Hero.Alive && (len(f.Allies) == 0 || f.Allies[0].Distance > aloneRange)
}

const (
	foeRange = 3000
	// foeNear is how close an enemy is when they can be on the player within a few seconds.
	foeNear = 2500
	// foeSeconds is how long an enemy has to be seen in the player's lane to be laning there: a
	// rotation or someone passing through to a rune is gone sooner.
	foeSeconds = 12
	foeFrom    = 10
	foeUntil   = 300
)

// laneFoes works out who the player is laning against, and with, from who the minimap shows
// beside them.
type laneFoes struct {
	seen map[string]int // enemies' game seconds in the player's lane, by Dota's hero name
	with map[string]int // the same for allies
	at   int
}

func (l *laneFoes) observe(s *gsi.State) {
	clock := s.Map.ClockTime
	if clock < foeFrom || clock > foeUntil || clock == l.at || len(s.Minimap) == 0 || !s.Hero.Alive {
		return
	}
	// Dota posts several times a second, and after a gap one sighting still counts for one.
	l.at = clock
	team, lane := gsi.TeamNumber(s.Player.TeamName), laneOf(s.Hero.XPos, s.Hero.YPos)
	if lane == "" || team == 0 {
		return
	}
	foes, allies := map[string]bool{}, map[string]bool{}
	for _, b := range s.Minimap {
		near := math.Hypot(float64(b.XPos-s.Hero.XPos), float64(b.YPos-s.Hero.YPos)) <= foeRange
		switch {
		case !b.Hero() || !near || laneOf(b.XPos, b.YPos) != lane:
		case b.Team != team:
			foes[b.UnitName] = true
		case b.UnitName != s.Hero.Name:
			allies[b.UnitName] = true
		}
	}
	if l.seen == nil {
		l.seen, l.with = map[string]int{}, map[string]int{}
	}
	for name := range foes {
		l.seen[name]++
	}
	for name := range allies {
		l.with[name]++
	}
}

// partner is the ally who has shared the player's lane the longest, or "" when nobody has.
func (l *laneFoes) partner() string {
	best := ""
	for name, n := range l.with {
		if n >= foeSeconds && (best == "" || n > l.with[best] || n == l.with[best] && name < best) {
			best = name
		}
	}
	return best
}

// names are the enemies laning against the player, the most seen first.
func (l *laneFoes) names() []string {
	var out []string
	for name, n := range l.seen {
		if n >= foeSeconds {
			out = append(out, name)
		}
	}
	slices.SortFunc(out, func(a, b string) int { return cmp.Or(cmp.Compare(l.seen[b], l.seen[a]), cmp.Compare(a, b)) })
	return out
}

func (l *laneFoes) has(hero string) bool { return l.seen["npc_dota_hero_"+hero] >= foeSeconds }

// ownLane is where a position usually lanes: Dota keeps each side's safe lane on the same side
// of the map every game. It is "" for a position that has no lane to itself.
func ownLane(role, team string) string {
	radiant := team == "radiant"
	switch role {
	case dota.Mid:
		return "middle lane"
	case dota.Carry, dota.HardSupport:
		if radiant {
			return "bottom lane, their safe lane"
		}
		return "top lane, their safe lane"
	case dota.Offlane, dota.SoftSupport:
		if radiant {
			return "top lane, their off lane"
		}
		return "bottom lane, their off lane"
	}
	return ""
}

// DeathScene is where a death happened and who the minimap showed around it. What did the
// killing isn't in Dota's feed.
type DeathScene struct {
	Zone    string // "" when Dota sent no minimap
	Allies  int
	Enemies []string
}

func deathScene(s *gsi.State) DeathScene {
	f := mapFacts(s)
	if f == nil {
		return DeathScene{}
	}
	d := DeathScene{Zone: f.Zone}
	for _, h := range f.Allies {
		if h.Distance <= aloneRange {
			d.Allies++
		}
	}
	for _, h := range f.Enemies {
		if h.Distance <= foeNear {
			d.Enemies = append(d.Enemies, h.Name)
		}
	}
	return d
}

var enemyTower = regexp.MustCompile(`^npc_dota_(?:good|bad)guys_tower([123])_(top|mid|bot)$`)

// enemyTowers says which of the enemy's outer towers is first in each lane, or nothing when the
// minimap shows none of their buildings.
func enemyTowers(s *gsi.State, team int) []string {
	first := map[string]string{}
	shown := false
	for _, b := range s.Minimap {
		if b.Team == team || !strings.HasPrefix(b.Image, "minimap_tower") {
			continue
		}
		shown = true
		if m := enemyTower.FindStringSubmatch(b.UnitName); m != nil && (first[m[2]] == "" || m[1] < first[m[2]]) {
			first[m[2]] = m[1]
		}
	}
	if !shown {
		return nil
	}
	var out []string
	for _, lane := range []struct{ id, name string }{{"top", "top"}, {"mid", "middle"}, {"bot", "bottom"}} {
		if tier := first[lane.id]; tier != "" {
			out = append(out, lane.name+" tier "+tier)
		} else {
			out = append(out, lane.name+" all down")
		}
	}
	return out
}

// outnumbered is whether at least two enemies are in sight near the player and there are more
// of them than of the player's team, the player included. On seven recorded games four in ten
// of these came less than half a minute before a death.
func outnumbered(s *gsi.State) bool {
	f := mapFacts(s)
	if f == nil || !s.Hero.Alive {
		return false
	}
	foes := within(f.Enemies, foeNear)
	return foes >= 2 && foes > within(f.Allies, aloneRange)+1
}

// ownHeroes is every hero with an icon on the player's own side.
func ownHeroes(s *gsi.State, team int) map[string]bool {
	out := map[string]bool{s.Hero.Name: true}
	for _, b := range s.Minimap {
		if b.Hero() && b.Team == team {
			out[b.UnitName] = true
		}
	}
	return out
}

// roster remembers which heroes are on each side and when an enemy was last on the minimap.
type roster struct {
	allies  map[string]bool
	enemies map[string]sighting
}

type sighting struct {
	clock int
	zone  string
}

const teammates = 4

func (r *roster) observe(s *gsi.State) {
	team := gsi.TeamNumber(s.Player.TeamName)
	if team == 0 || len(s.Minimap) == 0 {
		return
	}
	if r.allies == nil {
		r.allies, r.enemies = map[string]bool{}, map[string]sighting{}
	}
	// The whole team is on the map before the horn, so the first four are the real ones and a
	// fifth is an illusion of an enemy.
	for name := range ownHeroes(s, team) {
		if name != s.Hero.Name && len(r.allies) < teammates {
			r.allies[name] = true
		}
	}
	for _, b := range s.Minimap {
		if !b.Hero() || b.Team == team || b.UnitName == s.Hero.Name || r.allies[b.UnitName] {
			continue
		}
		if _, known := r.enemies[b.UnitName]; known || len(r.enemies) < teammates+1 {
			r.enemies[b.UnitName] = sighting{clock: s.Map.ClockTime, zone: zone(b.XPos, b.YPos, team)}
		}
	}
}

// Missing is an enemy who isn't in sight: they may be dead, in their base or on the way.
type Missing struct {
	Name, Zone string
	Ago        int
}

func (r *roster) missing(clock int) []Missing {
	var out []Missing
	for name, at := range r.enemies {
		if ago := clock - at.clock; ago > 0 {
			out = append(out, Missing{Name: name, Zone: at.zone, Ago: ago})
		}
	}
	slices.SortFunc(out, func(a, b Missing) int { return cmp.Or(cmp.Compare(a.Ago, b.Ago), cmp.Compare(a.Name, b.Name)) })
	return out
}

// SeenEnemies is every enemy hero the minimap has shown this match, by Dota's names.
func (e *Engine) SeenEnemies() []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.match == nil {
		return nil
	}
	return slices.Sorted(maps.Keys(e.match.roster.enemies))
}

// cloneScenes copies the names too, since whoever reads them puts better ones in their place.
func cloneScenes(in []DeathScene) []DeathScene {
	out := slices.Clone(in)
	for i := range out {
		out[i].Enemies = slices.Clone(out[i].Enemies)
	}
	return out
}

// within counts the heroes no further away than reach.
func within(list []MapHero, reach int) int {
	n := 0
	for _, h := range list {
		if h.Distance <= reach {
			n++
		}
	}
	return n
}

func enemiesNear(s *gsi.State) int {
	f := mapFacts(s)
	if f == nil {
		return 0
	}
	return within(f.Enemies, foeNear)
}
