package pkg

import (
	"log"
	"sort"
	"strings"
)

// Matcher computes Jaccard similarity between all profile pairs and stores
// the results.  It is safe to call concurrently; each call runs a full
// recompute (fine for small instances; can be made incremental later).
type Matcher struct {
	store *Store
}

// NewMatcher returns a Matcher.
func NewMatcher(store *Store) *Matcher {
	return &Matcher{store: store}
}

// RunAll recomputes all pairwise matches and persists them.
func (m *Matcher) RunAll() error {
	taste, err := m.store.AllTaste()
	if err != nil {
		return err
	}

	// Build per-profile key sets. Keys are MBIDs when present, lowercased
	// names as fallback (lets Last.fm + Navidrome records merge even without MBID).
	type profile struct {
		id   int64
		keys map[string]struct{}
		// name map for reverse lookup in results
		names map[string]string
	}

	var profiles []profile
	for pid, entries := range taste {
		keys := make(map[string]struct{})
		names := make(map[string]string)
		for _, e := range entries {
			key := artistKey(e)
			keys[key] = struct{}{}
			names[key] = e.Name
		}
		if len(keys) > 0 {
			profiles = append(profiles, profile{id: pid, keys: keys, names: names})
		}
	}

	// Sort for deterministic pair ordering (lower ID always = profile_a).
	sort.Slice(profiles, func(i, j int) bool { return profiles[i].id < profiles[j].id })

	for i := 0; i < len(profiles); i++ {
		for j := i + 1; j < len(profiles); j++ {
			a := profiles[i]
			b := profiles[j]

			shared, union := intersectUnion(a.keys, b.keys)
			if union == 0 {
				continue
			}
			score := float64(shared) / float64(union)
			if score < 0.01 {
				// No meaningful overlap — skip to keep the matches table clean.
				continue
			}

			sharedArtists := sharedArtistList(a.keys, b.keys, a.names, b.names)

			match := &Match{
				ProfileA:    a.id,
				ProfileB:    b.id,
				Score:       score,
				SharedCount: shared,
			}
			if err := m.store.UpsertMatch(match, sharedArtists); err != nil {
				log.Printf("matcher: upsert match %d<->%d: %v", a.id, b.id, err)
			}
		}
	}
	return nil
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
	// union = |a| + |b| - |intersection|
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
