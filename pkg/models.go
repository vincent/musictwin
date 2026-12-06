package pkg

import (
	"crypto/ed25519"
	"time"
)

// Artist is a normalised artist record keyed by MusicBrainz ID.
// When MBID is empty the name alone is used as a fallback key.
type Artist struct {
	MBID string `json:"mbid"`
	Name string `json:"name"`
}

// Source identifies where a taste vector was obtained.
type Source string

const (
	SourceLastFM       Source = "lastfm"
	SourceListenBrainz Source = "listenbrainz"
	SourceJellyfin     Source = "jellyfin"
	SourceNavidrome    Source = "navidrome"
	SourceManual       Source = "manual"
)

// Visibility controls what other users can see about a profile or source.
//
//	public       — anyone on this instance can see it
//	matches-only — only confirmed matches see it
//	private      — never shown to others (still used for matching)
type Visibility string

const (
	VisPublic      Visibility = "public"
	VisMatchesOnly Visibility = "matches-only"
	VisPrivate     Visibility = "private"
)

// Profile is a registered user on this instance.
type Profile struct {
	ID     int64  `json:"id"`
	Handle string `json:"handle"` // unique display name, chosen by user

	// Personal info — all optional, all controlled by privacy settings.
	DisplayName string `json:"display_name,omitempty"` // "friendly" name, can differ from handle
	Bio         string `json:"bio,omitempty"`          // short free text
	Location    string `json:"location,omitempty"`     // city / region, free text — never geolocated
	AvatarColor string `json:"avatar_color,omitempty"` // CSS color for the generated initials avatar

	// Source usernames — stored here so the UI can show "connected" state.
	LastFMUser string `json:"lastfm_user,omitempty"`
	LBUser     string `json:"lb_user,omitempty"`    // ListenBrainz
	JFUser     string `json:"jf_user,omitempty"`    // Jellyfin display username
	JFUserID   string `json:"jf_user_id,omitempty"` // Jellyfin internal UUID
	NDUser     string `json:"nd_user,omitempty"`    // Navidrome username

	Privacy   PrivacySettings `json:"privacy"`
	CreatedAt time.Time       `json:"created_at"`
	UpdatedAt time.Time       `json:"updated_at"`
}

// PrivacySettings lets each user control what leaks out and when.
type PrivacySettings struct {
	// Profile-level visibility
	ProfileVisible Visibility `json:"profile_visible"` // whether the profile appears in discovery at all

	// Personal info visibility (independent of matching)
	ShowDisplayName Visibility `json:"show_display_name"`
	ShowBio         Visibility `json:"show_bio"`
	ShowLocation    Visibility `json:"show_location"`

	// Per-source taste visibility — controls whether others can see
	// *which* source contributed shared artists.
	// The source is still used for matching regardless of this setting.
	ShowLastFMTaste   Visibility `json:"show_lastfm_taste"`
	ShowLBTaste       Visibility `json:"show_lb_taste"`
	ShowJFTaste       Visibility `json:"show_jf_taste"`
	ShowNDTaste       Visibility `json:"show_nd_taste"`
	ShowManualTaste   Visibility `json:"show_manual_taste"`

	// Whether to show play counts alongside shared artists (can feel invasive)
	ShowPlayCounts Visibility `json:"show_play_counts"`

	// Whether this profile appears in the global "top matches" leaderboard
	AllowLeaderboard bool `json:"allow_leaderboard"`

	// Federation opt-in — independent of local visibility settings.
	// FedPublic: taste vector is shared with the federated network.
	// FedPrivate: profile is local only, never sent to peers.
	FedVisibility FedVisibility `json:"fed_visibility"`

	// SyncGranularity controls the time bucket for synchrony matching.
	// Day buckets are safe to federate; hour buckets are local-only.
	SyncGranularity BucketGranularity `json:"sync_granularity"`
}

