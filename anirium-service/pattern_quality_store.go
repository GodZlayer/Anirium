package main

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

type AccountTier0Addon struct {
	AddonID string   `json:"addonId"`
	Langs   []string `json:"langs,omitempty"`
	Score   int      `json:"score,omitempty"`
	Samples int      `json:"samples,omitempty"`
}

type AccountPlaybackProfile struct {
	PrimaryAudioLang   string              `json:"primaryAudioLang,omitempty"`
	SecondaryAudioLang string              `json:"secondaryAudioLang,omitempty"`
	PrimarySubLang     string              `json:"primarySubLang,omitempty"`
	SubMode            string              `json:"subMode,omitempty"`
	Quality            string              `json:"quality,omitempty"`
	AutoSkipOp         bool                `json:"autoSkipOp,omitempty"`
	AutoSkipEd         bool                `json:"autoSkipEd,omitempty"`
	AutoNextEpisode    bool                `json:"autoNextEpisode,omitempty"`
	Tier0Addons        []AccountTier0Addon `json:"tier0Addons,omitempty"`
}

type WorkPlaybackProfile struct {
	AudioLang         string   `json:"audioLang,omitempty"`
	FallbackAudioLang string   `json:"fallbackAudioLang,omitempty"`
	SubLang           string   `json:"subLang,omitempty"`
	SubMode           string   `json:"subMode,omitempty"`
	Quality           string   `json:"quality,omitempty"`
	PreferredAddonIDs []string `json:"preferredAddonIds,omitempty"`
}

type magnetProvenance struct {
	AddonIDs   []string
	Titles     []string
	MaxSeeders int
}

type patternStatsEntry struct {
	Samples            int            `json:"samples"`
	ReadyCount         int            `json:"readyCount"`
	TimeoutCount       int            `json:"timeoutCount"`
	AvgTTFMms          int64          `json:"avgTtfmMs,omitempty"`
	AvgTTFBms          int64          `json:"avgTtfbMs,omitempty"`
	AudioCounts        map[string]int `json:"audioCounts,omitempty"`
	SubCounts          map[string]int `json:"subCounts,omitempty"`
	PositionedSubCount int            `json:"positionedSubCount,omitempty"`
	LastSeenUnix       int64          `json:"lastSeenUnix"`
}

type workSequenceAffinity struct {
	LastGroupHMAC string `json:"lastGroupHmac,omitempty"`
	LastAddonID   string `json:"lastAddonId,omitempty"`
	LastSeenUnix  int64  `json:"lastSeenUnix"`
}

type patternQualitySnapshot struct {
	Patterns     map[string]*patternStatsEntry    `json:"patterns,omitempty"`
	WorkAffinity map[string]*workSequenceAffinity `json:"workAffinity,omitempty"`
}

type patternQualityStore struct {
	mu           sync.RWMutex
	path         string
	salt         []byte
	patterns     map[string]*patternStatsEntry
	workAffinity map[string]*workSequenceAffinity
	dirty        bool
	lastSave     time.Time
}

var (
	leadingGroupBracketRe = regexp.MustCompile(`^\s*\[([^\[\]]{2,36})\]`)
	trailingGroupDashRe   = regexp.MustCompile(`-([A-Za-z0-9][A-Za-z0-9._]{1,24})(?:\.[a-z0-9]{2,4})?$`)
)

func newPatternQualityStore(cacheDir string) *patternQualityStore {
	s := &patternQualityStore{
		patterns:     map[string]*patternStatsEntry{},
		workAffinity: map[string]*workSequenceAffinity{},
	}
	if strings.TrimSpace(cacheDir) != "" {
		s.path = filepath.Join(cacheDir, "pattern_quality.json")
		s.salt = loadOrCreateLocalSalt(filepath.Join(cacheDir, "pattern_salt.bin"))
		s.load()
	} else {
		s.salt = make([]byte, 32)
		_, _ = rand.Read(s.salt)
	}
	return s
}

