package server

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"gourdian/internal/ai"
	"gourdian/internal/ai/prompts"
	"gourdian/internal/coaching/coach"
	"gourdian/internal/data/ingest"
	"gourdian/internal/game/dota"
	"gourdian/internal/game/gsi"
	"gourdian/internal/game/model"
	"gourdian/internal/sys/config"
)

const (
	aiTimeout      = 90 * time.Second
	reviewTimeout  = 3 * time.Minute
	aiFirstAsk     = 180
	aiDeathSpacing = 45
	// aiQuestionSpacing keeps rules that fire together, or one that fires too often, from
	// sending the coach a stream of questions.
	aiQuestionSpacing = 20
	// aiDeathWait is how long a question about a death waits for its turn: long enough for the
	// spacing or an answer on its way to pass, short enough that the player is likely still dead.
	aiDeathWait = 25
)

// noticeAIProblem tells the player about a paused coach on the HUD and by voice, but only in a
// match: outside one, such as when the app starts with Windows, the dashboard banner is enough.
func (s *Server) noticeAIProblem() {
	set := s.cfg.Settings()
	snap := s.engine.Snapshot(set)
	h := s.providers.Banner()
	if !snap.InMatch || h.Problem == "" || !s.ai.noticePending.CompareAndSwap(true, false) {
		return
	}
	tip := coach.Tip{Rule: "ai_problem", Category: "system", Severity: coach.Warn, Text: h.Message, Clock: snap.Clock, At: time.Now(),
		Speech: "The AI coach is paused. Check the dashboard."}
	s.emitTips(snap.MatchID, []coach.Tip{tip}, set)
}

type aiState struct {
	busy atomic.Bool
	// noticePending is set when a problem hasn't been announced in a match yet.
	noticePending atomic.Bool

	mu      sync.Mutex
	matchID string
	asked   bool
	lastAsk int
	waiting deathQuestion
	said    []string // the coach's latest answer, as read aloud
	// asks is the requests made on the trainer's own initiative this match, which the cap is on.
	asks int

	usage aiUsage
}

// aiUsage counts the requests sent to the AI coach since the trainer started, so a player
// paying per request can see what it has asked for.
type aiUsage struct {
	live, drafts, reviews, thisMatch atomic.Int64
}

// aiUsageView is the count as the dashboard shows it.
type aiUsageView struct {
	Live      int64 `json:"live"`
	Drafts    int64 `json:"drafts"`
	Reviews   int64 `json:"reviews"`
	ThisMatch int64 `json:"this_match"`
}

func (u *aiUsage) view() aiUsageView {
	return aiUsageView{Live: u.live.Load(), Drafts: u.drafts.Load(), Reviews: u.reviews.Load(), ThisMatch: u.thisMatch.Load()}
}

// deathQuestion is what to ask about a death once the coach is free.
type deathQuestion struct {
	matchID, text string
	clock         int
}

// afterDeath keeps the question of a death until the coach can take it, and gives it back on
// the updates after, unless a rule has something newer to ask.
func (a *aiState) afterDeath(matchID string, clock int, died bool, question string) string {
	a.mu.Lock()
	defer a.mu.Unlock()
	if died && question != "" {
		a.waiting = deathQuestion{matchID: matchID, text: question, clock: clock}
	}
	w := a.waiting
	if question != "" || w.text == "" || w.matchID != matchID || clock < w.clock || clock-w.clock > aiDeathWait {
		return question
	}
	return w.text
}

func (a *aiState) deathAsked() {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.waiting = deathQuestion{}
}

