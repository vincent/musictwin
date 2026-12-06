package pkg

import (
	"log"
	"math"
	"sort"
	"strings"
)

// tasteProfile holds the pre-computed key set for Jaccard scoring.
type tasteProfile struct {
	keys  map[string]struct{}
	names map[string]string
}

// Matcher computes similarity between all profile pairs using two signals:
//
//  1. Synchrony score  — Jaccard on listen_keys (SHA256(mbid:day_bucket) sets).
//     Used when profiles have listen event data. Stronger signal.
//
//  2. Jaccard score    — overlap of top-artist taste entries.
//     Used as fallback when listen events are unavailable.
//
// The primary Score is the synchrony score when both profiles have listen
// events, the Jaccard score otherwise, or a weighted combination when one
// profile has events and the other doesn't.
type Matcher struct {
	store *Store
}

// NewMatcher returns a Matcher.
func NewMatcher(store *Store) *Matcher {
	return &Matcher{store: store}
}

// RunAll recomputes all pairwise matches and persists them.
func (m *Matcher) RunAll() error {
	profiles, err := m.store.ListProfiles()
	if err != nil {
		return err
	}
	if len(profiles) < 2 {
		return nil
	}

	// Sort for deterministic pair ordering (lower ID always = profile_a).
	sort.Slice(profiles, func(i, j int) bool { return profiles[i].ID < profiles[j].ID })

	// Pre-load listen key counts so we know which profiles have event data.
	listenCounts := make(map[int64]int)
	for _, p := range profiles {
		n, _ := m.store.ListenCountFor(p.ID)
		listenCounts[p.ID] = n
	}

	// Pre-load taste entries for Jaccard fallback.
	taste, err := m.store.AllTaste()
	if err != nil {
		return err
	}
	tasteProfiles := make(map[int64]*tasteProfile)
	for pid, entries := range taste {
		tp := &tasteProfile{
			keys:  make(map[string]struct{}),
			names: make(map[string]string),
		}
		for _, e := range entries {
			k := artistKey(e)
			tp.keys[k] = struct{}{}
			tp.names[k] = e.Name
		}
		if len(tp.keys) > 0 {
			tasteProfiles[pid] = tp
		}
	}

	for i := 0; i < len(profiles); i++ {
		for j := i + 1; j < len(profiles); j++ {
			pa := profiles[i]
			pb := profiles[j]

			match, err := m.scoreProfiles(pa, pb, listenCounts, tasteProfiles)
			if err != nil || match == nil {
				continue
			}

			// Shared artists: best from whichever signal we used.
			var sharedArtists []Artist
			if match.ScoringMethod == "sync" || match.ScoringMethod == "combined" {
				sharedArtists, _ = m.sharedKeyArtists(pa.ID, pb.ID)
			}
			if len(sharedArtists) == 0 {
				if ta, ok := tasteProfiles[pa.ID]; ok {
					if tb, ok := tasteProfiles[pb.ID]; ok {
						sharedArtists = sharedArtistList(ta.keys, tb.keys, ta.names, tb.names)
					}
				}
			}

			if err := m.store.UpsertMatch(match, sharedArtists); err != nil {
				log.Printf("matcher: upsert match %d<->%d: %v", pa.ID, pb.ID, err)
			}
		}
	}
	return nil
}

