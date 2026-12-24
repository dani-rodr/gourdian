package server

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"gourdian/internal/coaching/rules"
	"gourdian/internal/game/dota"
)

const (
	packCheckEvery = 3 * time.Hour
	packTimeout    = 15 * time.Second
	packMaxBytes   = 2 << 20
)

// guideFile is the newest coaching guide fetched, for a start without a connection.
const (
	guideFile = "coaching.md"
	// maxGuide keeps the guide a page or two: it goes along with every live question.
	maxGuide = 12000
)

var guideVersion = regexp.MustCompile(`^<!-- version: (\d+) -->\s*`)

// guide is the coaching guide in use.
type guide struct {
	mu      sync.Mutex
	version int
	text    string
}

// UseGuide takes a coaching guide into use if it is newer than the one there, or than the one
// kept from an earlier start, and says whether it did.
func (s *Server) UseGuide(data []byte) bool {
	s.guide.mu.Lock()
	defer s.guide.mu.Unlock()
	if s.guide.version == 0 {
		if kept, err := os.ReadFile(filepath.Join(s.workDir, guideFile)); err == nil {
			s.guide.take(kept)
		}
	}
	if !s.guide.take(data) {
		return false
	}
	s.log.Info("coaching guide in use", "version", s.guide.version)
	return true
}

func (g *guide) take(data []byte) bool {
	m := guideVersion.FindSubmatch(data)
	if m == nil || len(data) > maxGuide {
		return false
	}
	version, err := strconv.Atoi(string(m[1]))
	if err != nil || version <= g.version {
		return false
	}
	g.version, g.text = version, strings.TrimSpace(string(data[len(m[0]):]))
	return true
}

// coachingGuide is the guide for a support, whom it is written for, and "" for the rest.
func (s *Server) coachingGuide(role string) string {
	if role != dota.HardSupport && role != dota.SoftSupport {
		return ""
	}
	s.guide.mu.Lock()
	defer s.guide.mu.Unlock()
	return s.guide.text
}

// KeepRules puts the shipped rule pack in place, then looks at url for a newer one until ctx
// ends: the app runs in the tray for days, so once at the start isn't enough.
func (s *Server) KeepRules(ctx context.Context, shipped []byte, url, guideURL string) {
	s.syncPack(shipped, "the app")
	for {
		if s.cfg.Settings().RuleUpdates {
			if data, err := fetchPack(ctx, url); err != nil {
				s.log.Info("couldn't look for newer coaching rules; keeping the ones in use", "err", err)
			} else if !s.waitForMatchEnd(ctx) {
				return
			} else {
				s.syncPack(data, "GitHub")
			}
			if data, err := fetchPack(ctx, guideURL); err != nil {
				s.log.Info("couldn't look for a newer coaching guide; keeping the one in use", "err", err)
			} else {
				s.keepGuide(data)
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(packCheckEvery):
		}
	}
}

// waitForMatchEnd keeps rules from changing under a match; false means the app is closing.
func (s *Server) waitForMatchEnd(ctx context.Context) bool {
	for s.engine.Snapshot(s.cfg.Settings()).InMatch {
		select {
		case <-ctx.Done():
			return false
		case <-time.After(time.Minute):
		}
	}
	return true
}

// keepGuide takes a guide into use and keeps it for the next start, if it is newer.
func (s *Server) keepGuide(data []byte) bool {
	if !s.UseGuide(data) {
		return false
	}
	if err := os.WriteFile(filepath.Join(s.workDir, guideFile), data, 0o644); err != nil {
		s.log.Warn("couldn't keep the newer coaching guide for the next start", "err", err)
	}
	return true
}

// syncPack says whether it changed anything.
func (s *Server) syncPack(data []byte, from string) bool {
	pack, err := rules.ParsePack(data)
	if err != nil {
		s.log.Warn("coaching rules not updated", "from", from, "err", err)
		return false
	}
	changed, err := s.rules.SyncPack(pack, s.workDir)
	if err != nil {
		s.log.Warn("some coaching rules weren't updated; a newer app may be needed", "from", from, "err", err)
	}
	if changed {
		s.applyRules()
		s.dirty.Store(true)
		s.log.Info("coaching rules updated", "from", from, "version", pack.Version, "rules", len(pack.Custom))
	}
	return changed
}

func fetchPack(ctx context.Context, url string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, packTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%s: %s", url, resp.Status)
	}
	return io.ReadAll(io.LimitReader(resp.Body, packMaxBytes))
}
