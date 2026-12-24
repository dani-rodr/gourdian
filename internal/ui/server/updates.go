package server

import (
	"context"
	"net/http"
	"os"
	"sync"
	"time"

	"gourdian/internal/sys/appupdate"
	"gourdian/internal/sys/buildinfo"
	rulepack "gourdian/rules"
)

// updates is where "Check for updates" looks. Tests point it elsewhere.
type updates struct {
	mu                  sync.Mutex // one check or install at a time
	pack, guide, latest string
	install             func(path string) error
}

func newUpdates() *updates {
	return &updates{pack: rulepack.URL, guide: rulepack.GuideURL, latest: appupdate.Latest, install: appupdate.Run}
}

type updateStatus struct {
	Running string `json:"running"`
	// Latest is the newest release, "" when GitHub couldn't be asked.
	Latest     string `json:"latest"`
	Newer      bool   `json:"newer"`
	CanInstall bool   `json:"can_install"`
	Page       string `json:"page"`
	// Rules is updated, current, after_match or failed.
	Rules string `json:"rules"`
}

// handleUpdates checks for newer rules, which it takes into use, and for a newer app, which it
// only reports.
func (s *Server) handleUpdates(w http.ResponseWriter, r *http.Request) {
	s.updates.mu.Lock()
	defer s.updates.mu.Unlock()
	st := updateStatus{Running: buildinfo.Version, CanInstall: appupdate.CanInstall, Page: appupdate.Page}
	if rel, err := appupdate.Find(r.Context(), s.updates.latest); err != nil {
		s.log.Warn("couldn't look for a newer app", "err", err)
	} else {
		st.Latest, st.Newer = rel.Version, rel.NewerThan(buildinfo.Version)
	}
	st.Rules = s.updateRules(r.Context())
	writeJSON(w, st)
}

func (s *Server) updateRules(ctx context.Context) string {
	pack, err := fetchPack(ctx, s.updates.pack)
	if err != nil {
		s.log.Warn("couldn't look for newer coaching rules", "err", err)
		return "failed"
	}
	guide, err := fetchPack(ctx, s.updates.guide)
	if err != nil {
		s.log.Warn("couldn't look for a newer coaching guide", "err", err)
		return "failed"
	}
	if s.engine.Snapshot(s.cfg.Settings()).InMatch {
		s.bg.Go(func(ctx context.Context) {
			if s.waitForMatchEnd(ctx) {
				s.syncPack(pack, "GitHub")
				s.keepGuide(guide)
			}
		})
		return "after_match"
	}
	rules, text := s.syncPack(pack, "GitHub"), s.keepGuide(guide)
	if rules || text {
		return "updated"
	}
	return "current"
}

// handleInstallUpdate downloads the newest installer and starts it, which closes this copy.
func (s *Server) handleInstallUpdate(w http.ResponseWriter, r *http.Request) {
	s.updates.mu.Lock()
	defer s.updates.mu.Unlock()
	if s.engine.Snapshot(s.cfg.Settings()).InMatch {
		http.Error(w, "You're in a match. Install it when the match is over.", http.StatusConflict)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Minute)
	defer cancel()
	rel, err := appupdate.Find(ctx, s.updates.latest)
	if err != nil {
		s.failed(w, http.StatusBadGateway, "Couldn't reach GitHub. Try again in a minute.", err)
		return
	}
	if !rel.NewerThan(buildinfo.Version) {
		http.Error(w, "You already have the newest version.", http.StatusConflict)
		return
	}
	dir, err := os.MkdirTemp("", "gourdian-update-")
	if err != nil {
		s.failed(w, http.StatusInternalServerError, "Couldn't make room for the download.", err)
		return
	}
	path, err := rel.Download(ctx, dir)
	if err == nil {
		// A match may have started while it downloaded.
		if s.engine.Snapshot(s.cfg.Settings()).InMatch {
			os.RemoveAll(dir)
			http.Error(w, "You're in a match. Install it when the match is over.", http.StatusConflict)
			return
		}
		err = s.updates.install(path)
	}
	if err != nil {
		os.RemoveAll(dir)
		s.failed(w, http.StatusBadGateway, "The update couldn't be installed. Download it from the release page instead.", err)
		return
	}
	s.log.Info("installing an update", "version", rel.Version)
	writeJSON(w, map[string]string{"status": "installing", "version": rel.Version})
}
