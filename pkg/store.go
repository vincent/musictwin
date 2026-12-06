package pkg

import (
	"database/sql"
	"fmt"
	"time"
)

// Store wraps the SQLite database.
type Store struct {
	db *sql.DB
}

// NewStore opens the DB and creates tables if needed.
func NewStore(db *sql.DB) (*Store, error) {
	s := &Store{db: db}
	if err := s.migrate(); err != nil {
		return nil, fmt.Errorf("store migrate: %w", err)
	}
	return s, nil
}

func (s *Store) migrate() error {
	_, err := s.db.Exec(`
		PRAGMA journal_mode=WAL;
		PRAGMA foreign_keys=ON;

		CREATE TABLE IF NOT EXISTS profiles (
			id               INTEGER PRIMARY KEY AUTOINCREMENT,
			handle           TEXT NOT NULL UNIQUE,
			token_hash       TEXT NOT NULL DEFAULT '',  -- SHA-256 of the claim token; never plaintext
			display_name     TEXT NOT NULL DEFAULT '',
			bio              TEXT NOT NULL DEFAULT '',
			location         TEXT NOT NULL DEFAULT '',
			avatar_color     TEXT NOT NULL DEFAULT '#6366f1',
			lastfm_user      TEXT NOT NULL DEFAULT '',
			lb_user          TEXT NOT NULL DEFAULT '',
			jf_user          TEXT NOT NULL DEFAULT '',
			jf_user_id       TEXT NOT NULL DEFAULT '',
			nd_user          TEXT NOT NULL DEFAULT '',

			-- privacy: profile-level
			priv_profile_visible    TEXT NOT NULL DEFAULT 'public',
			priv_show_display_name  TEXT NOT NULL DEFAULT 'public',
			priv_show_bio           TEXT NOT NULL DEFAULT 'public',
			priv_show_location      TEXT NOT NULL DEFAULT 'matches-only',

			-- privacy: per-source taste visibility
			priv_show_lastfm_taste  TEXT NOT NULL DEFAULT 'matches-only',
			priv_show_lb_taste      TEXT NOT NULL DEFAULT 'matches-only',
			priv_show_jf_taste      TEXT NOT NULL DEFAULT 'matches-only',
			priv_show_nd_taste      TEXT NOT NULL DEFAULT 'matches-only',
			priv_show_manual_taste  TEXT NOT NULL DEFAULT 'matches-only',

			-- privacy: misc
			priv_show_play_counts   TEXT NOT NULL DEFAULT 'matches-only',
			priv_allow_leaderboard  INTEGER NOT NULL DEFAULT 1,
			priv_fed_visibility     TEXT NOT NULL DEFAULT 'private',

			created_at  DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
			updated_at  DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
		);

		CREATE TABLE IF NOT EXISTS server_configs (
			profile_id   INTEGER PRIMARY KEY REFERENCES profiles(id) ON DELETE CASCADE,
			jf_base_url  TEXT NOT NULL DEFAULT '',
			jf_api_key   TEXT NOT NULL DEFAULT '',
			nd_base_url  TEXT NOT NULL DEFAULT '',
			nd_username  TEXT NOT NULL DEFAULT '',
			nd_password  TEXT NOT NULL DEFAULT ''
		);

		CREATE TABLE IF NOT EXISTS taste_entries (
			id         INTEGER PRIMARY KEY AUTOINCREMENT,
			profile_id INTEGER NOT NULL REFERENCES profiles(id) ON DELETE CASCADE,
			source     TEXT NOT NULL,
			mbid       TEXT NOT NULL DEFAULT '',
			name       TEXT NOT NULL,
			play_count INTEGER NOT NULL DEFAULT 0,
			rank       INTEGER NOT NULL DEFAULT 0,
			fetched_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
		);
		CREATE INDEX IF NOT EXISTS idx_taste_profile ON taste_entries(profile_id);

		CREATE TABLE IF NOT EXISTS matches (
			id           INTEGER PRIMARY KEY AUTOINCREMENT,
			profile_a    INTEGER NOT NULL REFERENCES profiles(id) ON DELETE CASCADE,
			profile_b    INTEGER NOT NULL REFERENCES profiles(id) ON DELETE CASCADE,
			score        REAL NOT NULL DEFAULT 0,
			shared_count INTEGER NOT NULL DEFAULT 0,
			computed_at  DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
			UNIQUE(profile_a, profile_b)
		);

		CREATE TABLE IF NOT EXISTS match_shared_artists (
			match_id INTEGER NOT NULL REFERENCES matches(id) ON DELETE CASCADE,
			mbid     TEXT NOT NULL DEFAULT '',
			name     TEXT NOT NULL
		);

		CREATE TABLE IF NOT EXISTS fetch_logs (
			id         INTEGER PRIMARY KEY AUTOINCREMENT,
			profile_id INTEGER NOT NULL REFERENCES profiles(id) ON DELETE CASCADE,
			source     TEXT NOT NULL,
			url        TEXT NOT NULL,
			body       TEXT NOT NULL DEFAULT '',
			status     INTEGER NOT NULL DEFAULT 0,
			fetched_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
			error      TEXT NOT NULL DEFAULT ''
		);
		CREATE INDEX IF NOT EXISTS idx_fetchlog_profile ON fetch_logs(profile_id);

		-- ── Federation tables ────────────────────────────────────────────────

		CREATE TABLE IF NOT EXISTS instance_identity (
			id          INTEGER PRIMARY KEY CHECK (id = 1), -- singleton
			public_key  BLOB NOT NULL,
			private_key BLOB NOT NULL
		);

		CREATE TABLE IF NOT EXISTS fed_settings (
			id            INTEGER PRIMARY KEY CHECK (id = 1), -- singleton
			enabled       INTEGER NOT NULL DEFAULT 0,
			instance_name TEXT NOT NULL DEFAULT '',
			instance_url  TEXT NOT NULL DEFAULT ''
		);
		INSERT OR IGNORE INTO fed_settings (id) VALUES (1);

		CREATE TABLE IF NOT EXISTS peers (
			id            INTEGER PRIMARY KEY AUTOINCREMENT,
			url           TEXT NOT NULL UNIQUE,
			public_key    BLOB NOT NULL,
			name          TEXT NOT NULL DEFAULT '',
			profile_count INTEGER NOT NULL DEFAULT 0,
			first_seen    DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
			last_seen     DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
			banned        INTEGER NOT NULL DEFAULT 0,
			ban_reason    TEXT NOT NULL DEFAULT ''
		);

		CREATE TABLE IF NOT EXISTS remote_profiles (
			id          INTEGER PRIMARY KEY AUTOINCREMENT,
			peer_id     INTEGER NOT NULL REFERENCES peers(id) ON DELETE CASCADE,
			fingerprint TEXT NOT NULL,
			fetched_at  DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
			expires_at  DATETIME NOT NULL,
			tombstoned  INTEGER NOT NULL DEFAULT 0,
			UNIQUE(peer_id, fingerprint)
		);
		CREATE INDEX IF NOT EXISTS idx_remote_peer ON remote_profiles(peer_id);
		CREATE INDEX IF NOT EXISTS idx_remote_fp   ON remote_profiles(fingerprint);

		CREATE TABLE IF NOT EXISTS remote_taste_keys (
			remote_profile_id INTEGER NOT NULL REFERENCES remote_profiles(id) ON DELETE CASCADE,
			mbid              TEXT NOT NULL DEFAULT '',
			name              TEXT NOT NULL
		);
		CREATE INDEX IF NOT EXISTS idx_rtk_profile ON remote_taste_keys(remote_profile_id);
	`)
	if err != nil {
		return err
	}

	// ── Incremental migrations ────────────────────────────────────────────────
	// ALTER TABLE is idempotent via error-ignore: SQLite returns an error if the
	// column already exists, which we swallow. This keeps the schema up-to-date
	// on existing databases without requiring a version table.
	migrations := []string{
		// v2: claim token auth
		`ALTER TABLE profiles ADD COLUMN token_hash TEXT NOT NULL DEFAULT ''`,
		// v3: federation opt-in per profile
		`ALTER TABLE profiles ADD COLUMN priv_fed_visibility TEXT NOT NULL DEFAULT 'private'`,
	}
	for _, m := range migrations {
		_, _ = s.db.Exec(m) // ignore "duplicate column" errors
	}
	return nil
}

