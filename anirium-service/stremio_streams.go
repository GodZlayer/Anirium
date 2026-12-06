package main

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

var (
	kitsuLookupMu    sync.Mutex
	kitsuLookupCache = map[int]int{}
)

func resolveKitsuIDByTitle(ctx context.Context, query PlaybackPrepareRequest) int {
	if testing.Testing() {
		return 0
	}
	if query.MALID > 0 {
		kitsuLookupMu.Lock()
		if cached, ok := kitsuLookupCache[query.MALID]; ok {
			kitsuLookupMu.Unlock()
			return cached
		}
		kitsuLookupMu.Unlock()
	}

	candidates := []string{}
	wanted := map[string]bool{}
	seen := map[string]bool{}
	add := func(raw string) {
		raw = strings.NewReplacer("`", "'", "’", "'", "‘", "'").Replace(strings.TrimSpace(raw))
		if raw == "" || len([]rune(raw)) < 2 || len([]rune(raw)) > 200 {
			return
		}
		norm := normalizeIdentityTitle(raw)
		if norm == "" {
			return
		}
		wanted[norm] = true
		if !seen[norm] && len(candidates) < 6 {
			seen[norm] = true
			candidates = append(candidates, raw)
		}
	}
	add(query.Title)
	add(query.TitleEnglish)
	add(query.TitleRomaji)
	for _, alias := range query.Aliases {
		add(alias)
	}

	foundID := 0
	lookupCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()

	for _, title := range candidates {
		if lookupCtx.Err() != nil {
			break
		}
		var resp struct {
			Data []struct {
				ID         string `json:"id"`
				Attributes struct {
					CanonicalTitle    string            `json:"canonicalTitle"`
					Titles            map[string]string `json:"titles"`
					AbbreviatedTitles []string          `json:"abbreviatedTitles"`
				} `json:"attributes"`
			} `json:"data"`
		}
		endpoint := "https://kitsu.io/api/edge/anime?filter[text]=" + url.QueryEscape(title) + "&page[limit]=5"
		if !identityJSON(lookupCtx, endpoint, &resp) {
			continue
		}
		for _, item := range resp.Data {
			idNum, err := strconv.Atoi(strings.TrimSpace(item.ID))
			if err != nil || idNum < 1 {
				continue
			}
			matched := wanted[normalizeIdentityTitle(item.Attributes.CanonicalTitle)]
			if !matched {
				for _, t := range item.Attributes.Titles {
					if wanted[normalizeIdentityTitle(t)] {
						matched = true
						break
					}
				}
			}
			if !matched {
				for _, t := range item.Attributes.AbbreviatedTitles {
					if wanted[normalizeIdentityTitle(t)] {
						matched = true
						break
					}
				}
			}
			if matched {
				foundID = idNum
				break
			}
		}
		if foundID > 0 {
			break
		}
	}

	if query.MALID > 0 {
		kitsuLookupMu.Lock()
		kitsuLookupCache[query.MALID] = foundID
		kitsuLookupMu.Unlock()
	}
	return foundID
}

func hasStremioStreams(manifest ProviderManifest) bool {
	for _, media := range []string{"anime", "series", "movie"} {
		for _, id := range []string{"kitsu:1:1", "mal:1:1", "tt1:1:1"} {
			if supportsStremioResource(manifest, "stream", media, id) {
				return true
			}
		}
	}
	return false
}

type stremioStreamIdentity struct{ Media, ID string }

func streamIdentity(ctx context.Context, manifest ProviderManifest, query PlaybackPrepareRequest) stremioStreamIdentity {
	identities := streamIdentities(ctx, manifest, query)
	if len(identities) == 0 {
		return stremioStreamIdentity{}
	}
	return identities[0]
}