func (s *Server) maybeAskAI(st *gsi.State, matchID string, res coach.Result, set config.Settings) {
	if !st.InMatch() || st.Map.Paused {
		return
	}
	if !set.AI.Enabled {
		s.sayInstead(res.Tips, set)
		return
	}
	if s.ai.noticePending.Load() {
		s.noticeAIProblem()
	}
	died := slices.ContainsFunc(res.Tips, func(t coach.Tip) bool { return t.Rule == "death" })
	question := ""
	for _, t := range res.Tips {
		question = cmp.Or(question, t.Ask)
	}
	question = s.ai.afterDeath(matchID, st.Map.ClockTime, died, question)
	reason, capped := s.ai.due(matchID, st.Map.ClockTime, died, question != "", s.providers.Ready(), set.AI)
	if capped {
		s.log.Info("the AI coach has reached its cap for this match; it now answers only when asked", "cap", set.AI.MaxPerMatch)
	}
	if reason != reasonQuestion {
		question = ""
	}
	switch {
	case reason != "":
		s.ai.deathAsked()
		s.askAI(reason, question, matchID, set, true, res.Tips...)
	case !s.providers.Ready():
		s.sayInstead(res.Tips, set)
	}
}

// instead is the alert that leaves the talking to the coach: silent, with a question.
func instead(tips []coach.Tip) (coach.Tip, bool) {
	i := slices.IndexFunc(tips, func(t coach.Tip) bool { return t.Quiet && t.Ask != "" && t.Speech != "" })
	if i < 0 {
		return coach.Tip{}, false
	}
	return tips[i], true
}

// sayInstead speaks that alert when the coach can't answer, so a coach that is logged out or
// down doesn't leave the player in silence.
func (s *Server) sayInstead(tips []coach.Tip, set config.Settings) {
	tip, ok := instead(tips)
	if !ok {
		return
	}
	tip.Quiet = false
	if set.Voice == config.VoiceSystem && s.speaker != nil && speakable(tip, set.VoiceLevel) {
		s.speaker.SayIn(set.Language, tip.Speech, tip.SpeechEN, false)
	} else {
		s.hub.publish("tip", tip)
	}
	s.log.Info("the AI coach can't answer; saying the rule's own line", "rule", tip.Rule)
}

const reasonQuestion = "one of the player's rules asked you a question"

// due says why the coach should be asked now, or "" when it shouldn't, and counts the ask
// against the match's cap; capped is true on the ask that reaches it.
func (a *aiState) due(matchID string, clock int, died, question, ready bool, set config.AISettings) (reason string, capped bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.matchID != matchID {
		a.matchID, a.asked, a.lastAsk, a.asks = matchID, false, 0, 0
		a.usage.thisMatch.Store(0)
	}
	limit := set.MaxPerMatch
	switch {
	case !ready || a.busy.Load():
	case limit > 0 && a.asks >= limit:
	case question && (!a.asked || clock-a.lastAsk >= aiQuestionSpacing):
		reason = reasonQuestion
	case died && (!a.asked || clock-a.lastAsk >= aiDeathSpacing):
		reason = "the player just died, so they have time to listen and shop"
	case clock >= aiFirstAsk && (!a.asked || clock-a.lastAsk >= set.Interval):
		reason = "regular check-in"
	}
	if reason != "" {
		a.asked, a.lastAsk = true, clock
		a.asks++
		capped = a.asks == limit
	}
	return reason, capped
}

// unhurried says the player isn't playing right now: they are dead, or waiting for the horn.
func unhurried(snap coach.Snapshot) bool {
	return snap.Clock < 0 || snap.Hero != nil && !snap.Hero.Alive
}

// spoken is what is read aloud of an answer.
func spoken(a prompts.Advice, detail string, unhurried bool) string {
	if detail == config.DetailComplete {
		return a.Text()
	}
	return a.Speech(unhurried)
}

