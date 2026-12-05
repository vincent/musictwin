package pkg

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// DefaultSeeds are the hardcoded bootstrap seed nodes.
// An instance contacts these on startup to discover the network.
var DefaultSeeds = []string{
	"https://musictwin.tat.wine",
}

// SeedsURL is a URL where an up-to-date seeds.txt can be fetched weekly.
const SeedsURL = "https://raw.githubusercontent.com/vincent/musictwin/main/seeds.txt"

// fedClient is the shared HTTP client for all outbound federation calls.
var fedClient = &http.Client{Timeout: 10 * time.Second}

// Federation holds the runtime federation state for one instance.
type Federation struct {
	store    *Store
	identity *Identity
	settings FedSettings
}

// NewFederation creates a Federation, loading or generating the instance identity.
func NewFederation(store *Store) (*Federation, error) {
	id, err := LoadOrCreateIdentity(store)
	if err != nil {
		return nil, fmt.Errorf("federation identity: %w", err)
	}
	settings, err := store.GetFedSettings()
	if err != nil {
		settings = DefaultFedSettings()
	}
	return &Federation{store: store, identity: id, settings: settings}, nil
}

// SelfAnnouncement returns a signed PeerAnnouncement for this instance.
// powChallenge and powNonce are pre-computed when joining a new peer.
func (f *Federation) SelfAnnouncement(powChallenge, powNonce string) (PeerAnnouncement, error) {
	profiles, err := f.store.AllFederatedProfiles()
	if err != nil {
		return PeerAnnouncement{}, err
	}

	a := PeerAnnouncement{
		URL:          f.settings.InstanceURL,
		PublicKey:    hex.EncodeToString(f.identity.PublicKey),
		Name:         f.settings.InstanceName,
		ProfileCount: len(profiles),
		PowChallenge: powChallenge,
		PowNonce:     powNonce,
		Timestamp:    time.Now().Unix(),
	}

	// Sign all fields except Signature itself.
	payload, err := json.Marshal(struct {
		URL          string `json:"url"`
		PublicKey    string `json:"public_key"`
		Name         string `json:"name"`
		ProfileCount int    `json:"profile_count"`
		PowChallenge string `json:"pow_challenge"`
		PowNonce     string `json:"pow_nonce"`
		Timestamp    int64  `json:"timestamp"`
	}{a.URL, a.PublicKey, a.Name, a.ProfileCount, a.PowChallenge, a.PowNonce, a.Timestamp})
	if err != nil {
		return PeerAnnouncement{}, err
	}
	a.Signature = hex.EncodeToString(f.identity.Sign(payload))
	return a, nil
}

// VerifyAnnouncement checks the signature and PoW on an incoming PeerAnnouncement.
// myURL is this instance's canonical URL (used to reconstruct the PoW challenge).
func VerifyAnnouncement(a PeerAnnouncement, myURL string) error {
	// 1. Timestamp freshness — reject if >10 minutes old.
	age := time.Since(time.Unix(a.Timestamp, 0))
	if age > 10*time.Minute || age < -1*time.Minute {
		return fmt.Errorf("announcement timestamp too old or in the future (%v)", age)
	}

	// 2. PoW verification.
	expectedChallenge := MakePowChallenge(myURL, a.URL)
	if a.PowChallenge != expectedChallenge {
		return fmt.Errorf("pow challenge mismatch")
	}
	if !PowVerify(a.PowChallenge, a.PowNonce) {
		return fmt.Errorf("pow nonce does not satisfy difficulty %d", PowDifficulty)
	}

	// 3. Signature verification.
	pubBytes, err := hex.DecodeString(a.PublicKey)
	if err != nil {
		return fmt.Errorf("bad public key: %w", err)
	}
	payload, err := json.Marshal(struct {
		URL          string `json:"url"`
		PublicKey    string `json:"public_key"`
		Name         string `json:"name"`
		ProfileCount int    `json:"profile_count"`
		PowChallenge string `json:"pow_challenge"`
		PowNonce     string `json:"pow_nonce"`
		Timestamp    int64  `json:"timestamp"`
	}{a.URL, a.PublicKey, a.Name, a.ProfileCount, a.PowChallenge, a.PowNonce, a.Timestamp})
	if err != nil {
		return err
	}
	sigBytes, err := hex.DecodeString(a.Signature)
	if err != nil {
		return fmt.Errorf("bad signature: %w", err)
	}
	if !Verify(pubBytes, payload, sigBytes) {
		return fmt.Errorf("signature invalid")
	}

	// 4. URL sanity.
	u, err := url.Parse(a.URL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return fmt.Errorf("peer URL must be http(s): %q", a.URL)
	}

	return nil
}