func streamIdentities(ctx context.Context, manifest ProviderManifest, query PlaybackPrepareRequest) []stremioStreamIdentity {
	identities := []stremioStreamIdentity{}
	seen := map[stremioStreamIdentity]bool{}
	add := func(media, id string) {
		if media == "" || id == "" {
			return
		}
		item := stremioStreamIdentity{Media: media, ID: id}
		if seen[item] {
			return
		}
		seen[item] = true
		identities = append(identities, item)
	}

	if query.VideoID != "" && supportsStremioResource(manifest, "stream", query.MediaType, query.VideoID) {
		add(query.MediaType, query.VideoID)
	}
	if query.KitsuID > 0 && query.Episode > 0 {
		id := fmt.Sprintf("kitsu:%d:%d", query.KitsuID, query.Episode)
		mediaTypes := []string{"anime", "series"}
		if query.Format == "MOVIE" && query.EpisodeCount == 1 {
			id, mediaTypes = fmt.Sprintf("kitsu:%d", query.KitsuID), []string{"movie"}
		}
		for _, media := range mediaTypes {
			if supportsStremioResource(manifest, "stream", media, id) {
				add(media, id)
				break
			}
		}
	}
	if query.MALID < 1 || query.Episode < 1 {
		return identities
	}
	movie := query.Format == "MOVIE" && query.EpisodeCount == 1 && query.Episode == 1
	if movie {
		id := fmt.Sprintf("mal:%d", query.MALID)
		if supportsStremioResource(manifest, "stream", "movie", id) {
			add("movie", id)
		}
	}
	// A provider declaring MAL accepts this exact work identity without title matching.
	mal := fmt.Sprintf("mal:%d:%d", query.MALID, query.Episode)
	for _, media := range []string{"anime", "series"} {
		if supportsStremioResource(manifest, "stream", media, mal) {
			add(media, mal)
			break
		}
	}
	if supportsStremioResource(manifest, "stream", "anime", "kitsu:1:1") ||
		supportsStremioResource(manifest, "stream", "series", "kitsu:1:1") ||
		(movie && supportsStremioResource(manifest, "stream", "movie", "kitsu:1")) {
		var mapping struct {
			Mappings struct {
				MAL   int `json:"mal_id"`
				Kitsu int `json:"kitsu_id"`
			} `json:"mappings"`
			Episodes map[string]struct {
				Episode string `json:"episode"`
			} `json:"episodes"`
		}
		kitsuID := 0
		explicitKitsuMapping := false
		if identityJSON(ctx, "https://api.ani.zip/mappings?mal_id="+strconv.Itoa(query.MALID), &mapping) &&
			mapping.Mappings.MAL == query.MALID &&
			mapping.Mappings.Kitsu >= 1 {
			explicitKitsuMapping = true
			if mapping.Episodes[strconv.Itoa(query.Episode)].Episode == strconv.Itoa(query.Episode) {
				kitsuID = mapping.Mappings.Kitsu
			}
		}
		if kitsuID == 0 && !explicitKitsuMapping {
			kitsuID = resolveKitsuIDByTitle(ctx, query)
		}
		if kitsuID >= 1 {
			if movie {
				id := fmt.Sprintf("kitsu:%d", kitsuID)
				if supportsStremioResource(manifest, "stream", "movie", id) {
					add("movie", id)
				}
			}
			kitsu := fmt.Sprintf("kitsu:%d:%d", kitsuID, query.Episode)
			for _, media := range []string{"anime", "series"} {
				if supportsStremioResource(manifest, "stream", media, kitsu) {
					add(media, kitsu)
					break
				}
			}
		}
	}
	if query.VideoID == "" &&
		(supportsStremioResource(manifest, "stream", "series", "tt0:1:1") ||
			(movie && supportsStremioResource(manifest, "stream", "movie", "tt0"))) {
		resolved := query.ManifestSnapshots.episodeIdentity(ctx, query)
		if resolved.VideoID != "" && supportsStremioResource(manifest, "stream", resolved.MediaType, resolved.VideoID) {
			add(resolved.MediaType, resolved.VideoID)
		}
	}
	return identities
}

func isFrenchOnlyMultiTitle(lower string) bool {
	return strings.Contains(lower, "vostfr") ||
		strings.Contains(lower, "subfrench") ||
		strings.Contains(lower, "(vf,") ||
		strings.Contains(lower, "(vf ") ||
		strings.Contains(lower, " vf,") ||
		strings.Contains(lower, "french")
}

func cleanStremioMagnetDN(title, name string) string {
	for _, raw := range []string{title, name} {
		for _, line := range strings.Split(raw, "\n") {
			cleaned := strings.TrimSpace(line)
			if cleaned == "" {
				continue
			}
			cleaned = strings.Map(func(r rune) rune {
				if r < 0x20 || r == 0x7f {
					return -1
				}
				return r
			}, cleaned)
			cleaned = strings.TrimSpace(cleaned)
			if cleaned == "" {
				continue
			}
			runes := []rune(cleaned)
			if len(runes) > 240 {
				cleaned = string(runes[:240])
			}
			return cleaned
		}
	}
	return ""
}