// askAI drops live answers that arrive after the match ended; answers the player asked for are always shown.
// behind are the alerts that led to it, one of which is spoken if the coach fails.
func (s *Server) askAI(reason, question, matchID string, set config.Settings, live bool, behind ...coach.Tip) bool {
	provider, choice, ok := s.providers.Pick(set.AI.Live, set.AI)
	if !ok || !s.ai.busy.CompareAndSwap(false, true) {
		return false
	}
	in := s.aiInput(reason, matchID, set)
	in.Question, in.Guide = question, s.coachingGuide(set.Role)
	in.Unhurried = question != "" && set.VoiceDetail != config.DetailShort && unhurried(in.Snapshot)
	prompt := prompts.Prompt(in)
	s.ai.usage.live.Add(1)
	s.ai.usage.thisMatch.Add(1)
	s.hub.publish("ai_status", "thinking")
	s.bg.Go(func(ctx context.Context) {
		defer s.ai.busy.Store(false)
		defer s.hub.publish("ai_status", "idle")
		ctx, cancel := context.WithTimeout(ctx, aiTimeout)
		defer cancel()
		started := time.Now()
		var suggestions []prompts.Advice
		var err error
		if question != "" {
			var a prompts.Advice
			a, err = prompts.Answer(ctx, provider, choice, set.AI, set.Language, prompt, in.Sees())
			suggestions = []prompts.Advice{a}
		} else {
			var tips []string
			tips, err = prompts.Suggest(ctx, provider, choice, set.AI, set.Language, prompt, in.Sees())
			for _, t := range tips {
				suggestions = append(suggestions, prompts.Advice{Say: t})
			}
		}
		if err != nil {
			s.log.Warn("AI coach failed", "provider", provider.Info().ID, "err", err)
			s.providers.Failed(provider, err)
			// Only while it still fits the moment.
			if time.Since(started) < 30*time.Second {
				s.sayInstead(behind, set)
			}
			return
		}
		snap := s.engine.Snapshot(set)
		if snap.MatchID != matchID || live && !snap.InMatch {
			return
		}
		if len(suggestions) == 0 {
			s.log.Info("AI coach had nothing new to say", "provider", provider.Info().ID)
			return
		}
		tips := make([]coach.Tip, 0, len(suggestions))
		for _, a := range suggestions {
			tips = append(tips, coach.Tip{Rule: "ai", Category: "ai", Severity: coach.Info,
				Text: a.Text(), Speech: spoken(a, set.VoiceDetail, in.Unhurried), Clock: snap.Clock, At: time.Now()})
		}
		said := make([]string, 0, len(tips))
		for _, tip := range tips {
			said = append(said, tip.Speech)
		}
		s.ai.mu.Lock()
		s.ai.said = said
		s.ai.mu.Unlock()
		s.emitTips(matchID, tips, s.cfg.Settings())
		s.log.Info("AI coach answered", "provider", provider.Info().ID, "took", time.Since(started).Round(100*time.Millisecond))
	})
	return true
}

func (s *Server) aiContext(set config.Settings) prompts.Context {
	c := prompts.Context{Profile: set.AI.Profile}
	if recent, err := s.stats.Recent(50); err == nil {
		sum := summarize(recent, s.engine.Rules())
		c.History = prompts.History{Matches: sum.Sample, WinRate: sum.WinRate, AvgDeaths: sum.AvgDeaths,
			AvgGPM: sum.AvgGPM, AvgLH10: sum.AvgLH10}
		for _, h := range sum.Habits {
			if h.Timed {
				c.History.Habits = append(c.History.Habits, fmt.Sprintf("%s %.0fs in every 10 minutes", h.Label, h.PerMatch))
			} else {
				c.History.Habits = append(c.History.Habits, fmt.Sprintf("%s %.1f a match", h.Label, h.PerMatch))
			}
		}
	}
	c.MMR, _ = s.stats.MMR()
	if reviews, err := s.stats.Reviews(); err == nil && len(reviews) > 0 {
		c.Focus = reviews[len(reviews)-1].NextGameFocus
	}
	return c
}

// heroFacts is the hero's roles and the professional item build, from OpenDota, for the AI
// coach. owned lists what the player carries now; it may be empty after a match.
func (s *Server) heroFacts(heroID int, role string, owned []string) *prompts.HeroFacts {
	if heroID == 0 {
		return nil
	}
	info, ok := s.data.Hero(heroID)
	if !ok {
		return nil
	}
	h := &prompts.HeroFacts{Name: info.LocalizedName, Roles: info.Roles, Build: map[string][]string{}, Owned: owned}
	if b := s.data.BuildFor(heroID, role); b != nil {
		h.BuildPosition, h.BuildGames, h.BuildWon = b.Position, b.Games, b.Won
		for _, it := range b.Items {
			h.Build[it.Phase] = append(h.Build[it.Phase], fmt.Sprintf("%s (%dg)", it.DName, it.Cost))
		}
	}
	return h
}

