// Package pkg contains all fetchers that pull top-artist data from
// external services.  Every outbound HTTP call is recorded in FetchLog
// so the user can see exactly what was sent where.
package pkg

import (
	"crypto/md5"  //nolint:gosec // Subsonic uses MD5 by spec
	"encoding/json"
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const fetchTimeout = 15 * time.Second

func httpClient() *http.Client {
	return &http.Client{Timeout: fetchTimeout}
}

// redactPassword replaces the value of any URL param named "p", "password",
// or "nd_password" with "***" so logs are safe.
func redactURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return raw
	}
	q := u.Query()
	for _, key := range []string{"p", "password", "nd_password"} {
		if q.Get(key) != "" {
			q.Set(key, "***")
		}
	}
	u.RawQuery = q.Encode()
	return u.String()
}

// ---- Last.fm -----------------------------------------------------------------

type lastFMArtist struct {
	Name       string `json:"name"`
	MBID       string `json:"mbid"`
	PlayCount  string `json:"playcount"`
}

type lastFMTopArtistsResponse struct {
	TopArtists struct {
		Artist []lastFMArtist `json:"artist"`
	} `json:"topartists"`
}

// FetchLastFM fetches the top 50 artists for a Last.fm user.
// No API key is required for this public endpoint.
func FetchLastFM(store *Store, profileID int64, username string) ([]TasteEntry, error) {
	endpoint := fmt.Sprintf(
		"https://ws.audioscrobbler.com/2.0/?method=user.gettopartists&user=%s&limit=50&period=overall&format=json",
		url.QueryEscape(username),
	)

	logEntry := FetchLog{
		ProfileID: profileID,
		Source:    SourceLastFM,
		URL:       endpoint, // no secrets in this URL
		FetchedAt: time.Now(),
	}

	resp, err := httpClient().Get(endpoint)
	if err != nil {
		logEntry.Error = err.Error()
		_ = store.LogFetch(logEntry)
		return nil, fmt.Errorf("lastfm fetch: %w", err)
	}
	defer resp.Body.Close()
	logEntry.Status = resp.StatusCode

	body, err := io.ReadAll(io.LimitReader(resp.Body, 512*1024))
	if err != nil {
		logEntry.Error = err.Error()
		_ = store.LogFetch(logEntry)
		return nil, fmt.Errorf("lastfm read: %w", err)
	}
	_ = store.LogFetch(logEntry)

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("lastfm HTTP %d", resp.StatusCode)
	}

	var parsed lastFMTopArtistsResponse
	if err := json.Unmarshal(body, &parsed); err != nil {
		return nil, fmt.Errorf("lastfm parse: %w", err)
	}

	entries := make([]TasteEntry, 0, len(parsed.TopArtists.Artist))
	for i, a := range parsed.TopArtists.Artist {
		pc, _ := strconv.Atoi(a.PlayCount)
		entries = append(entries, TasteEntry{
			ProfileID: profileID,
			Source:    SourceLastFM,
			MBID:      a.MBID,
			Name:      a.Name,
			PlayCount: pc,
			Rank:      i + 1,
		})
	}
	return entries, nil
}

// ---- ListenBrainz -----------------------------------------------------------

type lbArtist struct {
	ArtistName  string `json:"artist_name"`
	ArtistMBID  string `json:"artist_mbid"`  // may be absent
	ListenCount int    `json:"listen_count"`
}

type lbTopArtistsResponse struct {
	Payload struct {
		Artists []lbArtist `json:"artists"`
	} `json:"payload"`
}

// FetchListenBrainz fetches top artists from the ListenBrainz public API.
func FetchListenBrainz(store *Store, profileID int64, username string) ([]TasteEntry, error) {
	endpoint := fmt.Sprintf(
		"https://api.listenbrainz.org/1/stats/user/%s/artists?count=50&range=all_time",
		url.PathEscape(username),
	)

	logEntry := FetchLog{
		ProfileID: profileID,
		Source:    SourceListenBrainz,
		URL:       endpoint,
		FetchedAt: time.Now(),
	}

	resp, err := httpClient().Get(endpoint)
	if err != nil {
		logEntry.Error = err.Error()
		_ = store.LogFetch(logEntry)
		return nil, fmt.Errorf("listenbrainz fetch: %w", err)
	}
	defer resp.Body.Close()
	logEntry.Status = resp.StatusCode

	body, err := io.ReadAll(io.LimitReader(resp.Body, 512*1024))
	if err != nil {
		logEntry.Error = err.Error()
		_ = store.LogFetch(logEntry)
		return nil, fmt.Errorf("listenbrainz read: %w", err)
	}
	_ = store.LogFetch(logEntry)

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("listenbrainz HTTP %d: %s", resp.StatusCode, string(body))
	}

	var parsed lbTopArtistsResponse
	if err := json.Unmarshal(body, &parsed); err != nil {
		return nil, fmt.Errorf("listenbrainz parse: %w", err)
	}

	entries := make([]TasteEntry, 0, len(parsed.Payload.Artists))
	for i, a := range parsed.Payload.Artists {
		entries = append(entries, TasteEntry{
			ProfileID: profileID,
			Source:    SourceListenBrainz,
			MBID:      a.ArtistMBID,
			Name:      a.ArtistName,
			PlayCount: a.ListenCount,
			Rank:      i + 1,
		})
	}
	return entries, nil
}

