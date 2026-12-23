package rules

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

// The rule packs in the repository must import cleanly, or a player finds out in a match.
func TestSharedRulePacksImport(t *testing.T) {
	packs, _ := filepath.Glob("../../../rules/*.json")
	for _, path := range packs {
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		var f File
		if err := json.Unmarshal(raw, &f); err != nil {
			t.Fatalf("%s: %v", path, err)
		}
		s, _ := openTest(t, t.TempDir())
		if n, err := s.Import(f); err != nil || n != len(f.Custom) {
			t.Errorf("%s: imported %d of %d: %v", path, n, len(f.Custom), err)
		}
		if got := s.Get(); len(got.Custom) != len(f.Custom) {
			t.Errorf("%s: two rules share an id", path)
		}
	}
}