func (s *Server) matchTimeline(matchID string) []model.Sample {
	timeline, err := s.stats.MatchTimeline(matchID)
	if err != nil {
		return nil
	}
	return timeline
}

func (s *Server) aiInput(reason, matchID string, set config.Settings) prompts.Input {
	snap := s.engine.Snapshot(set)
	ctx := s.aiContext(set)
	if snap.Hero != nil {
		var owned []string
		for _, it := range snap.Items {
			switch {
			case it.DName != "":
				owned = append(owned, it.DName)
			case it.Name != "":
				owned = append(owned, it.Name)
			}
		}
		ctx.Hero = s.heroFacts(snap.Hero.ID, set.Role, owned)
	}
	in := prompts.Input{
		Context:  ctx,
		Reason:   reason,
		Role:     set.Role,
		Snapshot: snap,
		Facts:    s.engine.Facts(set.Role),
		Tips:     s.engine.RecentTips(),
		Timeline: s.matchTimeline(matchID),
		Timings:  set.Timings,
	}
	if snap.Hero != nil && snap.InMatch {
		in.Allies, in.Enemies = s.lineupNames(matchID, snap.Hero.ID)
		in.EnemyItems = s.enemies.itemLines(matchID, s.data.HeroName)
	}
	s.nameMapHeroes(&in.Facts)
	return in
}

// nameMapHeroes puts the names players know in place of Dota's own, such as npc_dota_hero_furion.
func (s *Server) nameMapHeroes(f *coach.MatchFacts) {
	names := map[string]string{}
	for _, h := range s.data.Heroes() {
		names[h.Name] = h.LocalizedName
	}
	readable := func(name string) string {
		return cmp.Or(names[name], strings.ReplaceAll(strings.TrimPrefix(name, "npc_dota_hero_"), "_", " "))
	}
	for i, name := range f.LaneEnemies {
		f.LaneEnemies[i] = readable(name)
	}
	for _, d := range f.DeathScenes {
		for i, name := range d.Enemies {
			d.Enemies[i] = readable(name)
		}
	}
	for i, x := range f.Missing {
		f.Missing[i].Name = readable(x.Name)
	}
	if f.LanePartner != "" {
		f.LanePartner = readable(f.LanePartner)
	}
	if f.Map == nil {
		return
	}
	for _, side := range [][]coach.MapHero{f.Map.Allies, f.Map.Enemies} {
		for i, h := range side {
			side[i].Name = readable(h.Name)
		}
	}
}

