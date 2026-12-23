package gsi

import "strings"

// Blip is one icon on the player's own minimap. Dota sends only what that minimap shows, so an
// enemy is here for as long as the player's team can see them and no longer.
type Blip struct {
	XPos     int    `json:"xpos"`
	YPos     int    `json:"ypos"`
	Image    string `json:"image"`
	Team     int    `json:"team"`
	UnitName string `json:"unitname"`
}

const heroPrefix = "npc_dota_hero_"

// Hero is whether the icon is a hero, whichever side it is on.
func (b Blip) Hero() bool { return strings.HasPrefix(b.UnitName, heroPrefix) }

// LaneCreep is whether the icon is a creep of one of the two teams rather than a neutral.
func (b Blip) LaneCreep() bool {
	return b.Image == "minimap_creep" && (b.Team == TeamNumber("radiant") || b.Team == TeamNumber("dire"))
}