func inferStremioAudioHint(name, title string) string {
	raw := strings.TrimSpace(name + "\n" + title)
	if raw == "" {
		return ""
	}
	var audioLines []string
	for _, line := range strings.Split(raw, "\n") {
		l := strings.ToLower(strings.TrimSpace(line))
		if l == "" {
			continue
		}
		// Skip Torrentio's subtitle/tracker metadata lines when inferring audio language.
		if strings.Contains(l, "💬") || strings.Contains(l, "👤") {
			continue
		}
		audioLines = append(audioLines, l)
	}
	combined := strings.Join(audioLines, " ")
	if combined == "" {
		combined = strings.ToLower(raw)
	}
	if strings.Contains(combined, "dublado") ||
		strings.Contains(combined, "pt-br dub") ||
		strings.Contains(combined, "ptbr dub") ||
		strings.Contains(combined, "audio pt") ||
		strings.Contains(combined, "áudio pt") ||
		strings.Contains(combined, "português dub") ||
		strings.Contains(combined, "portugues dub") ||
		(strings.Contains(combined, "🇧🇷") && !strings.Contains(combined, "legendado") && !strings.Contains(combined, "sub")) {
		return "por"
	}
	if !isFrenchOnlyMultiTitle(combined) && (strings.Contains(combined, "multi-audio") ||
		strings.Contains(combined, "multi audio") ||
		strings.Contains(combined, ".multi.") ||
		strings.Contains(combined, " multi ") ||
		strings.Contains(combined, "[multi]") ||
		strings.HasSuffix(combined, " multi")) {
		return "multi"
	}
	if strings.Contains(combined, "dual-audio") ||
		strings.Contains(combined, "dual audio") ||
		strings.Contains(combined, ".dual.") ||
		strings.Contains(combined, " dual ") ||
		strings.Contains(combined, "[dual]") {
		return "dual"
	}
	if strings.Contains(combined, "🇯🇵") ||
		strings.Contains(combined, "legendado") ||
		strings.Contains(combined, "japones") ||
		strings.Contains(combined, "japonês") {
		return "jpn"
	}
	return ""
}

func isDirectHTTPSMediaURL(raw string) bool {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return false
	}
	u, err := url.Parse(trimmed)
	if err != nil || u.Host == "" || u.User != nil || u.Fragment != "" {
		return false
	}
	if strings.EqualFold(u.Scheme, "https") {
		return true
	}
	if strings.EqualFold(u.Scheme, "http") && trustedLocalProvider(u.Host) {
		return true
	}
	return false
}

func searchStremioStreams(ctx context.Context, server ProviderServer, manifest ProviderManifest, query PlaybackPrepareRequest) []ProviderSearchResult {
	identities := streamIdentities(ctx, manifest, query)
	if len(identities) == 0 {
		return nil
	}
	base, err := url.Parse(server.ManifestURL)
	if err != nil {
		return nil
	}
	for _, identity := range identities {
		if ctx.Err() != nil {
			break
		}
		endpoint := base.ResolveReference(&url.URL{Path: "stream/" + identity.Media + "/" + identity.ID + ".json"})
		request, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint.String(), nil)
		if err != nil {
			continue
		}
		response, err := providerHTTPClient.Do(request)
		if err != nil {
			continue
		}
		var payload struct {
			Streams []struct {
				InfoHash string   `json:"infoHash"`
				URL      string   `json:"url"`
				FileIdx  *int     `json:"fileIdx"`
				Title    string   `json:"title"`
				Name     string   `json:"name"`
				Sources  []string `json:"sources"`
			} `json:"streams"`
		}
		status := response.StatusCode
		decodeErr := decodeProviderJSON(response.Body, 4<<20, &payload)
		response.Body.Close()
		if status != 200 || decodeErr != nil || len(payload.Streams) == 0 {
			continue
		}
		results := []ProviderSearchResult{}
		for _, stream := range payload.Streams {
			audioHint := inferStremioAudioHint(stream.Name, stream.Title)
			displayTitle := strings.TrimSpace(stream.Title)
			if displayTitle == "" {
				displayTitle = strings.TrimSpace(stream.Name)
			}
			if strings.TrimSpace(stream.InfoHash) != "" {
				values := url.Values{"xt": []string{"urn:btih:" + stream.InfoHash}}
				if dn := cleanStremioMagnetDN(stream.Title, stream.Name); dn != "" {
					values.Set("dn", dn)
				}
				if stream.FileIdx != nil {
					if *stream.FileIdx < 0 {
						continue
					}
					values.Set("so", strconv.Itoa(*stream.FileIdx))
				}
				for _, source := range stream.Sources {
					if strings.HasPrefix(source, "tracker:") {
						values.Add("tr", strings.TrimPrefix(source, "tracker:"))
					}
				}
				magnet := "magnet:?" + values.Encode()
				hash, valid := normalizedMagnetHash(magnet)
				if !valid {
					continue
				}
				results = append(results, ProviderSearchResult{
					Provider:      manifest.ID,
					Title:         displayTitle,
					Magnet:        magnet,
					InfoHash:      hash,
					AudioLangHint: audioHint,
				})
			} else if isDirectHTTPSMediaURL(stream.URL) {
				results = append(results, ProviderSearchResult{
					Provider:      manifest.ID,
					Title:         displayTitle,
					Magnet:        strings.TrimSpace(stream.URL),
					AudioLangHint: audioHint,
				})
			}
			if len(results) >= 128 {
				break
			}
		}
		if len(results) > 0 {
			return results
		}
	}
	return nil
}