// reviewMatch skips simulated and practice matches unless forced, so they don't spend subscription usage.
// done, if set, runs once a review that was started has finished, whether or not it was written.
func (s *Server) reviewMatch(m model.MatchSummary, set config.Settings, force bool, detail *ingest.Detail, done func()) bool {
	provider, choice, ok := s.providers.Pick(set.AI.Reviews, set.AI)
	if !ok || !force && (!set.AI.Review || !m.Real()) {
		return false
	}
	labels := map[string]string{}
	for _, r := range s.engine.Rules() {
		labels[r.ID] = cmp.Or(r.Habit, r.Label)
	}
	var warnings []string
	for rule, n := range m.TipCounts {
		if label, ok := labels[rule]; ok {
			warnings = append(warnings, fmt.Sprintf("%s ×%d", label, n))
		}
	}
	slices.Sort(warnings)
	var habitTimes []string
	for rule, secs := range m.HabitSeconds {
		label, ok := labels[rule]
		if !ok || secs == 0 {
			continue
		}
		line := fmt.Sprintf("%s for %s of the match", label, dota.Clock(secs))
		if took, ok := m.HabitResponse[rule]; ok {
			line += fmt.Sprintf(", fixed %ds after the warning", took)
		}
		habitTimes = append(habitTimes, line)
	}
	slices.Sort(habitTimes)
	metrics := s.goalMetrics()
	reviewCtx := s.aiContext(set)
	reviewCtx.Hero = s.heroFacts(m.HeroID, reviewRole(m, set), nil)
	prompt := prompts.ReviewPrompt(prompts.ReviewInput{
		Context:   reviewCtx,
		Match:     m,
		Targets:   s.targets.TargetsFor(m.HeroID, m.Role).LastHitMap(),
		Timeline:  s.matchTimeline(m.MatchID),
		Warnings:  warnings,
		Habits:    habitTimes,
		Detail:    detail,
		Metrics:   metrics,
		WeekGoals: s.weekProgress(time.Now()),
		LastFocus: s.lastFocusFor(reviewRole(m, set), m.HeroID),
	})
	s.ai.usage.reviews.Add(1)
	s.hub.publish("review_status", reviewStatus{Text: provider.Info().Name + " is writing your match review…", MatchID: m.MatchID})
	s.bg.Go(func(ctx context.Context) {
		if done != nil {
			defer done()
		}
		ctx, cancel := context.WithTimeout(ctx, reviewTimeout)
		defer cancel()
		r, err := prompts.RequestReview(ctx, provider, choice, set.AI, set.Language, prompt, slices.Sorted(maps.Keys(metrics)))
		if err != nil {
			s.log.Warn("match review failed", "provider", provider.Info().ID, "err", err)
			if k := ai.KindOf(err); k == ai.ErrAuth || k == ai.ErrLimit {
				s.providers.Failed(provider, err)
			} else {
				s.hub.publish("ai_error", "Match review failed: "+err.Error())
			}
			s.reviewFailed(m.MatchID)
			return
		}
		review := model.Review{Date: time.Now(), MatchID: m.MatchID, Hero: m.Hero, HeroID: m.HeroID,
			Role: reviewRole(m, set), Result: m.Result, Summary: r.Summary, FollowedFocus: r.FollowedFocus,
			Strengths: r.Strengths, Improve: r.Improve, NextGameFocus: r.NextGameFocus}
		if err := s.stats.AppendReview(review); err != nil {
			s.log.Error("save review", "err", err)
		}
		s.engine.SetFocus(review.NextGameFocus)
		s.saveGoals(r, m.MatchID, review.Date)
		s.hub.publish("review", review)
		if cur := s.cfg.Settings(); cur.Voice == config.VoiceSystem && s.speaker != nil {
			s.speaker.Say("Match review ready. Next game focus: "+r.NextGameFocus, false)
		}
		s.log.Info("match review saved", "match", m.MatchID, "focus", r.NextGameFocus)
	})
	return true
}

// askedByHand is the question behind the advice key. Pressed again and again, it moves on.
const askedByHand = "Look at my situation right now. What is the one most useful thing for me to do in the next minute, and why? " +
	"If you told me that already in the last few minutes and nothing changed, give me the next most useful thing instead."

// adviceSpeaking reports whether the coach's last answer is still being read aloud.
func (s *Server) adviceSpeaking() bool {
	s.ai.mu.Lock()
	said := s.ai.said
	s.ai.mu.Unlock()
	return s.speaker != nil && slices.ContainsFunc(said, s.speaker.Saying)
}

func (s *Server) handleAIAsk(w http.ResponseWriter, r *http.Request) {
	set := s.cfg.Settings()
	snap := s.engine.Snapshot(set)
	switch _, _, ok := s.providers.Pick(set.AI.Live, set.AI); {
	case !ok:
		http.Error(w, cmp.Or(s.providers.Banner().Message, "the AI coach isn't connected; set it up on the AI coach page"), http.StatusConflict)
		return
	case snap.Hero == nil:
		http.Error(w, "no hero yet: start a match first", http.StatusConflict)
		return
	}
	if s.adviceSpeaking() {
		http.Error(w, "the coach is still talking; ask again when it has finished", http.StatusConflict)
		return
	}
	// During a match it goes as a question, which always gets an answer, a short one with its
	// reason: someone who pressed a key should never be left wondering whether it worked.
	reason, question := "the player pressed the key for advice", askedByHand
	if !snap.InMatch {
		question = ""
		reason = "the player asked for advice after the match; focus on what to do differently next game"
	}
	if !s.askAI(reason, question, snap.MatchID, set, false, coach.Tip{Rule: "ai", Quiet: true, Ask: question,
		Severity: coach.Info, Text: "The coach couldn't answer", Speech: "The coach couldn't answer. Try again."}) {
		http.Error(w, "the coach is still answering the previous question", http.StatusConflict)
		return
	}
	writeJSON(w, map[string]string{"status": "asking"})
}

