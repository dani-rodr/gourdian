package server

import (
	"cmp"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"
)

// enemyNotes is what the player typed in about the other side: who they are, and the items the
// player has seen on them. Dota's feed has neither, and looking it up is a habit worth having.
type enemyNotes struct {
	mu      sync.Mutex
	matchID string // "" until the notes belong to a match
	done    string // the last match that finished, which new notes can't be about
	at      time.Time
	list    []enemyNote
}

type enemyNote struct {
	ID    int    `json:"id"`
	Items string `json:"items,omitempty"`
	seen  bool   // shown by the minimap, so certain, where a typed hero can be a slip
}

const (
	// notesFresh is how long notes made with no match running wait for one.
	notesFresh   = 20 * time.Minute
	maxEnemies   = 5
	maxItemsNote = 120
)

// lobbyMatch is the id every lobby and practice game shares.
const lobbyMatch = "0"

func (n *enemyNotes) over(matchID string) bool {
	return matchID != "" && matchID != lobbyMatch && matchID == n.done
}

// claim gives notes made before a match to the first match that asks. It needs the lock.
func (n *enemyNotes) claim(matchID string) bool {
	if n.over(matchID) {
		matchID = ""
	}
	if n.matchID == "" && matchID != "" && len(n.list) > 0 && time.Since(n.at) <= notesFresh {
		n.matchID = matchID
	}
	return n.matchID == matchID
}

func (n *enemyNotes) forMatch(matchID string) []enemyNote {
	n.mu.Lock()
	defer n.mu.Unlock()
	if !n.claim(matchID) {
		return nil
	}
	return slices.Clone(n.list)
}

func (n *enemyNotes) heroes(matchID string) []int {
	var ids []int
	for _, e := range n.forMatch(matchID) {
		ids = append(ids, e.ID)
	}
	return ids
}

func (n *enemyNotes) itemLines(matchID string, name func(int) string) []string {
	var out []string
	for _, e := range n.forMatch(matchID) {
		if e.Items != "" {
			out = append(out, name(e.ID)+": "+e.Items)
		}
	}
	return out
}

func (n *enemyNotes) set(matchID string, list []enemyNote) {
	n.mu.Lock()
	if n.over(matchID) {
		matchID = "" // Dota still shows the last match; these are for the next one
	}
	n.matchID, n.at, n.list = matchID, time.Now(), slices.Clone(list)
	n.mu.Unlock()
}

// clear forgets a finished match; lobby games share one match id, so the id alone can't tell
// the next one apart.
func (n *enemyNotes) clear(matchID string) {
	n.mu.Lock()
	n.done, n.matchID, n.list = matchID, "", nil
	n.mu.Unlock()
}

// saw adds the heroes the minimap has shown and says whether that changed anything. On a full
// list one takes the place of a typed hero nobody has seen.
func (n *enemyNotes) saw(matchID string, ids []int) bool {
	n.mu.Lock()
	defer n.mu.Unlock()
	if !n.claim(matchID) {
		n.matchID, n.at, n.list = matchID, time.Now(), nil
	}
	changed := false
	for _, id := range ids {
		if i := slices.IndexFunc(n.list, func(e enemyNote) bool { return e.ID == id }); i >= 0 {
			n.list[i].seen = true
			continue
		}
		if len(n.list) < maxEnemies {
			n.list = append(n.list, enemyNote{ID: id, seen: true})
		} else if i := slices.IndexFunc(n.list, func(e enemyNote) bool { return !e.seen }); i >= 0 {
			n.list[i] = enemyNote{ID: id, seen: true}
		} else {
			continue
		}
		changed = true
	}
	return changed
}

func (n *enemyNotes) seenCount(matchID string) int {
	count := 0
	for _, e := range n.forMatch(matchID) {
		if e.seen {
			count++
		}
	}
	return count
}

// noteSeenEnemies fills in the enemy heroes as the minimap shows them, so nobody has to type them.
func (s *Server) noteSeenEnemies(matchID string) {
	names := s.engine.SeenEnemies()
	if matchID == "" || len(names) <= s.enemies.seenCount(matchID) {
		return
	}
	var ids []int
	for _, h := range s.data.Heroes() {
		if slices.Contains(names, h.Name) {
			ids = append(ids, h.ID)
		}
	}
	if len(ids) > 0 && s.enemies.saw(matchID, ids) {
		ours, theirs := s.lineup(matchID)
		s.engine.SetLineup(matchID, ours, theirs)
		s.dirty.Store(true)
	}
}

// joined is the enemies the player typed or saw, then those the draft reading adds, five at most.
func joined(typed, read []int) []int {
	out := slices.Clone(typed)
	for _, id := range read {
		if len(out) < maxEnemies && !slices.Contains(out, id) {
			out = append(out, id)
		}
	}
	return out
}

type enemyHero struct {
	ID   int    `json:"id"`
	Name string `json:"name"`
}

func (s *Server) handleEnemies(w http.ResponseWriter, _ *http.Request) {
	heroes := []enemyHero{}
	for _, h := range s.data.Heroes() {
		heroes = append(heroes, enemyHero{h.ID, h.LocalizedName})
	}
	slices.SortFunc(heroes, func(a, b enemyHero) int { return cmp.Compare(a.Name, b.Name) })
	matchID := s.engine.Snapshot(s.cfg.Settings()).MatchID
	enemies := s.enemies.forMatch(matchID)
	if enemies == nil {
		enemies = []enemyNote{}
	}
	writeJSON(w, map[string]any{"heroes": heroes, "enemies": enemies, "match_id": matchID})
}

func (s *Server) handleSaveEnemies(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Enemies []enemyNote `json:"enemies"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8<<10)).Decode(&body); err != nil {
		http.Error(w, "bad list: "+err.Error(), http.StatusBadRequest)
		return
	}
	var list []enemyNote
	for _, e := range body.Enemies {
		if _, ok := s.data.Hero(e.ID); !ok {
			http.Error(w, "that isn't a hero the trainer knows", http.StatusBadRequest)
			return
		}
		if slices.ContainsFunc(list, func(o enemyNote) bool { return o.ID == e.ID }) {
			continue
		}
		// One line each: the note goes into a list the coach reads.
		note := []rune(strings.Join(strings.Fields(e.Items), " "))
		e.Items = string(note[:min(len(note), maxItemsNote)])
		list = append(list, e)
	}
	if len(list) > maxEnemies {
		http.Error(w, "a team has five heroes", http.StatusBadRequest)
		return
	}
	matchID := s.engine.Snapshot(s.cfg.Settings()).MatchID
	s.enemies.set(matchID, list)
	if matchID != "" {
		ours, theirs := s.lineup(matchID)
		s.engine.SetLineup(matchID, ours, theirs)
	}
	s.dirty.Store(true)
	writeJSON(w, map[string]any{"enemies": len(list)})
}
