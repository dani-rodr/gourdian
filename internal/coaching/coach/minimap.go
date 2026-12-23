package coach

import (
	"cmp"
	"math"
	"slices"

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
	f := &MapFacts{Zone: zone(s.Hero.XPos, s.Hero.YPos, team)}
	// An illusion or a clone shows as a second icon of the same hero, so the nearest is kept.
	near := map[string]MapHero{}
	sides := map[string]bool{}
	fronts := map[string]float64{}
	for _, b := range s.Minimap {
		switch {
		case b.Hero():
			if b.UnitName == s.Hero.Name && b.Team == team {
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