// DefaultPrivacy returns a sensible out-of-the-box privacy configuration:
// profile is visible to matches only, play counts are hidden from public.
func DefaultPrivacy() PrivacySettings {
	return PrivacySettings{
		ProfileVisible:    VisPublic,
		ShowDisplayName:   VisPublic,
		ShowBio:           VisPublic,
		ShowLocation:      VisMatchesOnly,
		ShowLastFMTaste:   VisMatchesOnly,
		ShowLBTaste:       VisMatchesOnly,
		ShowJFTaste:       VisMatchesOnly,
		ShowNDTaste:       VisMatchesOnly,
		ShowManualTaste:   VisMatchesOnly,
		ShowPlayCounts:    VisMatchesOnly,
		AllowLeaderboard:  true,
		FedVisibility:     FedPrivate, // opt-in: not federated until user explicitly enables
		SyncGranularity:   BucketDay,  // day bucket is the privacy-safe default
	}
}

// BucketGranularity controls the time window used for synchrony key derivation.
// Finer granularity = stronger signal, more privacy exposure.
type BucketGranularity string

const (
	BucketDay  BucketGranularity = "day"  // SHA256(mbid:YYYY-MM-DD)   — default, safe to federate
	BucketHour BucketGranularity = "hour" // SHA256(mbid:YYYY-MM-DDTHH) — local scoring only
	BucketNone BucketGranularity = "none" // opt-out of synchrony matching
)

// Listen is one individual scrobble / play event.
// Stored locally at full timestamp resolution; only the day bucket is federated.
type Listen struct {
	ID         int64     `json:"id"`
	ProfileID  int64     `json:"profile_id"`
	Source     Source    `json:"source"`
	MBID       string    `json:"mbid"`        // artist MBID; empty if unknown
	ArtistName string    `json:"artist_name"` // denormalised for display
	ListenedAt time.Time `json:"listened_at"` // full UTC timestamp
	ImportedAt time.Time `json:"imported_at"` // when we stored it
}

// ListenKey is the derived index entry for federation.
// key = hex(SHA256(mbid + ":" + bucket_value))
// bucket_day = "2026-12-06" for day granularity; "2026-12-06T14" for hour.
type ListenKey struct {
	ProfileID int64  `json:"profile_id"`
	Key       string `json:"key"`        // 64-char hex SHA256
	BucketDay string `json:"bucket_day"` // human-readable bucket for expiry/debug
	MBID      string `json:"mbid"`       // kept for local scoring (not federated)
}

// TasteEntry is one artist in a profile's taste vector.
type TasteEntry struct {
	ProfileID int64  `json:"profile_id"`
	Source    Source `json:"source"`
	MBID      string `json:"mbid"`
	Name      string `json:"name"`
	PlayCount int    `json:"play_count"`
	Rank      int    `json:"rank"` // 1 = top
}

// Match is a computed similarity between two profiles.
type Match struct {
	ID            int64     `json:"id"`
	ProfileA      int64     `json:"profile_a"`
	ProfileB      int64     `json:"profile_b"`
	HandleA       string    `json:"handle_a"`
	HandleB       string    `json:"handle_b"`
	Score         float64   `json:"score"`         // primary score [0,1]: synchrony if available, Jaccard fallback
	SyncScore     float64   `json:"sync_score"`    // synchrony score (0 if no listen events)
	JaccardScore  float64   `json:"jaccard_score"` // top-artist overlap score
	SharedCount   int       `json:"shared_count"`  // shared day-buckets (sync) or artists (jaccard)
	ScoringMethod string    `json:"scoring_method"` // "sync" | "jaccard" | "combined"
	ComputedAt    time.Time `json:"computed_at"`
	SharedArtists []Artist  `json:"shared_artists,omitempty"`
}

// FetchLog records every outbound API call for full transparency.
// Passwords and API keys are NEVER written here — only redacted placeholders.
type FetchLog struct {
	ID        int64     `json:"id"`
	ProfileID int64     `json:"profile_id"`
	Source    Source    `json:"source"`
	URL       string    `json:"url"`            // full URL — passwords replaced with ***
	Body      string    `json:"body,omitempty"` // POST body if any (secrets stripped)
	Status    int       `json:"status"`
	FetchedAt time.Time `json:"fetched_at"`
	Error     string    `json:"error,omitempty"`
}