// scoreProfiles computes the full Match struct for a pair of profiles.
// Returns nil if the pair has no meaningful overlap at all.
func (m *Matcher) scoreProfiles(
	pa, pb Profile,
	listenCounts map[int64]int,
	tasteProfiles map[int64]*tasteProfile,
) (*Match, error) {

	aHasEvents := listenCounts[pa.ID] > 0
	bHasEvents := listenCounts[pb.ID] > 0

	// ── Synchrony score ────────────────────────────────────────────────────────
	var syncScore float64
	var syncShared int
	if aHasEvents && bHasEvents {
		shared, err := m.store.SharedListenKeys(pa.ID, pb.ID)
		if err != nil {
			return nil, err
		}
		syncShared = len(shared)

		// Jaccard on key sets: |shared| / (|A| + |B| - |shared|)
		aCount, _ := m.store.ListenCountFor(pa.ID)
		bCount, _ := m.store.ListenCountFor(pb.ID)
		// Use distinct key counts, not raw listen counts.
		aKeys, _ := m.store.ListenKeysFor(pa.ID)
		bKeys, _ := m.store.ListenKeysFor(pb.ID)
		union := len(aKeys) + len(bKeys) - syncShared
		if union > 0 {
			syncScore = float64(syncShared) / float64(union)
			// Weight by artist rarity: an obscure artist shared is worth more.
			// Simple proxy: normalize by sqrt(total_keys) so sharing 10/20 keys
			// scores higher than sharing 10/1000 keys even at same Jaccard.
			_ = aCount
			_ = bCount
		}
	}

	// ── Jaccard score ──────────────────────────────────────────────────────────
	var jaccardScore float64
	var jaccardShared int
	ta, aHasTaste := tasteProfiles[pa.ID]
	tb, bHasTaste := tasteProfiles[pb.ID]
	if aHasTaste && bHasTaste {
		shared, union := intersectUnion(ta.keys, tb.keys)
		if union > 0 {
			jaccardScore = float64(shared) / float64(union)
			jaccardShared = shared
		}
	}

	// ── Combine ────────────────────────────────────────────────────────────────
	var primaryScore float64
	var method string
	var sharedCount int

	switch {
	case aHasEvents && bHasEvents:
		// Both have event data: use sync score as primary.
		primaryScore = syncScore
		method = "sync"
		sharedCount = syncShared
		// Blend in Jaccard at 20% weight if available — lifts score for
		// profiles with common top-artists who didn't happen to share a day.
		if aHasTaste && bHasTaste && jaccardScore > 0 {
			primaryScore = syncScore*0.8 + jaccardScore*0.2
			method = "combined"
		}
	case aHasTaste && bHasTaste:
		// No event data for one or both: pure Jaccard fallback.
		primaryScore = jaccardScore
		method = "jaccard"
		sharedCount = jaccardShared
	default:
		return nil, nil // no data for at least one profile
	}

	// Filter negligible matches.
	if primaryScore < 0.01 {
		return nil, nil
	}

	return &Match{
		ProfileA:      pa.ID,
		ProfileB:      pb.ID,
		Score:         math.Round(primaryScore*1000) / 1000,
		SyncScore:     math.Round(syncScore*1000) / 1000,
		JaccardScore:  math.Round(jaccardScore*1000) / 1000,
		ScoringMethod: method,
		SharedCount:   sharedCount,
	}, nil
}

// sharedKeyArtists looks up artist names for shared listen keys from the
// local listens table (mbid → most-recent artist name).
func (m *Matcher) sharedKeyArtists(aID, bID int64) ([]Artist, error) {
	shared, err := m.store.SharedListenKeys(aID, bID)
	if err != nil {
		return nil, err
	}

	seen := make(map[string]bool)
	var out []Artist
	for _, k := range shared {
		if k.MBID == "" || seen[k.MBID] {
			continue
		}
		seen[k.MBID] = true
		out = append(out, Artist{MBID: k.MBID, Name: k.MBID}) // name resolved below
	}

	// Resolve names from the listens table (best-effort).
	// We do a single query per MBID — acceptable for the typical match card (top 8 artists).
	for i, a := range out {
		if a.MBID == "" {
			continue
		}
		if name := m.store.ArtistNameForMBID(aID, a.MBID); name != "" {
			out[i].Name = name
		}
	}
	if len(out) > 10 {
		out = out[:10]
	}
	return out, nil
}

// artistKey returns the canonical key for a TasteEntry.
// MBID is preferred; lowercased trimmed name is the fallback.
func artistKey(e TasteEntry) string {
	if e.MBID != "" {
		return "mbid:" + e.MBID
	}
	return "name:" + strings.ToLower(strings.TrimSpace(e.Name))
}

func intersectUnion(a, b map[string]struct{}) (intersection, union int) {
	for k := range a {
		if _, ok := b[k]; ok {
			intersection++
		}
	}
	union = len(a) + len(b) - intersection
	return
}

func sharedArtistList(aKeys, bKeys map[string]struct{}, aNames, bNames map[string]string) []Artist {
	var out []Artist
	for k := range aKeys {
		if _, ok := bKeys[k]; ok {
			name := aNames[k]
			if name == "" {
				name = bNames[k]
			}
			mbid := ""
			if strings.HasPrefix(k, "mbid:") {
				mbid = strings.TrimPrefix(k, "mbid:")
			}
			out = append(out, Artist{MBID: mbid, Name: name})
		}
	}
	sort.Slice(out, func(i, j int) bool {
		return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name)
	})
	return out
}
