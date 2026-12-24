package rules

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"slices"

	"gourdian/internal/coaching/coach"
)

// Pack is a set of rules kept up to date from outside: it comes with the app, and newer versions
// can follow without a new installer. It is an exported rules file with a version.
type Pack struct {
	Version int `json:"version"`
	File
}

const packFile = "rulepack.json"

// retired are rules that were handed out as a file before packs kept track of themselves.
var retired = []string{"custom-lane-respawn", "custom-lane-map", "custom-lane-q-pro"}

func ParsePack(data []byte) (Pack, error) {
	var p Pack
	if err := json.Unmarshal(data, &p); err != nil {
		return p, fmt.Errorf("rule pack: %w", err)
	}
	if p.Version < 1 || len(p.Custom) == 0 {
		return p, errors.New("rule pack: no version or no rules in it")
	}
	return p, nil
}

// SyncPack brings the pack's rules up to date and says whether anything changed. The player's
// own changes win: a rule they edited or deleted stays that way, and one they switched off is
// updated but stays off. What the last pack held is kept in dir, which is how they are told apart.
func (s *Store) SyncPack(p Pack, dir string) (bool, error) {
	path := filepath.Join(dir, packFile)
	var last Pack
	data, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return false, err
	}
	first := err != nil
	if !first {
		if err := json.Unmarshal(data, &last); err != nil {
			return false, fmt.Errorf("%s: %w", path, err)
		}
	}
	if p.Version <= last.Version {
		return false, nil
	}

	// Everything is worked out first and saved once: a hundred rules saved one by one take seconds.
	s.mu.Lock()
	defer s.mu.Unlock()
	mine := clone(s.file)
	remove := func(id string) {
		mine.Custom = slices.DeleteFunc(mine.Custom, func(r coach.RuleSpec) bool { return r.ID == id })
	}
	find := func(list []coach.RuleSpec, id string) (coach.RuleSpec, bool) {
		if i := slices.IndexFunc(list, func(r coach.RuleSpec) bool { return r.ID == id }); i >= 0 {
			return list[i], true
		}
		return coach.RuleSpec{}, false
	}
	// Switching a rule off isn't editing it.
	same := func(a, b coach.RuleSpec) bool {
		a.Enabled = b.Enabled
		return reflect.DeepEqual(a, b)
	}

	var errs []error
	var kept []coach.RuleSpec // what this pack leaves behind, for the next one to compare with
	for _, spec := range p.Custom {
		old, had := find(last.Custom, spec.ID)
		// A rule from a newer app than this one waits for the update; the one in use stays.
		if err := spec.Validate(); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", spec.Name, err))
			if had {
				kept = append(kept, old)
			}
			continue
		}
		kept = append(kept, spec)
		now, have := find(mine.Custom, spec.ID)
		switch {
		case had && !have: // deleted by the player
			continue
		case had && !same(now, old): // edited by the player
			continue
		case have:
			spec.Enabled = spec.Enabled && now.Enabled
		}
		if i := slices.IndexFunc(mine.Custom, func(r coach.RuleSpec) bool { return r.ID == spec.ID }); i >= 0 {
			mine.Custom[i] = spec
		} else {
			mine.Custom = append(mine.Custom, spec)
		}
	}
	gone := func(id string) bool { _, still := find(p.Custom, id); return !still }
	for _, old := range last.Custom {
		if now, have := find(mine.Custom, old.ID); have && gone(old.ID) && same(now, old) {
			remove(old.ID)
		}
	}
	if first {
		for _, id := range retired {
			if _, have := find(mine.Custom, id); have && gone(id) {
				remove(id)
			}
		}
	}
	for id, o := range p.Overrides {
		now, have := mine.Overrides[id]
		old, had := last.Overrides[id]
		if had && !have || have && !(had && reflect.DeepEqual(now, stored(old, id))) {
			continue
		}
		o, err := checkOverride(id, o)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		mine.Overrides[id] = o
	}
	before := s.file
	s.file = mine
	if err := s.save(); err != nil {
		s.file = before
		return false, errors.Join(append(errs, err)...)
	}

	p.Custom = kept
	if data, err = json.Marshal(p); err != nil {
		return true, errors.Join(append(errs, err)...)
	}
	return true, errors.Join(append(errs, os.WriteFile(path, data, 0o644))...)
}

// stored is an override as SetOverride keeps it.
func stored(o coach.RuleOverride, id string) coach.RuleOverride {
	if o.Spec == nil {
		return o
	}
	spec := *o.Spec
	spec.ID, spec.Enabled = id, true
	return coach.RuleOverride{Spec: &spec}
}