func (s *Server) handleReviewMatch(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	m, err := s.stats.Match(id)
	if err != nil {
		s.matchProblem(w, "couldn't read that match", err)
		return
	}
	set := s.cfg.Settings()
	if _, _, ok := s.providers.Pick(set.AI.Reviews, set.AI); !ok {
		http.Error(w, cmp.Or(s.providers.Banner().Message, "the AI coach isn't connected; set it up on the AI coach page"), http.StatusConflict)
		return
	}
	s.hub.publish("review_status", reviewStatus{Text: "Preparing the match review…", MatchID: id})
	s.bg.Go(func(ctx context.Context) {
		var detail *ingest.Detail
		if isOpenDotaMatch(m) {
			ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
			detail, _ = s.matches.Enrich(ctx, m, s.cfg.Settings().AccountID, nil)
			cancel()
		}
		if !s.reviewMatch(m, s.cfg.Settings(), true, detail, nil) {
			s.reviewFailed(id)
		}
	})
	writeJSON(w, map[string]string{"status": "writing"})
}

func (s *Server) handleReviews(w http.ResponseWriter, r *http.Request) {
	reviews, err := s.stats.Reviews()
	if err != nil {
		s.failed(w, http.StatusInternalServerError, "couldn't read your match reviews", err)
		return
	}
	slices.Reverse(reviews)
	writeJSON(w, reviews[:min(len(reviews), 20)])
}

// askDraft asks the coach which hero to take. forced is the player pressing the button on the
// dashboard, which ignores the setting but still needs a provider and a board to talk about.
func (s *Server) askDraft(set config.Settings, forced bool) bool {
	if !forced && (!set.AI.Enabled || !set.AI.Draft) {
		return false
	}
	provider, choice, ok := s.providers.Pick(set.AI.Live, set.AI)
	if !ok {
		return false
	}
	snap := s.snapshot(set)
	if snap.Picks == nil || !s.ai.busy.CompareAndSwap(false, true) {
		return false
	}
	prompt := prompts.DraftPrompt(prompts.DraftInput{Context: s.aiContext(set), Role: set.Role, Board: snap.Picks})
	s.ai.usage.drafts.Add(1)
	s.hub.publish("ai_status", "thinking")
	s.bg.Go(func(ctx context.Context) {
		// Deferred first to run after busy clears: the new position's question was refused.
		moved := false
		defer func() {
			if moved {
				s.askDraft(s.cfg.Settings(), forced)
			}
		}()
		defer s.ai.busy.Store(false)
		defer s.hub.publish("ai_status", "idle")
		ctx, cancel := context.WithTimeout(ctx, aiTimeout)
		defer cancel()
		advice, err := prompts.AskDraft(ctx, provider, choice, set.AI, set.Language, prompt, len(snap.Picks.Enemies) > 0)
		if err != nil {
			s.log.Warn("AI coach failed on the draft", "provider", provider.Info().ID, "err", err)
			s.providers.Failed(provider, err)
			return
		}
		now := s.cfg.Settings()
		if !pickMatters(s.snapshot(now)) {
			s.log.Info("AI coach answered the draft too late", "provider", provider.Info().ID)
			return
		}
		if now.Role != set.Role {
			s.log.Info("AI coach answered for a position the player left", "asked", set.Role, "now", now.Role)
			moved = true
			return
		}
		s.emitTips(snap.MatchID, []coach.Tip{{Rule: "ai", Category: "ai", Severity: coach.Info,
			Text: advice, Speech: advice, Clock: snap.Clock, At: time.Now()}}, s.cfg.Settings())
		s.log.Info("AI coach answered the draft", "provider", provider.Info().ID)
	})
	return true
}
