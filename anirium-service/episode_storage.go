package main

import (
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

const maxEpisodeStorageEntries = 3

var nonSlugChars = regexp.MustCompile(`[^a-z0-9]+`)

type episodeHLSRange struct {
	Quality string  `json:"quality"`
	Start   float64 `json:"start"`
	RelPath string  `json:"relPath"`
}

type episodeIndexEntry struct {
	EpisodeKey        string             `json:"episodeKey"`
	WorkID            string             `json:"workId,omitempty"`
	EpisodeID         string             `json:"episodeId,omitempty"`
	WorkTitle         string             `json:"workTitle,omitempty"`
	Season            int                `json:"season,omitempty"`
	Episode           int                `json:"episode,omitempty"`
	RelDir            string             `json:"relDir"`
	Magnets           []string           `json:"magnets,omitempty"`
	PreferredMagnets  []string           `json:"preferredMagnets,omitempty"`
	PreferredFiles    map[string]string  `json:"preferredFiles,omitempty"`
	AudioHints        map[string]string  `json:"audioHints,omitempty"`
	ExternalSubtitles []ProviderSubtitle `json:"externalSubtitles,omitempty"`
	InfoHashes        []string           `json:"infoHashes,omitempty"`
	Qualities         []string           `json:"qualities,omitempty"`
	Duration          float64            `json:"duration,omitempty"`
	HLSRanges         []episodeHLSRange  `json:"hlsRanges,omitempty"`
	SubtitleCount     int                `json:"subtitleCount,omitempty"`
	DownloadedBytes   int64              `json:"downloadedBytes,omitempty"`
	LastAccessedAt    time.Time          `json:"lastAccessedAt"`
}

type persistedHLSTrackMeta struct {
	Kind              string  `json:"kind"`
	Variant           string  `json:"variant"`
	SourceKey         string  `json:"sourceKey"`
	Start             float64 `json:"start"`
	Duration          float64 `json:"duration"`
	DeliveredDuration float64 `json:"deliveredDuration"`
	Bandwidth         int64   `json:"bandwidth,omitempty"`
}

func sourceStorageKey(source string) string {
	resolved := resolveMediaSource(source)
	if resolved.DirectURL != "" {
		sum := sha1.Sum([]byte(resolved.DirectURL))
		return "url:" + hex.EncodeToString(sum[:10])
	}
	if hash, ok := normalizedMagnetHash(resolved.Magnet); ok {
		return hash
	}
	if hash, ok := normalizedMagnetHash(source); ok {
		return hash
	}
	trimmed := strings.TrimSpace(source)
	if trimmed == "" {
		return ""
	}
	sum := sha1.Sum([]byte(trimmed))
	return "src:" + hex.EncodeToString(sum[:10])
}

func magnetStorageKey(raw string) string {
	if hash, ok := normalizedMagnetHash(raw); ok {
		return hash
	}
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	sum := sha1.Sum([]byte(trimmed))
	return "url:" + hex.EncodeToString(sum[:10])
}

func stableSubtitleIdentityKey(block persistedSubtitleBlock) string {
	kind := strings.ToLower(strings.TrimSpace(block.Kind))
	switch kind {
	case "embedded":
		if block.SourceHash != "" && block.HasStreamIndex {
			return fmt.Sprintf("embedded|%s|%d", strings.ToLower(strings.TrimSpace(block.SourceHash)), block.StreamIndex)
		}
	case "sidecar":
		if block.SourceHash != "" && strings.TrimSpace(block.FilePath) != "" {
			return fmt.Sprintf("sidecar|%s|%s", strings.ToLower(strings.TrimSpace(block.SourceHash)), strings.TrimSpace(block.FilePath))
		}
	case "external":
		if strings.TrimSpace(block.ExternalURL) != "" {
			return fmt.Sprintf("external|%s", strings.TrimSpace(block.ExternalURL))
		}
	}
	return strings.TrimSpace(block.TrackID)
}

type episodeStorageManager struct {
	mu      sync.Mutex
	rootDir string
	entries map[string]*episodeIndexEntry
}

var globalEpisodeStorage = &episodeStorageManager{
	entries: map[string]*episodeIndexEntry{},
}

func slugifyFolderSegment(raw string, maxLen int) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	s = nonSlugChars.ReplaceAllString(s, "-")
	s = strings.Trim(s, "-")
	if s == "" {
		s = "work"
	}
	if maxLen > 0 && len(s) > maxLen {
		s = strings.TrimRight(s[:maxLen], "-")
	}
	return s
}

