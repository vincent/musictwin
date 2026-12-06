package pkg

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// Server wires HTTP routes to store + matcher + fetchers.
type Server struct {
	store   *Store
	matcher *Matcher
	fed     *Federation
	gossip  *GossipWorker
	mux     *http.ServeMux
	http    *http.Server
}

// NewServer registers all routes and returns a ready Server.
func NewServer(store *Store, homeHTML []byte) (*Server, error) {
	matcher := NewMatcher(store)
	fed, err := NewFederation(store)
	if err != nil {
		return nil, fmt.Errorf("federation init: %w", err)
	}
	gossip := NewGossipWorker(fed, store)
	mux := http.NewServeMux()
	s := &Server{
		store:   store,
		matcher: matcher,
		fed:     fed,
		gossip:  gossip,
		mux:     mux,
		http:    &http.Server{Handler: mux},
	}
	s.routes(homeHTML)
	return s, nil
}

func (s *Server) routes(homeHTML []byte) {
	// SPA shell — served for every non-API path so the JS router can take over.
	mux := s.mux
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/") {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Write(homeHTML) //nolint:errcheck
	})

	// Health
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		fmt.Fprintln(w, "ok")
	})

	// --- Profiles ---
	// /api/profiles          → list / create
	// /api/profiles/:id      → get / update / delete
	// /api/profiles/:id/*    → taste, sync, fetchlogs, config
	mux.HandleFunc("/api/profiles", s.handleProfiles)
	mux.HandleFunc("/api/profiles/", s.handleProfileAndSub)

	// --- Matches ---
	mux.HandleFunc("/api/matches/run", s.handleRunMatcher)
	mux.HandleFunc("/api/matches", s.handleAllMatches)

	// --- Federation settings ---
	mux.HandleFunc("/api/federation", s.handleFedSettings)

	// --- Federation public endpoints ---
	mux.HandleFunc("/.well-known/musictwin", s.fed.HandleWellKnown)
	mux.HandleFunc("/fed/peers", s.fed.HandleFedPeers)
	mux.HandleFunc("/fed/announce", s.fed.HandleFedAnnounce)
	mux.HandleFunc("/fed/profiles", s.fed.HandleFedProfiles)
	mux.HandleFunc("/fed/tombstone", s.fed.HandleFedTombstone)
}

// Listen starts the HTTP server and the gossip worker.
func (s *Server) Listen(addr string) error {
	s.http.Addr = addr
	fmt.Printf("musictwin listening on http://0.0.0.0%s\n", addr)

	ctx, cancel := context.WithCancel(context.Background())
	go s.gossip.Start(ctx)

	quit := make(chan os.Signal, 1)
	signal.Notify(quit, syscall.SIGTERM, syscall.SIGINT)

	errCh := make(chan error, 1)
	go func() {
		if err := s.http.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			errCh <- err
		}
	}()

	select {
	case err := <-errCh:
		cancel()
		return err
	case sig := <-quit:
		log.Printf("received %v, shutting down...", sig)
		cancel()
		shutCtx, shutCancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer shutCancel()
		return s.http.Shutdown(shutCtx)
	}
}

// ── Auth helpers ──────────────────────────────────────────────────────────────

// claimToken extracts the token from Authorization: Bearer <token>
// or the X-Claim-Token header.
func claimToken(r *http.Request) string {
	if t := r.Header.Get("X-Claim-Token"); t != "" {
		return t
	}
	auth := r.Header.Get("Authorization")
	if strings.HasPrefix(auth, "Bearer ") {
		return strings.TrimPrefix(auth, "Bearer ")
	}
	return ""
}

// requireToken verifies the claim token for a profile. Returns false and writes
// 401 if the token is missing or wrong. The caller must return immediately on false.
func (s *Server) requireToken(w http.ResponseWriter, r *http.Request, profileID int64) bool {
	tok := claimToken(r)
	if tok == "" {
		jsonErr(w, "claim token required (X-Claim-Token or Authorization: Bearer)", 401)
		return false
	}
	ok, err := s.store.VerifyToken(profileID, tok)
	if err != nil {
		jsonErr(w, "internal error", 500)
		return false
	}
	if !ok {
		jsonErr(w, "invalid claim token", 401)
		return false
	}
	return true
}

// ── helpers ───────────────────────────────────────────────────────────────────

func jsonOK(w http.ResponseWriter, v interface{}) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(v) //nolint:errcheck
}