func loadOrCreateLocalSalt(saltPath string) []byte {
	if raw, err := os.ReadFile(saltPath); err == nil && len(raw) == 32 {
		return raw
	}
	salt := make([]byte, 32)
	_, _ = rand.Read(salt)
	_ = os.MkdirAll(filepath.Dir(saltPath), 0o700)
	_ = os.WriteFile(saltPath, salt, 0o600)
	return salt
}

var globalPatternQuality = func() *patternQualityStore {
	dir, err := os.UserCacheDir()
	if err != nil || dir == "" {
		return newPatternQualityStore("")
	}
	return newPatternQualityStore(filepath.Join(dir, "Anirium", "cache"))
}()

func (s *patternQualityStore) load() {
	if s.path == "" {
		return
	}
	raw, err := os.ReadFile(s.path)
	if err != nil {
		return
	}
	var snap patternQualitySnapshot
	if json.Unmarshal(raw, &snap) != nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if snap.Patterns != nil {
		s.patterns = snap.Patterns
	}
	if snap.WorkAffinity != nil {
		s.workAffinity = snap.WorkAffinity
	}
}

func (s *patternQualityStore) saveLocked(force bool) {
	if s.path == "" || (!force && (!s.dirty || time.Since(s.lastSave) < 5*time.Second)) {
		return
	}
	s.dirty = false
	s.lastSave = time.Now()
	snap := patternQualitySnapshot{
		Patterns:     s.patterns,
		WorkAffinity: s.workAffinity,
	}
	data, err := json.Marshal(snap)
	if err != nil {
		return
	}
	go func(target string, payload []byte) {
		_ = os.MkdirAll(filepath.Dir(target), 0o700)
		tmp := target + ".tmp"
		if os.WriteFile(tmp, payload, 0o600) == nil {
			_ = os.Rename(tmp, target)
		}
	}(s.path, data)
}

func (s *patternQualityStore) hmacToken(raw string) string {
	norm := strings.ToLower(strings.TrimSpace(raw))
	if norm == "" {
		return ""
	}
	mac := hmac.New(sha256.New, s.salt)
	_, _ = mac.Write([]byte(norm))
	return hex.EncodeToString(mac.Sum(nil)[:16])
}

func extractReleaseGroupToken(titleOrDN string) string {
	t := strings.TrimSpace(titleOrDN)
	if t == "" {
		return ""
	}
	if m := leadingGroupBracketRe.FindStringSubmatch(t); len(m) == 2 {
		return strings.ToLower(strings.TrimSpace(m[1]))
	}
	if m := trailingGroupDashRe.FindStringSubmatch(t); len(m) == 2 {
		return strings.ToLower(strings.TrimSpace(m[1]))
	}
	return ""
}

func magnetTitleForPattern(magnet string, prov magnetProvenance) string {
	if len(prov.Titles) > 0 && strings.TrimSpace(prov.Titles[0]) != "" {
		return prov.Titles[0]
	}
	if u, err := url.Parse(magnet); err == nil {
		if dn := strings.TrimSpace(u.Query().Get("dn")); dn != "" {
			return dn
		}
	}
	return ""
}