func shortStableID(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "00000000"
	}
	sum := sha1.Sum([]byte(raw))
	return hex.EncodeToString(sum[:4])
}

func episodeRelativeDir(workTitle, workID string, season, episode int, episodeID string) string {
	workSlug := slugifyFolderSegment(workTitle, 40)
	workFolder := fmt.Sprintf("%s_%s", workSlug, shortStableID(workID+workTitle))
	if season <= 0 {
		season = 1
	}
	epFolder := fmt.Sprintf("S%02dE%02d_%s", season, episode, shortStableID(episodeID+fmt.Sprintf(":%d:%d", season, episode)))
	return filepath.Join(workFolder, epFolder)
}

func (m *episodeStorageManager) init(baseDir string) {
	baseDir = strings.TrimSpace(baseDir)
	if baseDir == "" {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.rootDir = filepath.Join(baseDir, "episodes")
	_ = os.MkdirAll(m.rootDir, 0o700)
	m.entries = map[string]*episodeIndexEntry{}
	m.loadIndexLocked()
}

func (m *episodeStorageManager) indexPathLocked() string {
	if m.rootDir == "" {
		return ""
	}
	return filepath.Join(m.rootDir, "index.json")
}

func (m *episodeStorageManager) loadIndexLocked() {
	p := m.indexPathLocked()
	if p == "" {
		return
	}
	raw, err := os.ReadFile(p)
	if err != nil {
		return
	}
	var list []*episodeIndexEntry
	if json.Unmarshal(raw, &list) != nil {
		return
	}
	for _, entry := range list {
		if entry != nil && entry.EpisodeKey != "" {
			m.entries[entry.EpisodeKey] = entry
		}
	}
}

func (m *episodeStorageManager) saveIndexLocked() {
	p := m.indexPathLocked()
	if p == "" {
		return
	}
	list := make([]*episodeIndexEntry, 0, len(m.entries))
	for _, entry := range m.entries {
		list = append(list, entry)
	}
	sort.Slice(list, func(i, j int) bool {
		return list[i].LastAccessedAt.After(list[j].LastAccessedAt)
	})
	if raw, err := json.MarshalIndent(list, "", "  "); err == nil {
		_ = os.WriteFile(p, raw, 0o600)
	}
}

func (m *episodeStorageManager) ensureEpisodeDir(episodeKey, workTitle, workID string, season, episode int, episodeID string) (string, *episodeIndexEntry) {
	episodeKey = strings.TrimSpace(episodeKey)
	if episodeKey == "" {
		return "", nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.rootDir == "" {
		return "", nil
	}
	now := time.Now().UTC()
	entry, ok := m.entries[episodeKey]
	if !ok {
		rel := episodeRelativeDir(workTitle, workID, season, episode, episodeID)
		entry = &episodeIndexEntry{
			EpisodeKey: episodeKey,
			WorkID:     workID,
			EpisodeID:  episodeID,
			WorkTitle:  workTitle,
			Season:     season,
			Episode:    episode,
			RelDir:     rel,
		}
		m.entries[episodeKey] = entry
	}
	entry.LastAccessedAt = now
	if workTitle != "" && entry.WorkTitle == "" {
		entry.WorkTitle = workTitle
	}
	fullDir := filepath.Join(m.rootDir, entry.RelDir)
	_ = os.MkdirAll(filepath.Join(fullDir, "subtitles"), 0o700)
	_ = os.MkdirAll(filepath.Join(fullDir, "pieces"), 0o700)
	_ = os.MkdirAll(filepath.Join(fullDir, "hls"), 0o700)

	// Enforce strict 3-episode LRU: when a 4th episode enters, remove the oldest folder.
	var evictedMagnets []string
	for len(m.entries) > maxEpisodeStorageEntries {
		var oldestKey string
		var oldestTime time.Time
		for k, e := range m.entries {
			if k == episodeKey {
				continue
			}
			if oldestKey == "" || e.LastAccessedAt.Before(oldestTime) {
				oldestKey = k
				oldestTime = e.LastAccessedAt
			}
		}
		if oldestKey == "" {
			break
		}
		evicted := m.entries[oldestKey]
		delete(m.entries, oldestKey)
		if evicted != nil {
			evictedMagnets = append(evictedMagnets, evicted.PreferredMagnets...)
			evictedMagnets = append(evictedMagnets, evicted.Magnets...)
			if evicted.RelDir != "" {
				evictedFull := filepath.Join(m.rootDir, evicted.RelDir)
				_ = os.RemoveAll(evictedFull)
				// Remove parent work folder if now empty.
				parent := filepath.Dir(evictedFull)
				if parent != m.rootDir {
					_ = os.Remove(parent)
				}
				appendLog(fmt.Sprintf("[EpisodeCache] EVICT oldest=%s dir=%s", oldestKey, evicted.RelDir))
			}
		}
	}
	if len(evictedMagnets) > 0 {
		retained := map[string]bool{}
		for _, other := range m.entries {
			if other == nil {
				continue
			}
			for _, mag := range other.PreferredMagnets {
				if h, ok := normalizedMagnetHash(mag); ok {
					retained[h] = true
				}
			}
			for _, mag := range other.Magnets {
				if h, ok := normalizedMagnetHash(mag); ok {
					retained[h] = true
				}
			}
		}
		var dropHashes []string
		seenDrop := map[string]bool{}
		for _, mag := range evictedMagnets {
			if h, ok := normalizedMagnetHash(mag); ok && !retained[h] && !seenDrop[h] {
				seenDrop[h] = true
				dropHashes = append(dropHashes, h)
			}
		}
		if len(dropHashes) > 0 {
			go dropRetainedHashes(dropHashes)
		}
	}

	m.saveEpisodeGuideLocked(fullDir, entry)
	m.saveIndexLocked()
	cp := *entry
	return fullDir, &cp
}

func (m *episodeStorageManager) saveEpisodeGuideLocked(fullDir string, entry *episodeIndexEntry) {
	if fullDir == "" || entry == nil {
		return
	}
	if raw, err := json.MarshalIndent(entry, "", "  "); err == nil {
		_ = os.WriteFile(filepath.Join(fullDir, "episode.json"), raw, 0o600)
	}
}

func (m *episodeStorageManager) lookup(episodeKey string) (string, *episodeIndexEntry, bool) {
	episodeKey = strings.TrimSpace(episodeKey)
	if episodeKey == "" {
		return "", nil, false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.rootDir == "" {
		return "", nil, false
	}
	entry, ok := m.entries[episodeKey]
	if !ok || entry == nil || entry.RelDir == "" {
		return "", nil, false
	}
	fullDir := filepath.Join(m.rootDir, entry.RelDir)
	if _, err := os.Stat(fullDir); err != nil {
		return "", nil, false
	}
	cp := *entry
	return fullDir, &cp, true
}

func (m *episodeStorageManager) recordMagnets(episodeKey, workTitle, workID string, season, episode int, episodeID string, magnets []string) {
	if len(magnets) == 0 {
		return
	}
	fullDir, _ := m.ensureEpisodeDir(episodeKey, workTitle, workID, season, episode, episodeID)
	if fullDir == "" {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if entry, ok := m.entries[episodeKey]; ok && entry != nil {
		entry.Magnets = append([]string(nil), magnets...)
		entry.LastAccessedAt = time.Now().UTC()
		m.saveEpisodeGuideLocked(fullDir, entry)
		m.saveIndexLocked()
	}
}

func (m *episodeStorageManager) recordAudioHints(episodeKey string, hints map[string]string) {
	episodeKey = strings.TrimSpace(episodeKey)
	if episodeKey == "" || len(hints) == 0 {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.rootDir == "" {
		return
	}
	entry, ok := m.entries[episodeKey]
	if !ok || entry == nil || entry.RelDir == "" {
		return
	}
	if entry.AudioHints == nil {
		entry.AudioHints = map[string]string{}
	}
	changed := false
	for k, v := range hints {
		if k != "" && v != "" && entry.AudioHints[k] != v {
			entry.AudioHints[k] = v
			changed = true
		}
	}
	if !changed {
		return
	}
	entry.LastAccessedAt = time.Now().UTC()
	fullDir := filepath.Join(m.rootDir, entry.RelDir)
	m.saveEpisodeGuideLocked(fullDir, entry)
	m.saveIndexLocked()
}

func (m *episodeStorageManager) recordExternalSubtitles(episodeKey string, subs []ProviderSubtitle) {
	episodeKey = strings.TrimSpace(episodeKey)
	if episodeKey == "" || len(subs) == 0 {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.rootDir == "" {
		return
	}
	entry, ok := m.entries[episodeKey]
	if !ok || entry == nil || entry.RelDir == "" {
		return
	}
	seen := make(map[string]bool, len(entry.ExternalSubtitles))
	for _, s := range entry.ExternalSubtitles {
		seen[s.URL] = true
	}
	changed := false
	for _, s := range subs {
		if strings.TrimSpace(s.URL) == "" || seen[s.URL] {
			continue
		}
		seen[s.URL] = true
		entry.ExternalSubtitles = append(entry.ExternalSubtitles, s)
		changed = true
	}
	if !changed {
		return
	}
	entry.LastAccessedAt = time.Now().UTC()
	fullDir := filepath.Join(m.rootDir, entry.RelDir)
	m.saveEpisodeGuideLocked(fullDir, entry)
	m.saveIndexLocked()
}

// recordEpisodeFile remembers the matched file path for a torrent hash without
// promoting an unplayed/probed magnet into PreferredMagnets.
func (m *episodeStorageManager) recordEpisodeFile(episodeKey, magnet, filePath string) {
	episodeKey = strings.TrimSpace(episodeKey)
	magnet = strings.TrimSpace(magnet)
	filePath = strings.TrimSpace(filePath)
	if episodeKey == "" || magnet == "" || filePath == "" {
		return
	}
	key := magnetStorageKey(magnet)
	if key == "" {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.rootDir == "" {
		return
	}
	entry, ok := m.entries[episodeKey]
	if !ok || entry == nil || entry.RelDir == "" {
		return
	}
	if entry.PreferredFiles == nil {
		entry.PreferredFiles = map[string]string{}
	}
	if entry.PreferredFiles[key] == filePath {
		return
	}
	entry.PreferredFiles[key] = filePath
	entry.LastAccessedAt = time.Now().UTC()
	m.saveEpisodeGuideLocked(filepath.Join(m.rootDir, entry.RelDir), entry)
	m.saveIndexLocked()
}

func (m *episodeStorageManager) recordPreferredMagnet(episodeKey, magnet, filePath string) {
	episodeKey = strings.TrimSpace(episodeKey)
	magnet = strings.TrimSpace(magnet)
	if episodeKey == "" || magnet == "" {
		return
	}
	key := magnetStorageKey(magnet)
	if key == "" {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.rootDir == "" {
		return
	}
	entry, ok := m.entries[episodeKey]
	if !ok || entry == nil || entry.RelDir == "" {
		return
	}
	if filePath != "" {
		if entry.PreferredFiles == nil {
			entry.PreferredFiles = map[string]string{}
		}
		entry.PreferredFiles[key] = filePath
	}
	alreadyFirst := len(entry.PreferredMagnets) > 0 && magnetStorageKey(entry.PreferredMagnets[0]) == key
	if !alreadyFirst {
		nextPref := make([]string, 0, len(entry.PreferredMagnets)+1)
		nextPref = append(nextPref, magnet)
		for _, existing := range entry.PreferredMagnets {
			if magnetStorageKey(existing) == key {
				continue
			}
			nextPref = append(nextPref, existing)
			if len(nextPref) >= 8 {
				break
			}
		}
		entry.PreferredMagnets = nextPref
	}
	// Keep preferred magnet at the front of entry.Magnets as well.
	if len(entry.Magnets) == 0 || magnetStorageKey(entry.Magnets[0]) != key {
		nextMags := make([]string, 0, len(entry.Magnets)+1)
		nextMags = append(nextMags, magnet)
		for _, existing := range entry.Magnets {
			if magnetStorageKey(existing) == key {
				continue
			}
			nextMags = append(nextMags, existing)
		}
		entry.Magnets = nextMags
	}
	entry.LastAccessedAt = time.Now().UTC()
	fullDir := filepath.Join(m.rootDir, entry.RelDir)
	m.saveEpisodeGuideLocked(fullDir, entry)
	m.saveIndexLocked()
}

func (m *episodeStorageManager) preferredMagnetsForEpisode(episodeKey string) []string {
	episodeKey = strings.TrimSpace(episodeKey)
	if episodeKey == "" {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	entry, ok := m.entries[episodeKey]
	if !ok || entry == nil || len(entry.PreferredMagnets) == 0 {
		return nil
	}
	return append([]string(nil), entry.PreferredMagnets...)
}

func (m *episodeStorageManager) orderedMagnetsForEpisode(episodeKey string) ([]string, map[string]string, []ProviderSubtitle, bool) {
	episodeKey = strings.TrimSpace(episodeKey)
	if episodeKey == "" {
		return nil, nil, nil, false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.rootDir == "" {
		return nil, nil, nil, false
	}
	entry, ok := m.entries[episodeKey]
	if !ok || entry == nil || entry.RelDir == "" {
		return nil, nil, nil, false
	}
	fullDir := filepath.Join(m.rootDir, entry.RelDir)
	if _, err := os.Stat(fullDir); err != nil {
		return nil, nil, nil, false
	}
	seen := map[string]bool{}
	ordered := make([]string, 0, len(entry.PreferredMagnets)+len(entry.Magnets))
	for _, mag := range entry.PreferredMagnets {
		k := magnetStorageKey(mag)
		if k != "" && !seen[k] {
			seen[k] = true
			ordered = append(ordered, mag)
		}
	}
	for _, mag := range entry.Magnets {
		k := magnetStorageKey(mag)
		if k != "" && !seen[k] {
			seen[k] = true
			ordered = append(ordered, mag)
		}
	}
	var hints map[string]string
	if len(entry.AudioHints) > 0 {
		hints = make(map[string]string, len(entry.AudioHints))
		for k, v := range entry.AudioHints {
			hints[k] = v
		}
	}
	var extSubs []ProviderSubtitle
	if len(entry.ExternalSubtitles) > 0 {
		extSubs = append([]ProviderSubtitle(nil), entry.ExternalSubtitles...)
	}
	return ordered, hints, extSubs, len(ordered) > 0
}

func (m *episodeStorageManager) retainedMagnets() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	seen := map[string]bool{}
	var out []string
	for _, entry := range m.entries {
		if entry == nil {
			continue
		}
		list := entry.PreferredMagnets
		if len(list) == 0 && len(entry.Magnets) > 0 {
			limit := len(entry.Magnets)
			if limit > 3 {
				limit = 3
			}
			list = entry.Magnets[:limit]
		}
		for _, mag := range list {
			k := magnetStorageKey(mag)
			if k != "" && !seen[k] {
				seen[k] = true
				out = append(out, mag)
			}
		}
	}
	return out
}

func (m *episodeStorageManager) saveSubtitle(episodeKey string, block persistedSubtitleBlock) {
	episodeKey = strings.TrimSpace(episodeKey)
	if episodeKey == "" || strings.TrimSpace(block.VTT) == "" || strings.TrimSpace(block.TrackID) == "" {
		return
	}
	fullDir, _, ok := m.lookup(episodeKey)
	if !ok {
		return
	}
	subsDir := filepath.Join(fullDir, "subtitles")
	_ = os.MkdirAll(subsDir, 0o700)
	keySum := sha1.Sum([]byte(fmt.Sprintf("%s|%.0f|%.0f|%t", stableSubtitleIdentityKey(block), block.Start, block.End, block.Complete)))
	filePath := filepath.Join(subsDir, hex.EncodeToString(keySum[:12])+".json")
	if raw, err := json.Marshal(block); err == nil {
		if os.WriteFile(filePath, raw, 0o600) == nil {
			m.mu.Lock()
			if entry, exists := m.entries[episodeKey]; exists && entry != nil {
				if entries, err := os.ReadDir(subsDir); err == nil {
					entry.SubtitleCount = len(entries)
				}
				m.saveEpisodeGuideLocked(fullDir, entry)
				m.saveIndexLocked()
			}
			m.mu.Unlock()
		}
	}
}

func (m *episodeStorageManager) loadSubtitles(episodeKey string) []persistedSubtitleBlock {
	fullDir, _, ok := m.lookup(episodeKey)
	if !ok {
		return nil
	}
	subsDir := filepath.Join(fullDir, "subtitles")
	entries, err := os.ReadDir(subsDir)
	if err != nil {
		return nil
	}
	blocks := make([]persistedSubtitleBlock, 0, len(entries))
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(subsDir, e.Name()))
		if err != nil {
			continue
		}
		var block persistedSubtitleBlock
		if json.Unmarshal(raw, &block) == nil && block.VTT != "" && block.TrackID != "" {
			blocks = append(blocks, block)
		}
	}
	sort.Slice(blocks, func(i, j int) bool {
		if blocks[i].TrackID != blocks[j].TrackID {
			return blocks[i].TrackID < blocks[j].TrackID
		}
		return blocks[i].Start < blocks[j].Start
	})
	return blocks
}

func (m *episodeStorageManager) hlsWindowDir(episodeKey, quality string, start float64) string {
	fullDir, _, ok := m.lookup(episodeKey)
	if !ok {
		return ""
	}
	q := slugifyFolderSegment(quality, 16)
	winDir := filepath.Join(fullDir, "hls", fmt.Sprintf("%s_%d", q, int(start)))
	_ = os.MkdirAll(winDir, 0o700)
	return winDir
}

func (m *episodeStorageManager) hasLocalHLSWindow(episodeKey, quality string, start float64) (string, bool) {
	fullDir, _, ok := m.lookup(episodeKey)
	if !ok {
		return "", false
	}
	q := slugifyFolderSegment(quality, 16)
	winDir := filepath.Join(fullDir, "hls", fmt.Sprintf("%s_%d", q, int(start)))
	playlist := filepath.Join(winDir, "index.m3u8")
	info, err := os.Stat(playlist)
	if err != nil || info.Size() < 32 {
		return "", false
	}
	entries, err := os.ReadDir(winDir)
	if err != nil {
		return "", false
	}
	for _, e := range entries {
		if !e.IsDir() && (strings.HasSuffix(e.Name(), ".ts") || strings.HasSuffix(e.Name(), ".m4s")) {
			return winDir, true
		}
	}
	return "", false
}

func (m *episodeStorageManager) recordLocalHLSWindow(episodeKey, quality string, start float64, duration float64) {
	fullDir, _, ok := m.lookup(episodeKey)
	if !ok {
		return
	}
	q := slugifyFolderSegment(quality, 16)
	relPath := filepath.Join("hls", fmt.Sprintf("%s_%d", q, int(start)))
	m.mu.Lock()
	defer m.mu.Unlock()
	entry, exists := m.entries[episodeKey]
	if !exists || entry == nil {
		return
	}
	if duration > 0 && entry.Duration <= 0 {
		entry.Duration = duration
	}
	if quality != "" && !containsString(entry.Qualities, quality) {
		entry.Qualities = append(entry.Qualities, quality)
	}
	found := false
	for _, r := range entry.HLSRanges {
		if r.Quality == quality && int(r.Start) == int(start) {
			found = true
			break
		}
	}
	if !found {
		entry.HLSRanges = append(entry.HLSRanges, episodeHLSRange{Quality: quality, Start: start, RelPath: relPath})
	}
	entry.LastAccessedAt = time.Now().UTC()
	m.saveEpisodeGuideLocked(fullDir, entry)
	m.saveIndexLocked()
}

func linkOrCopyHLSDir(srcDir, dstDir string) error {
	if err := os.MkdirAll(dstDir, 0o700); err != nil {
		return err
	}
	entries, err := os.ReadDir(srcDir)
	if err != nil {
		return err
	}
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		if name != "index.m3u8" && !strings.HasSuffix(name, ".ts") && !strings.HasSuffix(name, ".m4s") {
			continue
		}
		if err := linkOrCopyFile(filepath.Join(srcDir, name), filepath.Join(dstDir, name)); err != nil {
			return err
		}
	}
	return nil
}

func (m *episodeStorageManager) saveHLSTrackWindow(episodeKey, kind, variant, sourceKey string, start, duration, delivered float64, bandwidth int64, srcDir string) (string, bool) {
	episodeKey = strings.TrimSpace(episodeKey)
	if episodeKey == "" || kind == "" || variant == "" || sourceKey == "" || srcDir == "" || delivered <= 0 {
		return "", false
	}
	fullDir, _, ok := m.lookup(episodeKey)
	if !ok {
		return "", false
	}
	segments, complete, err := readGeneratedHLS(filepath.Join(srcDir, "index.m3u8"))
	if err != nil || !complete || len(segments) == 0 {
		return "", false
	}
	slot := trackBufferSlot(start)
	if slot < 0 {
		return "", false
	}
	folderName := fmt.Sprintf("%s_%s_%s_%d_d%d",
		slugifyFolderSegment(kind, 12),
		slugifyFolderSegment(variant, 24),
		shortStableID(sourceKey),
		slot,
		int(math.Round(duration)),
	)
	hlsRoot := filepath.Join(fullDir, "hls")
	_ = os.MkdirAll(hlsRoot, 0o700)
	finalDir := filepath.Join(hlsRoot, folderName)
	tmpDir := filepath.Join(hlsRoot, ".tmp-"+folderName+"-"+shortStableID(fmt.Sprintf("%d", time.Now().UnixNano())))
	if err := linkOrCopyHLSDir(srcDir, tmpDir); err != nil {
		_ = os.RemoveAll(tmpDir)
		return "", false
	}
	meta := persistedHLSTrackMeta{
		Kind:              kind,
		Variant:           variant,
		SourceKey:         sourceKey,
		Start:             start,
		Duration:          duration,
		DeliveredDuration: delivered,
		Bandwidth:         bandwidth,
	}
	if raw, err := json.Marshal(meta); err == nil {
		if err := os.WriteFile(filepath.Join(tmpDir, "meta.json"), raw, 0o600); err != nil {
			_ = os.RemoveAll(tmpDir)
			return "", false
		}
	}
	_ = os.RemoveAll(finalDir)
	if err := os.Rename(tmpDir, finalDir); err != nil {
		_ = os.RemoveAll(tmpDir)
		return "", false
	}
	if kind == "video" {
		m.recordLocalHLSWindow(episodeKey, variant, start, 0)
	}
	return finalDir, true
}

func (m *episodeStorageManager) lookupHLSTrackWindow(episodeKey, kind, variant string, allowedSourceKeys []string, start, wantedDuration float64, targetWorkDir string) (*trackBufferEntry, string, bool) {
	episodeKey = strings.TrimSpace(episodeKey)
	if episodeKey == "" || kind == "" || variant == "" || targetWorkDir == "" {
		return nil, "", false
	}
	fullDir, _, ok := m.lookup(episodeKey)
	if !ok {
		return nil, "", false
	}
	hlsRoot := filepath.Join(fullDir, "hls")
	entries, err := os.ReadDir(hlsRoot)
	if err != nil || len(entries) == 0 {
		return nil, "", false
	}
	allowedRank := map[string]int{}
	for idx, key := range allowedSourceKeys {
		if key != "" {
			if _, exists := allowedRank[key]; !exists {
				allowedRank[key] = idx
			}
		}
	}
	prefix := fmt.Sprintf("%s_%s_", slugifyFolderSegment(kind, 12), slugifyFolderSegment(variant, 24))

	type candidate struct {
		dir       string
		meta      persistedHLSTrackMeta
		rank      int
		exactSlot bool
	}
	var best *candidate
	for _, e := range entries {
		if !e.IsDir() || strings.HasPrefix(e.Name(), ".tmp-") || !strings.HasPrefix(e.Name(), prefix) {
			continue
		}
		candDir := filepath.Join(hlsRoot, e.Name())
		rawMeta, err := os.ReadFile(filepath.Join(candDir, "meta.json"))
		if err != nil {
			continue
		}
		var meta persistedHLSTrackMeta
		if json.Unmarshal(rawMeta, &meta) != nil || meta.Kind != kind || meta.Variant != variant || meta.DeliveredDuration <= 0 {
			continue
		}
		rank := 0
		if len(allowedRank) > 0 {
			r, allowed := allowedRank[meta.SourceKey]
			if !allowed {
				continue
			}
			rank = r
		}
		exactStart := math.Abs(meta.Start-start) <= 0.05
		coversStart := meta.Start <= start+0.05 && meta.Start+meta.DeliveredDuration > start+0.5
		if !exactStart && !coversStart {
			continue
		}
		if exactStart && wantedDuration > 0 && meta.Duration > 0 && meta.Duration < wantedDuration-0.5 && meta.DeliveredDuration < wantedDuration-0.5 {
			continue
		}
		if segments, complete, readErr := readGeneratedHLS(filepath.Join(candDir, "index.m3u8")); readErr != nil || !complete || len(segments) == 0 {
			continue
		}
		c := candidate{dir: candDir, meta: meta, rank: rank, exactSlot: exactStart}
		if best == nil ||
			(c.exactSlot && !best.exactSlot) ||
			(c.exactSlot == best.exactSlot && c.rank < best.rank) ||
			(c.exactSlot == best.exactSlot && c.rank == best.rank && c.meta.DeliveredDuration > best.meta.DeliveredDuration) {
			copyC := c
			best = &copyC
		}
	}
	if best == nil {
		return nil, "", false
	}
	if best.exactSlot {
		if err := linkOrCopyHLSDir(best.dir, targetWorkDir); err != nil {
			return nil, "", false
		}
		return &trackBufferEntry{
			Kind:              kind,
			Variant:           variant,
			Start:             best.meta.Start,
			Duration:          best.meta.Duration,
			DeliveredDuration: best.meta.DeliveredDuration,
			Dir:               targetWorkDir,
			Bandwidth:         best.meta.Bandwidth,
			VideoSource:       best.meta.SourceKey,
		}, best.meta.SourceKey, true
	}
	baseEntry := &trackBufferEntry{
		Kind:              kind,
		Variant:           variant,
		Start:             best.meta.Start,
		Duration:          best.meta.Duration,
		DeliveredDuration: best.meta.DeliveredDuration,
		Dir:               best.dir,
		Bandwidth:         best.meta.Bandwidth,
		VideoSource:       best.meta.SourceKey,
	}
	sliced, ok := sliceTrackBufferEntry(baseEntry, start, targetWorkDir)
	if !ok || sliced == nil {
		return nil, "", false
	}
	return sliced, best.meta.SourceKey, true
}

func cleanupLegacyTempWindows() {
	tmpDir := os.TempDir()
	entries, err := os.ReadDir(tmpDir)
	if err != nil {
		return
	}
	removed := 0
	for _, e := range entries {
		if e.IsDir() && strings.HasPrefix(e.Name(), "anirium-window-") {
			if os.RemoveAll(filepath.Join(tmpDir, e.Name())) == nil {
				removed++
			}
		}
	}
	if removed > 0 {
		appendLog(fmt.Sprintf("[EpisodeCache] Cleaned %d legacy anirium-window-* temp directories", removed))
	}
}

func cleanupLegacyOwnedPieceDirs(torrentCacheDir string) {
	if strings.TrimSpace(torrentCacheDir) == "" {
		return
	}
	entries, err := os.ReadDir(torrentCacheDir)
	if err != nil {
		return
	}
	removed := 0
	for _, e := range entries {
		if e.IsDir() && strings.HasPrefix(e.Name(), "owned-pieces-") {
			if os.RemoveAll(filepath.Join(torrentCacheDir, e.Name())) == nil {
				removed++
			}
		}
	}
	if removed > 0 {
		appendLog(fmt.Sprintf("[EpisodeCache] Cleaned %d legacy owned-pieces-* directories", removed))
	}
}