func jsonErr(w http.ResponseWriter, msg string, code int) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(map[string]string{"error": msg}) //nolint:errcheck
}

func pathID(path, prefix string) (int64, bool) {
	s := strings.TrimPrefix(path, prefix)
	s = strings.TrimPrefix(s, "/")
	parts := strings.SplitN(s, "/", 2)
	if parts[0] == "" {
		return 0, false
	}
	id, err := strconv.ParseInt(parts[0], 10, 64)
	return id, err == nil
}

func pathSuffix(path, prefix string) string {
	s := strings.TrimPrefix(path, prefix)
	parts := strings.SplitN(strings.TrimPrefix(s, "/"), "/", 2)
	if len(parts) < 2 {
		return ""
	}
	return parts[1]
}

// ── Profiles ──────────────────────────────────────────────────────────────────

func (s *Server) handleProfiles(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		profiles, err := s.store.ListProfiles()
		if err != nil {
			jsonErr(w, err.Error(), 500)
			return
		}
		jsonOK(w, profiles)

	case http.MethodPost:
		var req struct {
			Handle string `json:"handle"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Handle == "" {
			jsonErr(w, "handle required", 400)
			return
		}
		plaintext, tokenHash, err := generateToken()
		if err != nil {
			jsonErr(w, "could not generate token", 500)
			return
		}
		p, err := s.store.CreateProfile(req.Handle, tokenHash)
		if err != nil {
			jsonErr(w, err.Error(), 500)
			return
		}
		w.WriteHeader(http.StatusCreated)
		// Return the plaintext token exactly once — it is never retrievable again.
		jsonOK(w, map[string]interface{}{
			"profile": p,
			"token":   plaintext,
			"notice":  "Save this token — it will not be shown again. Use it as X-Claim-Token or Authorization: Bearer to edit or delete this profile.",
		})

	default:
		http.Error(w, "method not allowed", 405)
	}
}

// handleProfileAndSub handles /api/profiles/:id and /api/profiles/:id/*.
func (s *Server) handleProfileAndSub(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r.URL.Path, "/api/profiles")
	if !ok {
		http.NotFound(w, r)
		return
	}
	switch pathSuffix(r.URL.Path, "/api/profiles") {
	case "taste":
		s.handleTaste(w, r, id)
		return
	case "sync":
		s.handleSync(w, r, id)
		return
	case "fetchlogs":
		s.handleFetchLogs(w, r, id)
		return
	case "config":
		s.handleServerConfig(w, r, id)
		return
	case "":
		// fall through to CRUD
	default:
		http.NotFound(w, r)
		return
	}

	switch r.Method {
	case http.MethodGet:
		p, err := s.store.GetProfile(id)
		if err != nil {
			jsonErr(w, "not found", 404)
			return
		}
		jsonOK(w, p)

	case http.MethodPut:
		if !s.requireToken(w, r, id) {
			return
		}
		p, err := s.store.GetProfile(id)
		if err != nil {
			jsonErr(w, "not found", 404)
			return
		}
		var req struct {
			Handle      string         `json:"handle"`
			DisplayName string         `json:"display_name"`
			Bio         string         `json:"bio"`
			Location    string         `json:"location"`
			AvatarColor string         `json:"avatar_color"`
			LastFMUser  string         `json:"lastfm_user"`
			LBUser      string         `json:"lb_user"`
			JFUser      string         `json:"jf_user"`
			JFUserID    string         `json:"jf_user_id"`
			NDUser      string         `json:"nd_user"`
			Privacy     PrivacySettings `json:"privacy"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			jsonErr(w, "bad request", 400)
			return
		}
		if req.Handle != "" {
			p.Handle = req.Handle
		}
		p.DisplayName = req.DisplayName
		p.Bio = req.Bio
		p.Location = req.Location
		if req.AvatarColor != "" {
			p.AvatarColor = req.AvatarColor
		}
		p.LastFMUser = req.LastFMUser
		p.LBUser = req.LBUser
		p.JFUser = req.JFUser
		p.JFUserID = req.JFUserID
		p.NDUser = req.NDUser
		p.Privacy = req.Privacy
		if err := s.store.UpdateProfile(p); err != nil {
			jsonErr(w, err.Error(), 500)
			return
		}
		updated, _ := s.store.GetProfile(id)
		jsonOK(w, updated)

	case http.MethodDelete:
		if !s.requireToken(w, r, id) {
			return
		}
		if err := s.store.DeleteProfile(id); err != nil {
			jsonErr(w, err.Error(), 500)
			return
		}
		w.WriteHeader(http.StatusNoContent)

	default:
		http.Error(w, "method not allowed", 405)
	}
}