// ---- Jellyfin ---------------------------------------------------------------
// Uses the native /Artists endpoint sorted by PlayCount.
// No plugin required. The Playback Reporting plugin path is exposed as a
// separate optional call but is documented clearly in the UI.

type jfArtistItem struct {
	ID       string `json:"Id"`
	Name     string `json:"Name"`
	UserData struct {
		PlayCount int `json:"PlayCount"`
	} `json:"UserData"`
	ProviderIDs map[string]string `json:"ProviderIds"`
}

type jfArtistsResponse struct {
	Items            []jfArtistItem `json:"Items"`
	TotalRecordCount int            `json:"TotalRecordCount"`
}

// FetchJellyfin fetches top artists from a Jellyfin server using the native
// /Artists API (no plugin required).
//
// baseURL example: "http://jellyfin.local:8096"
// userID:  Jellyfin user UUID (visible in Admin → Users)
// apiKey:  API key (Admin → API Keys); never written to FetchLog URL.
func FetchJellyfin(store *Store, profileID int64, cfg *ServerConfig, userID string) ([]TasteEntry, error) {
	if cfg.JFBaseURL == "" || cfg.JFAPIKey == "" {
		return nil, fmt.Errorf("jellyfin not configured (missing base URL or API key)")
	}
	if userID == "" {
		return nil, fmt.Errorf("jellyfin user ID required")
	}

	endpoint := fmt.Sprintf(
		"%s/Artists?userId=%s&sortBy=PlayCount&sortOrder=Descending&includeItemTypes=Audio&recursive=true&limit=50&fields=ProviderIds",
		strings.TrimRight(cfg.JFBaseURL, "/"),
		url.QueryEscape(userID),
	)

	// Log the URL without the API key; key goes in Authorization header only.
	logEntry := FetchLog{
		ProfileID: profileID,
		Source:    SourceJellyfin,
		URL:       endpoint, // no key in URL
		Body:      "", // GET, no body
		FetchedAt: time.Now(),
	}

	req, err := http.NewRequest(http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, fmt.Errorf("jellyfin request: %w", err)
	}
	req.Header.Set("Authorization",
		fmt.Sprintf(`MediaBrowser Token="%s"`, cfg.JFAPIKey))
	req.Header.Set("Accept", "application/json")

	resp, err := httpClient().Do(req)
	if err != nil {
		logEntry.Error = err.Error()
		_ = store.LogFetch(logEntry)
		return nil, fmt.Errorf("jellyfin fetch: %w", err)
	}
	defer resp.Body.Close()
	logEntry.Status = resp.StatusCode
	_ = store.LogFetch(logEntry)

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("jellyfin HTTP %d", resp.StatusCode)
	}

	var parsed jfArtistsResponse
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&parsed); err != nil {
		return nil, fmt.Errorf("jellyfin parse: %w", err)
	}

	entries := make([]TasteEntry, 0, len(parsed.Items))
	for i, item := range parsed.Items {
		mbid := item.ProviderIDs["MusicBrainzArtist"]
		entries = append(entries, TasteEntry{
			ProfileID: profileID,
			Source:    SourceJellyfin,
			MBID:      mbid,
			Name:      item.Name,
			PlayCount: item.UserData.PlayCount,
			Rank:      i + 1,
		})
	}
	return entries, nil
}

// ---- Navidrome / OpenSubsonic -----------------------------------------------
// Uses getAlbumList2?type=frequent to find most-played albums, then
// de-duplicates by artist name.  Navidrome does not have a dedicated
// getTopArtists endpoint in the base Subsonic spec; frequent albums
// is the best proxy and returns play counts per album which we sum.

// subsonicAuth builds the standard Subsonic token-auth query params.
// salt is random; we use the current Unix nano for simplicity (not
// security-critical — it just needs to differ between requests).
func subsonicAuth(username, password string) string {
	salt := fmt.Sprintf("%d", time.Now().UnixNano())
	//nolint:gosec // Subsonic specifies MD5; this is not a security choice
	token := fmt.Sprintf("%x", md5.Sum([]byte(password+salt)))
	return fmt.Sprintf("u=%s&t=%s&s=%s&v=1.16.1&c=musictwin&f=json",
		url.QueryEscape(username), token, salt)
}

type ndAlbum struct {
	ID         string `json:"id"`
	Artist     string `json:"artist"`
	ArtistID   string `json:"artistId"`
	PlayCount  int    `json:"playCount"`
}

type ndAlbumListResponse struct {
	SubsonicResponse struct {
		AlbumList2 struct {
			Album []ndAlbum `json:"album"`
		} `json:"albumList2"`
	} `json:"subsonic-response"`
}