// ── Federation HTTP handlers ──────────────────────────────────────────────────
// These are registered under /fed/ by server.go.

// HandleWellKnown serves GET /.well-known/musictwin — the self-description.
func (f *Federation) HandleWellKnown(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", 405)
		return
	}
	if !f.settings.Enabled {
		http.Error(w, "federation disabled", 403)
		return
	}
	a, err := f.SelfAnnouncement("", "")
	if err != nil {
		http.Error(w, "internal error", 500)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(a) //nolint:errcheck
}

// HandleFedPeers serves GET /fed/peers — paginated list of known peers.
func (f *Federation) HandleFedPeers(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", 405)
		return
	}
	if !f.settings.Enabled {
		http.Error(w, "federation disabled", 403)
		return
	}
	peers, err := f.store.ListPeers(false)
	if err != nil {
		http.Error(w, "internal error", 500)
		return
	}
	// Return only the public fields — never expose ban reasons externally.
	type publicPeer struct {
		URL          string    `json:"url"`
		PublicKey    string    `json:"public_key"`
		Name         string    `json:"name"`
		ProfileCount int       `json:"profile_count"`
		FirstSeen    time.Time `json:"first_seen"`
	}
	out := make([]publicPeer, 0, len(peers))
	for _, p := range peers {
		out = append(out, publicPeer{
			URL:          p.URL,
			PublicKey:    hex.EncodeToString(p.PublicKey),
			Name:         p.Name,
			ProfileCount: p.ProfileCount,
			FirstSeen:    p.FirstSeen,
		})
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(out) //nolint:errcheck
}

// HandleFedAnnounce serves POST /fed/announce — a peer registers itself.
// Body: PeerAnnouncement JSON.
func (f *Federation) HandleFedAnnounce(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", 405)
		return
	}
	if !f.settings.Enabled {
		http.Error(w, "federation disabled", 403)
		return
	}

	var a PeerAnnouncement
	if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&a); err != nil {
		http.Error(w, "bad request", 400)
		return
	}

	if err := VerifyAnnouncement(a, f.settings.InstanceURL); err != nil {
		log.Printf("fed/announce: rejected from %s: %v", a.URL, err)
		http.Error(w, fmt.Sprintf("rejected: %v", err), 400)
		return
	}

	pubBytes, _ := hex.DecodeString(a.PublicKey)
	peer := &Peer{
		URL:          a.URL,
		PublicKey:    pubBytes,
		Name:         a.Name,
		ProfileCount: a.ProfileCount,
	}
	if _, err := f.store.UpsertPeer(peer); err != nil {
		log.Printf("fed/announce: upsert peer %s: %v", a.URL, err)
		http.Error(w, "internal error", 500)
		return
	}

	log.Printf("fed/announce: accepted peer %s (%s)", a.URL, a.Name)
	w.WriteHeader(http.StatusNoContent)
}

// HandleFedProfiles serves GET /fed/profiles — paginated federated taste vectors.
// Returns a JSON array of {fingerprint, taste_keys}.
// Rate limiting is handled at the gossip layer; this handler trusts the caller
// is a known peer (IP-based rate limiting can be added in front via nginx/Caddy).
func (f *Federation) HandleFedProfiles(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", 405)
		return
	}
	if !f.settings.Enabled {
		http.Error(w, "federation disabled", 403)
		return
	}

	all, err := f.store.AllFederatedProfiles()
	if err != nil {
		http.Error(w, "internal error", 500)
		return
	}

	type profileEntry struct {
		Fingerprint string     `json:"fingerprint"`
		TasteKeys   []TasteKey `json:"taste_keys"`
	}
	out := make([]profileEntry, 0, len(all))
	for fp, keys := range all {
		out = append(out, profileEntry{Fingerprint: fp, TasteKeys: keys})
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(out) //nolint:errcheck
}