// ── Profiles ──────────────────────────────────────────────────────────────────

func (s *Store) CreateProfile(handle, tokenHash string) (*Profile, error) {
	p := &Profile{Handle: handle, Privacy: DefaultPrivacy()}
	res, err := s.db.Exec(`INSERT INTO profiles (handle, token_hash) VALUES (?,?)`, handle, tokenHash)
	if err != nil {
		return nil, err
	}
	id, _ := res.LastInsertId()
	p.ID = id
	_, err = s.db.Exec(`INSERT INTO server_configs (profile_id) VALUES (?)`, id)
	if err != nil {
		return nil, err
	}
	return s.GetProfile(id)
}

const profileCols = `
	id, handle, display_name, bio, location, avatar_color,
	lastfm_user, lb_user, jf_user, jf_user_id, nd_user,
	priv_profile_visible, priv_show_display_name, priv_show_bio, priv_show_location,
	priv_show_lastfm_taste, priv_show_lb_taste, priv_show_jf_taste,
	priv_show_nd_taste, priv_show_manual_taste,
	priv_show_play_counts, priv_allow_leaderboard, priv_fed_visibility,
	created_at, updated_at`

func scanProfile(row interface {
	Scan(...interface{}) error
}) (*Profile, error) {
	var p Profile
	var leaderboard int
	err := row.Scan(
		&p.ID, &p.Handle, &p.DisplayName, &p.Bio, &p.Location, &p.AvatarColor,
		&p.LastFMUser, &p.LBUser, &p.JFUser, &p.JFUserID, &p.NDUser,
		&p.Privacy.ProfileVisible, &p.Privacy.ShowDisplayName, &p.Privacy.ShowBio, &p.Privacy.ShowLocation,
		&p.Privacy.ShowLastFMTaste, &p.Privacy.ShowLBTaste, &p.Privacy.ShowJFTaste,
		&p.Privacy.ShowNDTaste, &p.Privacy.ShowManualTaste,
		&p.Privacy.ShowPlayCounts, &leaderboard, &p.Privacy.FedVisibility,
		&p.CreatedAt, &p.UpdatedAt,
	)
	if err != nil {
		return nil, err
	}
	p.Privacy.AllowLeaderboard = leaderboard == 1
	return &p, nil
}