type ndArtistInfoResponse struct {
	SubsonicResponse struct {
		ArtistInfo2 struct {
			MusicBrainzID string `json:"musicBrainzId"`
		} `json:"artistInfo2"`
	} `json:"subsonic-response"`
}

// FetchNavidrome fetches top artists from a Navidrome (or any OpenSubsonic)
// server.  It calls getAlbumList2?type=frequent to get the most-played albums,
// then aggregates play counts per artist.
//
// baseURL example: "http://navidrome.local:4533"
// Credentials are hashed (MD5+salt) before being sent; the raw password is
// never written to any log or URL.
func FetchNavidrome(store *Store, profileID int64, cfg *ServerConfig) ([]TasteEntry, error) {
	if cfg.NDBaseURL == "" || cfg.NDUsername == "" {
		return nil, fmt.Errorf("navidrome not configured (missing base URL or username)")
	}

	auth := subsonicAuth(cfg.NDUsername, cfg.NDPassword)
	endpoint := fmt.Sprintf(
		"%s/rest/getAlbumList2.view?%s&type=frequent&size=100",
		strings.TrimRight(cfg.NDBaseURL, "/"),
		auth,
	)

	// Redact password from the logged URL.
	logEntry := FetchLog{
		ProfileID: profileID,
		Source:    SourceNavidrome,
		URL:       redactURL(endpoint),
		FetchedAt: time.Now(),
	}

	resp, err := httpClient().Get(endpoint)
	if err != nil {
		logEntry.Error = err.Error()
		_ = store.LogFetch(logEntry)
		return nil, fmt.Errorf("navidrome fetch: %w", err)
	}
	defer resp.Body.Close()
	logEntry.Status = resp.StatusCode
	_ = store.LogFetch(logEntry)

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("navidrome HTTP %d", resp.StatusCode)
	}

	var parsed ndAlbumListResponse
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&parsed); err != nil {
		return nil, fmt.Errorf("navidrome parse: %w", err)
	}

	// Aggregate play counts per artist.
	type artistAcc struct {
		name     string
		artistID string
		plays    int
	}
	byID := make(map[string]*artistAcc)
	order := []string{}
	for _, alb := range parsed.SubsonicResponse.AlbumList2.Album {
		if _, ok := byID[alb.ArtistID]; !ok {
			byID[alb.ArtistID] = &artistAcc{name: alb.Artist, artistID: alb.ArtistID}
			order = append(order, alb.ArtistID)
		}
		byID[alb.ArtistID].plays += alb.PlayCount
	}

	// Optionally fetch MusicBrainz IDs via getArtistInfo2.
	// We fire these in sequence (not parallel) to be polite to the local server.
	mbids := make(map[string]string) // artistID → MBID
	for _, aid := range order {
		mbid := fetchNavidromeMBID(store, profileID, cfg, auth, aid)
		if mbid != "" {
			mbids[aid] = mbid
		}
	}

	entries := make([]TasteEntry, 0, len(order))
	for i, aid := range order {
		acc := byID[aid]
		entries = append(entries, TasteEntry{
			ProfileID: profileID,
			Source:    SourceNavidrome,
			MBID:      mbids[aid],
			Name:      acc.name,
			PlayCount: acc.plays,
			Rank:      i + 1,
		})
	}
	return entries, nil
}

// fetchNavidromeMBID calls getArtistInfo2 for a single artist to get the MBID.
// Failures are silent (MBID stays empty; matching still works via name).
func fetchNavidromeMBID(store *Store, profileID int64, cfg *ServerConfig, auth, artistID string) string {
	endpoint := fmt.Sprintf(
		"%s/rest/getArtistInfo2.view?%s&id=%s",
		strings.TrimRight(cfg.NDBaseURL, "/"),
		auth, url.QueryEscape(artistID),
	)

	logEntry := FetchLog{
		ProfileID: profileID,
		Source:    SourceNavidrome,
		URL:       redactURL(endpoint),
		FetchedAt: time.Now(),
	}

	resp, err := httpClient().Get(endpoint)
	if err != nil {
		logEntry.Error = err.Error()
		_ = store.LogFetch(logEntry)
		return ""
	}
	defer resp.Body.Close()
	logEntry.Status = resp.StatusCode
	_ = store.LogFetch(logEntry)

	if resp.StatusCode != http.StatusOK {
		return ""
	}

	var parsed ndArtistInfoResponse
	if err := json.NewDecoder(io.LimitReader(resp.Body, 64*1024)).Decode(&parsed); err != nil {
		return ""
	}
	return parsed.SubsonicResponse.ArtistInfo2.MusicBrainzID
}

// ---- XML fallback for Subsonic servers that don't support JSON --------------
// (kept for reference; unused when f=json is accepted)

type subsonicXMLArtist struct {
	XMLName xml.Name `xml:"artist"`
	Name    string   `xml:"name,attr"`
	ID      string   `xml:"id,attr"`
}