// ── Taste ─────────────────────────────────────────────────────────────────────

func (s *Server) handleTaste(w http.ResponseWriter, r *http.Request, profileID int64) {
	switch r.Method {
	case http.MethodGet:
		entries, err := s.store.GetTaste(profileID)
		if err != nil {
			jsonErr(w, err.Error(), 500)
			return
		}
		jsonOK(w, entries)

	default:
		http.Error(w, "method not allowed", 405)
	}
}

// ── Sync ──────────────────────────────────────────────────────────────────────

func (s *Server) handleSync(w http.ResponseWriter, r *http.Request, profileID int64) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", 405)
		return
	}
	if !s.requireToken(w, r, profileID) {
		return
	}

	p, err := s.store.GetProfile(profileID)
	if err != nil {
		jsonErr(w, "profile not found", 404)
		return
	}
	cfg, err := s.store.GetServerConfig(profileID)
	if err != nil {
		cfg = &ServerConfig{}
	}

	type syncResult struct {
		Source  string `json:"source"`
		Count   int    `json:"count"`
		New     int    `json:"new,omitempty"` // newly inserted listen events
		Keys    int    `json:"keys,omitempty"` // derived listen keys
		Error   string `json:"error,omitempty"`
	}
	var results []syncResult

	// ── Last.fm ──────────────────────────────────────────────────────────────
	if p.LastFMUser != "" {
		r := syncResult{Source: string(SourceLastFM)}
		// Always refresh top-artists (fast, used as Jaccard fallback).
		if entries, err := FetchLastFM(s.store, profileID, p.LastFMUser); err != nil {
			r.Error = err.Error()
		} else {
			_ = s.store.ReplaceTaste(profileID, SourceLastFM, entries)
			r.Count = len(entries)
		}
		// Incremental listen history import.
		since, _ := s.store.LatestListenAt(profileID, SourceLastFM)
		if listens, err := FetchLastFMListens(s.store, profileID, p.LastFMUser, since, 10); err == nil {
			inserted, _ := s.store.BulkInsertListens(listens)
			r.New = inserted
		}
		results = append(results, r)
	}

	// ── ListenBrainz ─────────────────────────────────────────────────────────
	if p.LBUser != "" {
		r := syncResult{Source: string(SourceListenBrainz)}
		if entries, err := FetchListenBrainz(s.store, profileID, p.LBUser); err != nil {
			r.Error = err.Error()
		} else {
			_ = s.store.ReplaceTaste(profileID, SourceListenBrainz, entries)
			r.Count = len(entries)
		}
		since, _ := s.store.LatestListenAt(profileID, SourceListenBrainz)
		if listens, err := FetchListenBrainzListens(s.store, profileID, p.LBUser, since, 10); err == nil {
			inserted, _ := s.store.BulkInsertListens(listens)
			r.New = inserted
		}
		results = append(results, r)
	}

	// ── Jellyfin ──────────────────────────────────────────────────────────────
	// Jellyfin top-artists only (no individual event API without plugin).
	if p.JFUserID != "" && cfg.JFBaseURL != "" {
		r := syncResult{Source: string(SourceJellyfin)}
		if entries, err := FetchJellyfin(s.store, profileID, cfg, p.JFUserID); err != nil {
			r.Error = err.Error()
		} else {
			_ = s.store.ReplaceTaste(profileID, SourceJellyfin, entries)
			r.Count = len(entries)
		}
		results = append(results, r)
	}

	// ── Navidrome ─────────────────────────────────────────────────────────────
	if p.NDUser != "" && cfg.NDBaseURL != "" {
		r := syncResult{Source: string(SourceNavidrome)}
		if entries, err := FetchNavidrome(s.store, profileID, cfg); err != nil {
			r.Error = err.Error()
		} else {
			_ = s.store.ReplaceTaste(profileID, SourceNavidrome, entries)
			r.Count = len(entries)
		}
		// Also import listen events (approximate timestamps from Navidrome played field).
		if listens, err := FetchNavidromeListens(s.store, profileID, cfg); err == nil {
			inserted, _ := s.store.BulkInsertListens(listens)
			r.New = inserted
		}
		results = append(results, r)
	}

	// ── Rebuild listen key index ──────────────────────────────────────────────
	granularity := p.Privacy.SyncGranularity
	if granularity == "" {
		granularity = BucketDay
	}
	if keys, err := s.store.RebuildListenKeys(profileID, granularity); err != nil {
		log.Printf("rebuild listen keys for profile %d: %v", profileID, err)
	} else {
		// Attach key count to results summary (not per-source).
		for i := range results {
			if results[i].New > 0 {
				results[i].Keys = keys
				break
			}
		}
	}

	// Re-run matching after sync.
	go func() {
		if err := s.matcher.RunAll(); err != nil {
			log.Printf("matcher after sync: %v", err)
		}
	}()

	jsonOK(w, map[string]interface{}{"results": results})
}