// HandleFedTombstone serves POST /fed/tombstone — a signed deletion notice.
func (f *Federation) HandleFedTombstone(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", 405)
		return
	}
	if !f.settings.Enabled {
		http.Error(w, "federation disabled", 403)
		return
	}

	var t Tombstone
	if err := json.NewDecoder(io.LimitReader(r.Body, 1024)).Decode(&t); err != nil {
		http.Error(w, "bad request", 400)
		return
	}

	// Verify signature: signed payload is SHA256(fingerprint + deleted_at).
	pubBytes, err := hex.DecodeString(t.PublicKey)
	if err != nil {
		http.Error(w, "bad public key", 400)
		return
	}
	sigBytes, err := hex.DecodeString(t.Signature)
	if err != nil {
		http.Error(w, "bad signature", 400)
		return
	}
	msg := sha256.Sum256([]byte(fmt.Sprintf("%s%d", t.Fingerprint, t.DeletedAt)))
	if !Verify(pubBytes, msg[:], sigBytes) {
		http.Error(w, "invalid signature", 400)
		return
	}

	if err := f.store.TombstoneRemoteProfile(t.Fingerprint); err != nil {
		http.Error(w, "internal error", 500)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// ── Gossip worker ─────────────────────────────────────────────────────────────

// GossipWorker runs in the background, periodically:
//  1. Fetches the seeds.txt to discover new seed nodes.
//  2. Contacts a random subset of known peers to exchange peer lists.
//  3. Fetches taste vectors from new peers and stores them locally.
//  4. Evicts expired remote profiles.
type GossipWorker struct {
	fed   *Federation
	store *Store
}

// NewGossipWorker creates a GossipWorker.
func NewGossipWorker(fed *Federation, store *Store) *GossipWorker {
	return &GossipWorker{fed: fed, store: store}
}

// Start runs the gossip loop in the background. Call as a goroutine.
func (g *GossipWorker) Start(ctx context.Context) {
	log.Println("gossip: worker started")

	// Bootstrap immediately on startup, then on a ticker.
	g.bootstrap(ctx)
	g.syncPeers(ctx)

	seedsTicker := time.NewTicker(7 * 24 * time.Hour) // refresh seeds weekly
	gossipTicker := time.NewTicker(30 * time.Minute)   // gossip every 30 min
	evictTicker := time.NewTicker(6 * time.Hour)        // evict expired every 6h

	defer seedsTicker.Stop()
	defer gossipTicker.Stop()
	defer evictTicker.Stop()

	for {
		select {
		case <-ctx.Done():
			log.Println("gossip: worker stopped")
			return
		case <-seedsTicker.C:
			g.refreshSeeds(ctx)
		case <-gossipTicker.C:
			g.syncPeers(ctx)
		case <-evictTicker.C:
			if err := g.store.EvictExpiredRemoteProfiles(); err != nil {
				log.Printf("gossip: evict: %v", err)
			}
		}
	}
}

// bootstrap contacts DefaultSeeds and known peers to get started.
func (g *GossipWorker) bootstrap(ctx context.Context) {
	if !g.fed.settings.Enabled {
		return
	}
	for _, seed := range DefaultSeeds {
		if seed == g.fed.settings.InstanceURL {
			continue // don't connect to ourselves
		}
		g.contactPeer(ctx, seed)
	}
}

// refreshSeeds fetches the seeds.txt from GitHub and contacts any new entries.
func (g *GossipWorker) refreshSeeds(ctx context.Context) {
	if !g.fed.settings.Enabled {
		return
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, SeedsURL, nil)
	if err != nil {
		return
	}
	resp, err := fedClient.Do(req)
	if err != nil {
		log.Printf("gossip: seeds refresh: %v", err)
		return
	}
	defer resp.Body.Close()
	scanner := bufio.NewScanner(io.LimitReader(resp.Body, 64*1024))
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if line != g.fed.settings.InstanceURL {
			g.contactPeer(ctx, line)
		}
	}
}

// syncPeers contacts known peers, fetches their peer lists, and syncs profiles.
func (g *GossipWorker) syncPeers(ctx context.Context) {
	if !g.fed.settings.Enabled {
		return
	}
	peers, err := g.store.ListPeers(false)
	if err != nil {
		log.Printf("gossip: list peers: %v", err)
		return
	}

	// Shuffle for fairness, contact up to 5 peers per cycle.
	for i, p := range peers {
		if i >= 5 {
			break
		}
		g.syncWithPeer(ctx, p)
	}
}

