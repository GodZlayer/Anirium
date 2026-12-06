package main

import (
	"net/url"
	"strings"
)

// Canonicalize identity from the magnet itself, never the provider's claimed
// hash. Merge tracker announcements across duplicate results in stable order.
func pooledMagnets(results []ProviderSearchResult) []string {
	hashes := []string{}
	values := map[string]url.Values{}
	announcements := map[string]map[string]map[string]bool{}
	conflicts := map[string]bool{}
	for _, result := range results {
		hash, valid := normalizedMagnetHash(result.Magnet)
		if !valid {
			continue
		}
		uri, err := url.Parse(result.Magnet)
		if err != nil {
			continue
		}
		query := uri.Query()
		if _, exists := values[hash]; !exists {
			hashes = append(hashes, hash)
			values[hash] = url.Values{"xt": []string{"urn:btih:" + hash}}
			if name := query.Get("dn"); name != "" {
				values[hash].Set("dn", name)
			} else if fallback := cleanStremioMagnetDN(result.Title, ""); fallback != "" {
				values[hash].Set("dn", fallback)
			}
			if selected := query.Get("so"); selected != "" {
				values[hash].Set("so", selected)
			}
			announcements[hash] = map[string]map[string]bool{}
		} else if values[hash].Get("dn") == "" {
			if name := query.Get("dn"); name != "" {
				values[hash].Set("dn", name)
			} else if fallback := cleanStremioMagnetDN(result.Title, ""); fallback != "" {
				values[hash].Set("dn", fallback)
			}
		}
		if selected := query.Get("so"); selected != "" {
			if previous := values[hash].Get("so"); previous != "" && previous != selected {
				conflicts[hash] = true
			}
			values[hash].Set("so", selected)
		}
		// Trackers, web seeds and explicit peers are independent discovery
		// hints. Deduplicating the hash must not discard any provider's hints.
		for _, key := range []string{"tr", "ws", "x.pe"} {
			if announcements[hash][key] == nil {
				announcements[hash][key] = map[string]bool{}
			}
			for _, hint := range query[key] {
				if hint != "" && !announcements[hash][key][hint] {
					values[hash].Add(key, hint)
					announcements[hash][key][hint] = true
				}
			}
		}
	}
	magnets := make([]string, 0, len(hashes))
	for _, hash := range hashes {
		if conflicts[hash] {
			continue
		}
		magnets = append(magnets, "magnet:?"+values[hash].Encode())
	}
	return magnets
}

func audioHintRank(hint string) int {
	switch hint {
	case "por":
		return 4
	case "multi":
		return 3
	case "dual":
		return 2
	case "jpn":
		return 1
	default:
		return 0
	}
}

func pooledPlaybackSources(results []ProviderSearchResult) ([]string, map[string]string) {
	magnets, hints, _ := pooledPlaybackSourcesWithProvenance(results)
	return magnets, hints
}

func pooledPlaybackSourcesWithProvenance(results []ProviderSearchResult) ([]string, map[string]string, map[string]magnetProvenance) {
	magnets := pooledMagnets(results)
	hints := map[string]string{}
	hashHints := map[string]string{}
	provenance := map[string]magnetProvenance{}
	for _, result := range results {
		if hash, valid := normalizedMagnetHash(result.Magnet); valid {
			p := provenance[hash]
			if result.Provider != "" && !containsString(p.AddonIDs, result.Provider) {
				p.AddonIDs = append(p.AddonIDs, result.Provider)
			}
			if title := strings.TrimSpace(result.Title); title != "" && !containsString(p.Titles, title) {
				p.Titles = append(p.Titles, title)
			}
			if result.Seeders > p.MaxSeeders {
				p.MaxSeeders = result.Seeders
			}
			provenance[hash] = p
			if result.AudioLangHint != "" && audioHintRank(result.AudioLangHint) > audioHintRank(hashHints[hash]) {
				hashHints[hash] = result.AudioLangHint
			}
		}
	}
	for _, magnet := range magnets {
		if hash, valid := normalizedMagnetHash(magnet); valid && hashHints[hash] != "" {
			hints[magnet] = hashHints[hash]
		}
	}
	seenDirect := map[string]bool{}
	for _, result := range results {
		if !isDirectHTTPSMediaURL(result.Magnet) {
			continue
		}
		raw := result.Magnet
		if seenDirect[raw] {
			continue
		}
		seenDirect[raw] = true
		magnets = append(magnets, raw)
		if result.AudioLangHint != "" {
			hints[raw] = result.AudioLangHint
		}
	}
	return magnets, hints, provenance
}

func onlyTorrentMagnets(sources []string) []string {
	out := make([]string, 0, len(sources))
	for _, s := range sources {
		if _, ok := normalizedMagnetHash(s); ok {
			out = append(out, s)
		}
	}
	return out
}