// ServerConfig holds connection details for local media servers.
// Passwords and keys are stored in the DB but never written to FetchLog.
type ServerConfig struct {
	// Jellyfin
	JFBaseURL string `json:"jf_base_url,omitempty"`
	JFAPIKey  string `json:"jf_api_key,omitempty"` // header-only, never logged

	// Navidrome / any OpenSubsonic server
	NDBaseURL  string `json:"nd_base_url,omitempty"`
	NDUsername string `json:"nd_username,omitempty"`
	NDPassword string `json:"nd_password,omitempty"` // MD5-hashed before every request, never logged raw
}

// ── Federation ────────────────────────────────────────────────────────────────

// Peer is a known remote musictwin instance.
type Peer struct {
	ID           int64            `json:"id"`
	URL          string           `json:"url"`           // canonical https:// base URL
	PublicKey    ed25519.PublicKey `json:"public_key"`   // Ed25519
	Name         string           `json:"name"`          // human label set by that instance
	ProfileCount int              `json:"profile_count"`
	FirstSeen    time.Time        `json:"first_seen"`
	LastSeen     time.Time        `json:"last_seen"`
	Banned       bool             `json:"banned"`
	BanReason    string           `json:"ban_reason,omitempty"`
}

// PeerAnnouncement is what an instance broadcasts on the gossip layer.
// All fields except Signature are included in the signed payload.
type PeerAnnouncement struct {
	URL          string `json:"url"`
	PublicKey    string `json:"public_key"`    // hex-encoded Ed25519 public key
	Name         string `json:"name"`
	ProfileCount int    `json:"profile_count"`
	PowChallenge string `json:"pow_challenge"` // challenge this nonce was solved against
	PowNonce     string `json:"pow_nonce"`
	Timestamp    int64  `json:"timestamp"` // Unix seconds — reject if >10 min old
	Signature    string `json:"signature"` // hex Ed25519 sig over JSON of all other fields
}

// TasteKey is the minimal shareable unit sent over the federation layer.
// No play counts, no source label — just the artist identity.
type TasteKey struct {
	MBID string `json:"mbid"` // empty if not known
	Name string `json:"name"`
}

// RemoteProfile is a taste vector cached from another instance.
// Evicted after 7 days (TTL) or on tombstone receipt.
type RemoteProfile struct {
	ID          int64      `json:"id"`
	PeerID      int64      `json:"peer_id"`
	Fingerprint string     `json:"fingerprint"` // opaque stable ID, not reversible to handle
	TasteKeys   []TasteKey `json:"taste_keys"`
	FetchedAt   time.Time  `json:"fetched_at"`
	ExpiresAt   time.Time  `json:"expires_at"` // FetchedAt + 7 days
	Tombstoned  bool       `json:"tombstoned"`
}

// Tombstone is a signed deletion notice broadcast when a profile is deleted.
type Tombstone struct {
	Fingerprint string `json:"fingerprint"`
	DeletedAt   int64  `json:"deleted_at"` // Unix seconds
	Signature   string `json:"signature"`  // signed by the originating instance
	PublicKey   string `json:"public_key"` // of the originating instance
}

// FedSettings is the instance-level federation configuration.
type FedSettings struct {
	Enabled      bool   `json:"enabled"`       // master switch: join the network at all
	InstanceName string `json:"instance_name"` // human label shown to peers
	InstanceURL  string `json:"instance_url"`  // canonical public URL of this instance
}

// DefaultFedSettings returns federation disabled by default.
// Admin must explicitly enable it.
func DefaultFedSettings() FedSettings {
	return FedSettings{Enabled: false}
}

// FedVisibility is the per-profile federation opt-in.
// Independent of the local privacy settings.
type FedVisibility string

const (
	FedPublic  FedVisibility = "public"  // share taste vector with the network
	FedPrivate FedVisibility = "private" // local only, never federated
)