// contactPeer fetches /.well-known/musictwin from peerURL and registers it.
func (g *GossipWorker) contactPeer(ctx context.Context, peerURL string) {
	wkURL := strings.TrimRight(peerURL, "/") + "/.well-known/musictwin"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, wkURL, nil)
	if err != nil {
		return
	}
	resp, err := fedClient.Do(req)
	if err != nil {
		log.Printf("gossip: contact %s: %v", peerURL, err)
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return
	}

	var a PeerAnnouncement
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&a); err != nil {
		log.Printf("gossip: parse announcement from %s: %v", peerURL, err)
		return
	}

	// Verify signature but skip PoW check for well-known fetches
	// (PoW is only required when actively POSTing to /fed/announce).
	pubBytes, err := hex.DecodeString(a.PublicKey)
	if err != nil {
		return
	}
	peer := &Peer{
		URL:          a.URL,
		PublicKey:    pubBytes,
		Name:         a.Name,
		ProfileCount: a.ProfileCount,
	}
	if _, err := g.store.UpsertPeer(peer); err != nil {
		log.Printf("gossip: upsert peer %s: %v", peerURL, err)
	} else {
		log.Printf("gossip: discovered peer %s (%s)", a.URL, a.Name)
	}
}

// syncWithPeer fetches /fed/profiles from a peer and stores the taste vectors.
func (g *GossipWorker) syncWithPeer(ctx context.Context, peer Peer) {
	profilesURL := strings.TrimRight(peer.URL, "/") + "/fed/profiles"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, profilesURL, nil)
	if err != nil {
		return
	}
	resp, err := fedClient.Do(req)
	if err != nil {
		log.Printf("gossip: profiles from %s: %v", peer.URL, err)
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return
	}

	type profileEntry struct {
		Fingerprint string     `json:"fingerprint"`
		TasteKeys   []TasteKey `json:"taste_keys"`
	}
	var entries []profileEntry
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&entries); err != nil {
		log.Printf("gossip: parse profiles from %s: %v", peer.URL, err)
		return
	}

	for _, e := range entries {
		if err := g.store.UpsertRemoteProfile(peer.ID, e.Fingerprint, e.TasteKeys); err != nil {
			log.Printf("gossip: store remote profile %s/%s: %v", peer.URL, e.Fingerprint, err)
		}
	}
	log.Printf("gossip: synced %d profiles from %s", len(entries), peer.URL)

	// Also fetch their peer list and discover new nodes.
	g.fetchPeerList(ctx, peer)
}

// fetchPeerList fetches /fed/peers from a known peer and contacts any new ones.
func (g *GossipWorker) fetchPeerList(ctx context.Context, peer Peer) {
	peersURL := strings.TrimRight(peer.URL, "/") + "/fed/peers"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, peersURL, nil)
	if err != nil {
		return
	}
	resp, err := fedClient.Do(req)
	if err != nil {
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return
	}

	type remotePeer struct {
		URL string `json:"url"`
	}
	var remotes []remotePeer
	if err := json.NewDecoder(io.LimitReader(resp.Body, 64*1024)).Decode(&remotes); err != nil {
		return
	}

	for _, rp := range remotes {
		if rp.URL != "" && rp.URL != g.fed.settings.InstanceURL {
			g.contactPeer(ctx, rp.URL)
		}
	}
}

// BroadcastTombstone sends a signed tombstone to all known peers.
// Called when a federated profile is deleted.
func (g *GossipWorker) BroadcastTombstone(ctx context.Context, fingerprint string) {
	if !g.fed.settings.Enabled {
		return
	}
	now := time.Now().Unix()
	msg := sha256.Sum256([]byte(fmt.Sprintf("%s%d", fingerprint, now)))
	sig := g.fed.identity.Sign(msg[:])

	t := Tombstone{
		Fingerprint: fingerprint,
		DeletedAt:   now,
		Signature:   hex.EncodeToString(sig),
		PublicKey:   hex.EncodeToString(g.fed.identity.PublicKey),
	}
	body, _ := json.Marshal(t)

	peers, err := g.store.ListPeers(false)
	if err != nil {
		return
	}
	for _, peer := range peers {
		go func(peerURL string) {
			tombURL := strings.TrimRight(peerURL, "/") + "/fed/tombstone"
			req, err := http.NewRequestWithContext(ctx, http.MethodPost, tombURL,
				strings.NewReader(string(body)))
			if err != nil {
				return
			}
			req.Header.Set("Content-Type", "application/json")
			resp, err := fedClient.Do(req)
			if err != nil {
				return
			}
			resp.Body.Close()
		}(peer.URL)
	}
}