func (s *patternQualityStore) RecordProbe(addonID, rawTitle, workKey string, ttfm time.Duration, ready bool, audios, subs []string, hasPositionedSubs bool) {
	group := extractReleaseGroupToken(rawTitle)
	groupHMAC := s.hmacToken(group)
	key := addonID + "|" + groupHMAC
	if key == "|" {
		return
	}
	nowUnix := time.Now().Unix()
	ms := ttfm.Milliseconds()
	if ms < 1 {
		ms = 1
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	e, ok := s.patterns[key]
	if !ok {
		e = &patternStatsEntry{
			AudioCounts: map[string]int{},
			SubCounts:   map[string]int{},
		}
		s.patterns[key] = e
	}
	e.Samples++
	e.LastSeenUnix = nowUnix
	if ready {
		e.ReadyCount++
		if e.AvgTTFMms == 0 {
			e.AvgTTFMms = ms
		} else {
			e.AvgTTFMms = (e.AvgTTFMms*2 + ms) / 3
		}
		for _, a := range audios {
			c := canonicalLanguage(a)
			if c != "" && c != "und" {
				e.AudioCounts[c]++
			}
		}
		for _, sub := range subs {
			c := canonicalLanguage(sub)
			if c != "" && c != "und" {
				e.SubCounts[c]++
			}
		}
		if hasPositionedSubs {
			e.PositionedSubCount++
		}
		if workKey != "" && (groupHMAC != "" || addonID != "") {
			wk := s.hmacToken(workKey)
			s.workAffinity[wk] = &workSequenceAffinity{
				LastGroupHMAC: groupHMAC,
				LastAddonID:   addonID,
				LastSeenUnix:  nowUnix,
			}
		}
	} else {
		e.TimeoutCount++
	}
	s.dirty = true
	s.saveLocked(false)
}

func (s *patternQualityStore) scoreCandidateLocked(magnet string, prov magnetProvenance, targetAudio, targetSub, workKey string) float64 {
	title := magnetTitleForPattern(magnet, prov)
	groupHMAC := s.hmacToken(extractReleaseGroupToken(title))
	targetAudio = canonicalLanguage(targetAudio)
	targetSub = canonicalLanguage(targetSub)

	var score float64
	if workKey != "" {
		if aff := s.workAffinity[s.hmacToken(workKey)]; aff != nil {
			if groupHMAC != "" && aff.LastGroupHMAC == groupHMAC {
				score += 45.0
			}
			for _, aid := range prov.AddonIDs {
				if aid != "" && aid == aff.LastAddonID {
					score += 20.0
					break
				}
			}
		}
	}

	addonCandidates := prov.AddonIDs
	if len(addonCandidates) == 0 {
		addonCandidates = []string{""}
	}
	bestPattern := 0.0
	for _, aid := range addonCandidates {
		e := s.patterns[aid+"|"+groupHMAC]
		if e == nil || e.Samples == 0 {
			continue
		}
		readyRate := float64(e.ReadyCount) / float64(e.Samples)
		peerPts := readyRate * 30.0
		if e.AvgTTFMms > 0 && e.AvgTTFMms <= 1500 {
			peerPts += 15.0
		} else if e.AvgTTFMms > 0 && e.AvgTTFMms <= 4000 {
			peerPts += 8.0
		}
		if e.TimeoutCount >= 2 && readyRate < 0.3 {
			peerPts -= 35.0
		}
		audioPts := 0.0
		if targetAudio != "" && e.ReadyCount > 0 {
			prob := float64(e.AudioCounts[targetAudio]) / float64(e.ReadyCount)
			audioPts = prob * 50.0
		}
		subPts := 0.0
		if targetSub != "" && e.ReadyCount > 0 {
			prob := float64(e.SubCounts[targetSub]) / float64(e.ReadyCount)
			subPts = prob * 15.0
		}
		if e.PositionedSubCount > 0 {
			subPts += 5.0
		}
		total := peerPts + audioPts + subPts
		if total > bestPattern {
			bestPattern = total
		}
	}
	score += bestPattern
	if prov.MaxSeeders >= 20 {
		score += 6.0
	} else if prov.MaxSeeders >= 5 {
		score += 3.0
	}
	return score
}

// RankCandidateMagnets combines user habits (targetAudio/targetSub/workKey) with
// absorbed magnet tag/peer quality statistics without discarding any candidate.
func (s *patternQualityStore) RankCandidateMagnets(magnets []string, provMap map[string]magnetProvenance, targetAudio, targetSub, workKey string) []string {
	if len(magnets) <= 1 {
		return append([]string(nil), magnets...)
	}
	type scored struct {
		magnet string
		score  float64
		orig   int
	}
	s.mu.RLock()
	items := make([]scored, len(magnets))
	for i, m := range magnets {
		hash, _ := normalizedMagnetHash(m)
		items[i] = scored{
			magnet: m,
			score:  s.scoreCandidateLocked(m, provMap[hash], targetAudio, targetSub, workKey),
			orig:   i,
		}
	}
	s.mu.RUnlock()

	sort.SliceStable(items, func(i, j int) bool {
		if items[i].score != items[j].score {
			return items[i].score > items[j].score
		}
		return items[i].orig < items[j].orig
	})
	out := make([]string, len(items))
	for i, it := range items {
		out[i] = it.magnet
	}
	return out
}
