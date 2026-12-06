package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestPatternQualityStoreHashesGroupTagsAndRanksByAudioAndPeerQuality(t *testing.T) {
	dir := t.TempDir()
	store := newPatternQualityStore(dir)

	// Record a fast, reliable group that actually delivers PT-BR audio + positioned subs
	store.RecordProbe(
		"remote-aaa111",
		"[FastMultiGroup] Example Anime S01E01 1080p MULTI-AUDIO",
		"work-uuid-1",
		450*time.Millisecond,
		true,
		[]string{"jpn", "por", "eng"},
		[]string{"por", "eng"},
		true,
	)
	// Record a slow/failing group
	store.RecordProbe("remote-bbb222", "[DeadGroup] Example Anime S01E01 1080p MULTI", "work-uuid-1", 25*time.Second, false, nil, nil, false)
	store.RecordProbe("remote-bbb222", "[DeadGroup] Example Anime S01E02 1080p MULTI", "work-uuid-1", 25*time.Second, false, nil, nil, false)

	store.mu.Lock()
	store.saveLocked(true)
	store.mu.Unlock()
	time.Sleep(50 * time.Millisecond)

	// Verify Zero-Piracy / no plaintext group names on disk
	raw, err := os.ReadFile(filepath.Join(dir, "pattern_quality.json"))
	if err == nil {
		content := string(raw)
		if strings.Contains(content, "FastMultiGroup") || strings.Contains(content, "DeadGroup") || strings.Contains(content, "work-uuid-1") {
			t.Fatalf("plaintext group or work key leaked into pattern_quality.json: %s", content)
		}
	}

	mDead := "magnet:?xt=urn:btih:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa&dn=%5BDeadGroup%5D+Example+Anime+S01E03"
	mFast := "magnet:?xt=urn:btih:bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb&dn=%5BFastMultiGroup%5D+Example+Anime+S01E03"
	prov := map[string]magnetProvenance{
		"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa": {AddonIDs: []string{"remote-bbb222"}, Titles: []string{"[DeadGroup] Example Anime S01E03"}},
		"bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb": {AddonIDs: []string{"remote-aaa111"}, Titles: []string{"[FastMultiGroup] Example Anime S01E03"}},
	}

	ranked := store.RankCandidateMagnets([]string{mDead, mFast}, prov, "por", "por", "work-uuid-1")
	if len(ranked) != 2 || ranked[0] != mFast {
		t.Fatalf("expected FastMultiGroup magnet ranked first, got %v", ranked)
	}
}
