package server

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"time"

	"gourdian/internal/coaching/rules"
)

const (
	packCheckEvery = 3 * time.Hour
	packTimeout    = 15 * time.Second
	packMaxBytes   = 2 << 20
)

// KeepRules puts the shipped rule pack in place, then looks at url for a newer one until ctx
// ends: the app runs in the tray for days, so once at the start isn't enough.
func (s *Server) KeepRules(ctx context.Context, shipped []byte, url string) {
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

func (s *Server) syncPack(data []byte, from string) {
	pack, err := rules.ParsePack(data)
	if err != nil {
		s.log.Warn("coaching rules not updated", "from", from, "err", err)
		return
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
