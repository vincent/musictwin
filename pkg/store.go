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
	`)
	return err
}

// ── Profiles ──────────────────────────────────────────────────────────────────

func (s *Store) CreateProfile(handle string) (*Profile, error) {
	p := &Profile{Handle: handle, Privacy: DefaultPrivacy()}
	res, err := s.db.Exec(`INSERT INTO profiles (handle) VALUES (?)`, handle)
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
	priv_show_play_counts, priv_allow_leaderboard,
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
		&p.Privacy.ShowPlayCounts, &leaderboard,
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
			priv_show_play_counts=?, priv_allow_leaderboard=?,
			updated_at=CURRENT_TIMESTAMP
		WHERE id=?`,
		p.Handle, p.DisplayName, p.Bio, p.Location, p.AvatarColor,
		p.LastFMUser, p.LBUser, p.JFUser, p.JFUserID, p.NDUser,
		p.Privacy.ProfileVisible, p.Privacy.ShowDisplayName, p.Privacy.ShowBio, p.Privacy.ShowLocation,
		p.Privacy.ShowLastFMTaste, p.Privacy.ShowLBTaste, p.Privacy.ShowJFTaste,
		p.Privacy.ShowNDTaste, p.Privacy.ShowManualTaste,
		p.Privacy.ShowPlayCounts, leaderboard,
		p.ID,
	)
	return err
}

func (s *Store) DeleteProfile(id int64) error {
	_, err := s.db.Exec(`DELETE FROM profiles WHERE id=?`, id)
	return err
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

// ── Fetch logs ────────────────────────────────────────────────────────────────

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