// ── Fetch logs ────────────────────────────────────────────────────────────────

func (s *Server) handleFetchLogs(w http.ResponseWriter, r *http.Request, profileID int64) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", 405)
		return
	}
	limit := 50
	if lq := r.URL.Query().Get("limit"); lq != "" {
		if n, err := strconv.Atoi(lq); err == nil && n > 0 {
			limit = n
		}
	}
	logs, err := s.store.FetchLogsFor(profileID, limit)
	if err != nil {
		jsonErr(w, err.Error(), 500)
		return
	}
	jsonOK(w, logs)
}

// ── Server config ─────────────────────────────────────────────────────────────

func (s *Server) handleServerConfig(w http.ResponseWriter, r *http.Request, profileID int64) {
	switch r.Method {
	case http.MethodGet:
		cfg, err := s.store.GetServerConfig(profileID)
		if err != nil {
			jsonErr(w, err.Error(), 500)
			return
		}
		// Redact secrets from API response — never expose keys/passwords to the browser.
		safe := map[string]string{
			"jf_base_url":  cfg.JFBaseURL,
			"jf_api_key":   maskSecret(cfg.JFAPIKey),
			"nd_base_url":  cfg.NDBaseURL,
			"nd_username":  cfg.NDUsername,
			"nd_password":  maskSecret(cfg.NDPassword),
		}
		jsonOK(w, safe)

	case http.MethodPut:
		if !s.requireToken(w, r, profileID) {
			return
		}
		var req ServerConfig
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			jsonErr(w, "bad request", 400)
			return
		}
		// If the client sends back a masked value, preserve the existing secret.
		existing, _ := s.store.GetServerConfig(profileID)
		if existing != nil {
			if req.JFAPIKey == maskSecret(existing.JFAPIKey) {
				req.JFAPIKey = existing.JFAPIKey
			}
			if req.NDPassword == maskSecret(existing.NDPassword) {
				req.NDPassword = existing.NDPassword
			}
		}
		if err := s.store.UpsertServerConfig(profileID, &req); err != nil {
			jsonErr(w, err.Error(), 500)
			return
		}
		w.WriteHeader(http.StatusNoContent)

	default:
		http.Error(w, "method not allowed", 405)
	}
}

func maskSecret(s string) string {
	if s == "" {
		return ""
	}
	return "••••••••"
}

// ── Matches ───────────────────────────────────────────────────────────────────

func (s *Server) handleAllMatches(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", 405)
		return
	}
	matches, err := s.store.AllMatches()
	if err != nil {
		jsonErr(w, err.Error(), 500)
		return
	}
	jsonOK(w, matches)
}

func (s *Server) handleRunMatcher(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", 405)
		return
	}
	if err := s.matcher.RunAll(); err != nil {
		jsonErr(w, err.Error(), 500)
		return
	}
	jsonOK(w, map[string]string{"status": "ok"})
}

// ── Federation settings ───────────────────────────────────────────────────────

func (s *Server) handleFedSettings(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		settings, err := s.store.GetFedSettings()
		if err != nil {
			jsonErr(w, err.Error(), 500)
			return
		}
		jsonOK(w, settings)

	case http.MethodPut:
		var req FedSettings
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			jsonErr(w, "bad request", 400)
			return
		}
		if err := s.store.SaveFedSettings(req); err != nil {
			jsonErr(w, err.Error(), 500)
			return
		}
		// Reload into the live federation object.
		s.fed.settings = req
		w.WriteHeader(http.StatusNoContent)

	default:
		http.Error(w, "method not allowed", 405)
	}
}