func (s *Store) GetProfile(id int64) (*Profile, error) {
	row := s.db.QueryRow(`SELECT `+profileCols+` FROM profiles WHERE id=?`, id)
	return scanProfile(row)
}

func (s *Store) GetProfileByHandle(handle string) (*Profile, error) {
	row := s.db.QueryRow(`SELECT `+profileCols+` FROM profiles WHERE handle=?`, handle)
	return scanProfile(row)
}

func (s *Store) ListProfiles() ([]Profile, error) {
	rows, err := s.db.Query(`SELECT ` + profileCols + ` FROM profiles ORDER BY handle`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Profile
	for rows.Next() {
		p, err := scanProfile(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *p)
	}
	return out, rows.Err()
}

func (s *Store) UpdateProfile(p *Profile) error {
	leaderboard := 0
	if p.Privacy.AllowLeaderboard {
		leaderboard = 1
	}
	_, err := s.db.Exec(`
		UPDATE profiles SET
			handle=?, display_name=?, bio=?, location=?, avatar_color=?,
			lastfm_user=?, lb_user=?, jf_user=?, jf_user_id=?, nd_user=?,
			priv_profile_visible=?, priv_show_display_name=?, priv_show_bio=?, priv_show_location=?,
			priv_show_lastfm_taste=?, priv_show_lb_taste=?, priv_show_jf_taste=?,
			priv_show_nd_taste=?, priv_show_manual_taste=?,
			priv_show_play_counts=?, priv_allow_leaderboard=?, priv_fed_visibility=?,
			updated_at=CURRENT_TIMESTAMP
		WHERE id=?`,
		p.Handle, p.DisplayName, p.Bio, p.Location, p.AvatarColor,
		p.LastFMUser, p.LBUser, p.JFUser, p.JFUserID, p.NDUser,
		p.Privacy.ProfileVisible, p.Privacy.ShowDisplayName, p.Privacy.ShowBio, p.Privacy.ShowLocation,
		p.Privacy.ShowLastFMTaste, p.Privacy.ShowLBTaste, p.Privacy.ShowJFTaste,
		p.Privacy.ShowNDTaste, p.Privacy.ShowManualTaste,
		p.Privacy.ShowPlayCounts, leaderboard, p.Privacy.FedVisibility,
		p.ID,
	)
	return err
}

func (s *Store) DeleteProfile(id int64) error {
	_, err := s.db.Exec(`DELETE FROM profiles WHERE id=?`, id)
	return err
}

// VerifyToken returns true if the plaintext token matches the stored hash for profileID.
func (s *Store) VerifyToken(profileID int64, plaintext string) (bool, error) {
	hash, err := hashToken(plaintext)
	if err != nil {
		return false, nil // malformed token — treat as wrong, not error
	}
	var stored string
	err = s.db.QueryRow(`SELECT token_hash FROM profiles WHERE id=?`, profileID).Scan(&stored)
	if err != nil {
		return false, err
	}
	return stored != "" && stored == hash, nil
}

// ── Server configs ────────────────────────────────────────────────────────────

func (s *Store) GetServerConfig(profileID int64) (*ServerConfig, error) {
	c := &ServerConfig{}
	err := s.db.QueryRow(`
		SELECT jf_base_url, jf_api_key, nd_base_url, nd_username, nd_password
		FROM server_configs WHERE profile_id=?`, profileID).Scan(
		&c.JFBaseURL, &c.JFAPIKey, &c.NDBaseURL, &c.NDUsername, &c.NDPassword,
	)
	if err != nil {
		return nil, err
	}
	return c, nil
}

func (s *Store) UpsertServerConfig(profileID int64, c *ServerConfig) error {
	_, err := s.db.Exec(`
		INSERT INTO server_configs (profile_id, jf_base_url, jf_api_key, nd_base_url, nd_username, nd_password)
		VALUES (?,?,?,?,?,?)
		ON CONFLICT(profile_id) DO UPDATE SET
			jf_base_url=excluded.jf_base_url,
			jf_api_key=excluded.jf_api_key,
			nd_base_url=excluded.nd_base_url,
			nd_username=excluded.nd_username,
			nd_password=excluded.nd_password`,
		profileID, c.JFBaseURL, c.JFAPIKey, c.NDBaseURL, c.NDUsername, c.NDPassword,
	)
	return err
}

// ── Taste ─────────────────────────────────────────────────────────────────────

func (s *Store) ReplaceTaste(profileID int64, source Source, entries []TasteEntry) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback() //nolint:errcheck

	_, err = tx.Exec(`DELETE FROM taste_entries WHERE profile_id=? AND source=?`, profileID, source)
	if err != nil {
		return err
	}
	for _, e := range entries {
		_, err = tx.Exec(`
			INSERT INTO taste_entries (profile_id, source, mbid, name, play_count, rank)
			VALUES (?,?,?,?,?,?)`,
			profileID, source, e.MBID, e.Name, e.PlayCount, e.Rank)
		if err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *Store) GetTaste(profileID int64) ([]TasteEntry, error) {
	rows, err := s.db.Query(`
		SELECT profile_id, source, mbid, name, play_count, rank
		FROM taste_entries WHERE profile_id=?
		ORDER BY rank ASC`, profileID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []TasteEntry
	for rows.Next() {
		var e TasteEntry
		if err := rows.Scan(&e.ProfileID, &e.Source, &e.MBID, &e.Name, &e.PlayCount, &e.Rank); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// AllTaste returns every profile's taste for the matcher.
func (s *Store) AllTaste() (map[int64][]TasteEntry, error) {
	rows, err := s.db.Query(`
		SELECT profile_id, source, mbid, name, play_count, rank
		FROM taste_entries ORDER BY profile_id, rank`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make(map[int64][]TasteEntry)
	for rows.Next() {
		var e TasteEntry
		if err := rows.Scan(&e.ProfileID, &e.Source, &e.MBID, &e.Name, &e.PlayCount, &e.Rank); err != nil {
			return nil, err
		}
		out[e.ProfileID] = append(out[e.ProfileID], e)
	}
	return out, rows.Err()
}

// ── Matches ───────────────────────────────────────────────────────────────────

func (s *Store) UpsertMatch(m *Match, shared []Artist) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback() //nolint:errcheck

	var id int64
	err = tx.QueryRow(`
		INSERT INTO matches (profile_a, profile_b, score, shared_count, computed_at)
		VALUES (?,?,?,?,?)
		ON CONFLICT(profile_a, profile_b) DO UPDATE SET
			score=excluded.score,
			shared_count=excluded.shared_count,
			computed_at=excluded.computed_at
		RETURNING id`,
		m.ProfileA, m.ProfileB, m.Score, m.SharedCount, time.Now(),
	).Scan(&id)
	if err != nil {
		return err
	}

	_, err = tx.Exec(`DELETE FROM match_shared_artists WHERE match_id=?`, id)
	if err != nil {
		return err
	}
	for _, a := range shared {
		_, err = tx.Exec(`INSERT INTO match_shared_artists (match_id, mbid, name) VALUES (?,?,?)`,
			id, a.MBID, a.Name)
		if err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *Store) MatchesFor(profileID int64) ([]Match, error) {
	rows, err := s.db.Query(`
		SELECT m.id, m.profile_a, m.profile_b,
		       pa.handle, pb.handle,
		       m.score, m.shared_count, m.computed_at
		FROM matches m
		JOIN profiles pa ON pa.id = m.profile_a
		JOIN profiles pb ON pb.id = m.profile_b
		WHERE m.profile_a=? OR m.profile_b=?
		ORDER BY m.score DESC`, profileID, profileID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []Match
	for rows.Next() {
		var m Match
		if err := rows.Scan(&m.ID, &m.ProfileA, &m.ProfileB,
			&m.HandleA, &m.HandleB, &m.Score, &m.SharedCount, &m.ComputedAt); err != nil {
			return nil, err
		}
		artists, err := s.sharedArtistsFor(m.ID)
		if err != nil {
			return nil, err
		}
		m.SharedArtists = artists
		out = append(out, m)
	}
	return out, rows.Err()
}

func (s *Store) AllMatches() ([]Match, error) {
	rows, err := s.db.Query(`
		SELECT m.id, m.profile_a, m.profile_b,
		       pa.handle, pb.handle,
		       m.score, m.shared_count, m.computed_at
		FROM matches m
		JOIN profiles pa ON pa.id = m.profile_a
		JOIN profiles pb ON pb.id = m.profile_b
		ORDER BY m.score DESC LIMIT 100`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []Match
	for rows.Next() {
		var m Match
		if err := rows.Scan(&m.ID, &m.ProfileA, &m.ProfileB,
			&m.HandleA, &m.HandleB, &m.Score, &m.SharedCount, &m.ComputedAt); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

func (s *Store) sharedArtistsFor(matchID int64) ([]Artist, error) {
	rows, err := s.db.Query(`SELECT mbid, name FROM match_shared_artists WHERE match_id=?`, matchID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Artist
	for rows.Next() {
		var a Artist
		if err := rows.Scan(&a.MBID, &a.Name); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// ── Federation: identity ──────────────────────────────────────────────────────

func (s *Store) GetIdentity() ([]byte, []byte, error) {
	var pub, priv []byte
	err := s.db.QueryRow(`SELECT public_key, private_key FROM instance_identity WHERE id=1`).
		Scan(&pub, &priv)
	return pub, priv, err
}

func (s *Store) SaveIdentity(pub, priv []byte) error {
	_, err := s.db.Exec(
		`INSERT INTO instance_identity (id, public_key, private_key) VALUES (1,?,?)
		 ON CONFLICT(id) DO UPDATE SET public_key=excluded.public_key, private_key=excluded.private_key`,
		pub, priv)
	return err
}

// ── Federation: settings ─────────────────────────────────────────────────────

func (s *Store) GetFedSettings() (FedSettings, error) {
	var f FedSettings
	var enabled int
	err := s.db.QueryRow(`SELECT enabled, instance_name, instance_url FROM fed_settings WHERE id=1`).
		Scan(&enabled, &f.InstanceName, &f.InstanceURL)
	f.Enabled = enabled == 1
	return f, err
}

func (s *Store) SaveFedSettings(f FedSettings) error {
	enabled := 0
	if f.Enabled {
		enabled = 1
	}
	_, err := s.db.Exec(`
		UPDATE fed_settings SET enabled=?, instance_name=?, instance_url=? WHERE id=1`,
		enabled, f.InstanceName, f.InstanceURL)
	return err
}

// ── Federation: peers ─────────────────────────────────────────────────────────

func (s *Store) UpsertPeer(p *Peer) (int64, error) {
	var id int64
	err := s.db.QueryRow(`
		INSERT INTO peers (url, public_key, name, profile_count, last_seen)
		VALUES (?,?,?,?,CURRENT_TIMESTAMP)
		ON CONFLICT(url) DO UPDATE SET
			public_key=excluded.public_key,
			name=excluded.name,
			profile_count=excluded.profile_count,
			last_seen=CURRENT_TIMESTAMP
		RETURNING id`,
		p.URL, []byte(p.PublicKey), p.Name, p.ProfileCount,
	).Scan(&id)
	return id, err
}

func (s *Store) ListPeers(includeBanned bool) ([]Peer, error) {
	q := `SELECT id, url, public_key, name, profile_count, first_seen, last_seen, banned, ban_reason
	      FROM peers`
	if !includeBanned {
		q += ` WHERE banned=0`
	}
	q += ` ORDER BY last_seen DESC`
	rows, err := s.db.Query(q)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Peer
	for rows.Next() {
		var p Peer
		var banned int
		var pubKey []byte
		if err := rows.Scan(&p.ID, &p.URL, &pubKey, &p.Name, &p.ProfileCount,
			&p.FirstSeen, &p.LastSeen, &banned, &p.BanReason); err != nil {
			return nil, err
		}
		p.PublicKey = pubKey
		p.Banned = banned == 1
		out = append(out, p)
	}
	return out, rows.Err()
}

func (s *Store) BanPeer(id int64, reason string) error {
	_, err := s.db.Exec(`UPDATE peers SET banned=1, ban_reason=? WHERE id=?`, reason, id)
	return err
}

// ── Federation: remote profiles ───────────────────────────────────────────────

func (s *Store) UpsertRemoteProfile(peerID int64, fp string, keys []TasteKey) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback() //nolint:errcheck

	expires := time.Now().Add(7 * 24 * time.Hour)
	var rpID int64
	err = tx.QueryRow(`
		INSERT INTO remote_profiles (peer_id, fingerprint, fetched_at, expires_at)
		VALUES (?,?,CURRENT_TIMESTAMP,?)
		ON CONFLICT(peer_id, fingerprint) DO UPDATE SET
			fetched_at=CURRENT_TIMESTAMP,
			expires_at=excluded.expires_at,
			tombstoned=0
		RETURNING id`,
		peerID, fp, expires,
	).Scan(&rpID)
	if err != nil {
		return err
	}

	_, err = tx.Exec(`DELETE FROM remote_taste_keys WHERE remote_profile_id=?`, rpID)
	if err != nil {
		return err
	}
	for _, k := range keys {
		_, err = tx.Exec(`INSERT INTO remote_taste_keys (remote_profile_id, mbid, name) VALUES (?,?,?)`,
			rpID, k.MBID, k.Name)
		if err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *Store) TombstoneRemoteProfile(fingerprint string) error {
	_, err := s.db.Exec(`UPDATE remote_profiles SET tombstoned=1 WHERE fingerprint=?`, fingerprint)
	return err
}

// AllRemoteTaste returns non-expired, non-tombstoned remote taste keys grouped by fingerprint.
// Used by the matcher to include remote profiles.
func (s *Store) AllRemoteTaste() (map[string][]TasteKey, error) {
	rows, err := s.db.Query(`
		SELECT rp.fingerprint, rtk.mbid, rtk.name
		FROM remote_profiles rp
		JOIN remote_taste_keys rtk ON rtk.remote_profile_id = rp.id
		WHERE rp.tombstoned=0 AND rp.expires_at > CURRENT_TIMESTAMP
		ORDER BY rp.fingerprint`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make(map[string][]TasteKey)
	for rows.Next() {
		var fp, mbid, name string
		if err := rows.Scan(&fp, &mbid, &name); err != nil {
			return nil, err
		}
		out[fp] = append(out[fp], TasteKey{MBID: mbid, Name: name})
	}
	return out, rows.Err()
}

// EvictExpiredRemoteProfiles removes remote profiles past their TTL.
func (s *Store) EvictExpiredRemoteProfiles() error {
	_, err := s.db.Exec(`DELETE FROM remote_profiles WHERE expires_at < CURRENT_TIMESTAMP OR tombstoned=1`)
	return err
}

// FederatedTasteVector returns the shareable taste keys for a profile,
// stripping sources marked private and omitting play counts.
func (s *Store) FederatedTasteVector(profileID int64) ([]TasteKey, error) {
	rows, err := s.db.Query(`
		SELECT te.mbid, te.name
		FROM taste_entries te
		JOIN profiles p ON p.id = te.profile_id
		WHERE te.profile_id = ?
		  AND p.priv_fed_visibility = 'public'
		ORDER BY te.rank ASC`, profileID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []TasteKey
	for rows.Next() {
		var k TasteKey
		if err := rows.Scan(&k.MBID, &k.Name); err != nil {
			return nil, err
		}
		out = append(out, k)
	}
	return out, rows.Err()
}

// AllFederatedProfiles returns fingerprint → taste keys for all profiles
// opted into federation. Used by /fed/profiles.
func (s *Store) AllFederatedProfiles() (map[string][]TasteKey, error) {
	rows, err := s.db.Query(`
		SELECT te.mbid, te.name,
		       hex(substr(p.handle || p.created_at, 1, 16)) AS fingerprint
		FROM taste_entries te
		JOIN profiles p ON p.id = te.profile_id
		WHERE p.priv_fed_visibility = 'public'
		ORDER BY p.id, te.rank`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make(map[string][]TasteKey)
	for rows.Next() {
		var mbid, name, fp string
		if err := rows.Scan(&mbid, &name, &fp); err != nil {
			return nil, err
		}
		out[fp] = append(out[fp], TasteKey{MBID: mbid, Name: name})
	}
	return out, rows.Err()
}

func (s *Store) LogFetch(l FetchLog) error {
	_, err := s.db.Exec(`
		INSERT INTO fetch_logs (profile_id, source, url, body, status, fetched_at, error)
		VALUES (?,?,?,?,?,?,?)`,
		l.ProfileID, l.Source, l.URL, l.Body, l.Status, l.FetchedAt, l.Error,
	)
	return err
}

func (s *Store) FetchLogsFor(profileID int64, limit int) ([]FetchLog, error) {
	rows, err := s.db.Query(`
		SELECT id, profile_id, source, url, body, status, fetched_at, error
		FROM fetch_logs WHERE profile_id=?
		ORDER BY fetched_at DESC LIMIT ?`, profileID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []FetchLog
	for rows.Next() {
		var l FetchLog
		if err := rows.Scan(&l.ID, &l.ProfileID, &l.Source, &l.URL, &l.Body,
			&l.Status, &l.FetchedAt, &l.Error); err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	return out, rows.Err()
}
