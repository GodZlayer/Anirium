package main

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestEpisodeStorageLRUAndSubtitles(t *testing.T) {
	base := t.TempDir()
	mgr := &episodeStorageManager{entries: map[string]*episodeIndexEntry{}}
	mgr.init(base)

	dir1, _ := mgr.ensureEpisodeDir("ep:1", "Quanzhi Gaoshou", "w1", 1, 1, "e1")
	time.Sleep(5 * time.Millisecond)
	mgr.recordMagnets("ep:1", "Quanzhi Gaoshou", "w1", 1, 1, "e1", []string{"magnet:?xt=urn:btih:111"})
	mgr.saveSubtitle("ep:1", persistedSubtitleBlock{TrackID: "sub-1", Language: "por", Start: 0, End: 60, VTT: "WEBVTT\n\n00:00:01.000 --> 00:00:02.000\nOi\n"})

	dir2, _ := mgr.ensureEpisodeDir("ep:2", "Quanzhi Gaoshou", "w1", 1, 2, "e2")
	time.Sleep(5 * time.Millisecond)
	dir3, _ := mgr.ensureEpisodeDir("ep:3", "Returners Magic", "w2", 2, 8, "e3")
	time.Sleep(5 * time.Millisecond)

	if _, entry, ok := mgr.lookup("ep:1"); !ok || len(entry.Magnets) != 1 || entry.SubtitleCount != 1 {
		t.Fatalf("expected ep:1 cached with 1 magnet and 1 sub, got ok=%t entry=%+v", ok, entry)
	}
	if subs := mgr.loadSubtitles("ep:1"); len(subs) != 1 {
		t.Fatalf("expected 1 persisted subtitle for ep:1, got %d", len(subs))
	}

	// 4th episode must evict ep:1 (oldest) and remove its physical folder.
	dir4, _ := mgr.ensureEpisodeDir("ep:4", "Bleach", "w3", 1, 1, "e4")
	if _, err := os.Stat(dir1); !os.IsNotExist(err) {
		t.Fatalf("expected evicted ep:1 dir %s to be removed", dir1)
	}
	for _, kept := range []string{dir2, dir3, dir4} {
		if _, err := os.Stat(filepath.Join(kept, "episode.json")); err != nil {
			t.Fatalf("expected kept episode.json in %s: %v", kept, err)
		}
	}
}

func TestFixedPieceResourceCacheReusesExistingPieces(t *testing.T) {
	root := filepath.Join(t.TempDir(), "pieces")
	completedDir := filepath.Join(root, "completed")
	if err := os.MkdirAll(completedDir, 0o700); err != nil {
		t.Fatal(err)
	}
	pieceFile := filepath.Join(completedDir, "0123456789abcdef0123456789abcdef01234567")
	if err := os.WriteFile(pieceFile, []byte("cached-piece-data"), 0o600); err != nil {
		t.Fatal(err)
	}

	cache, err := newFixedPieceResourceCache(root, 64<<20)
	if err != nil {
		t.Fatalf("newFixedPieceResourceCache failed: %v", err)
	}
	if cache.used != int64(len("cached-piece-data")) {
		t.Fatalf("expected existing piece indexed (used=%d), got %d", len("cached-piece-data"), cache.used)
	}
}

func TestEpisodeStorageLocalHLSWindowHitAndEviction(t *testing.T) {
	base := t.TempDir()
	mgr := &episodeStorageManager{entries: map[string]*episodeIndexEntry{}}
	mgr.init(base)

	mgr.ensureEpisodeDir("ep:hls1", "Returners Magic", "w1", 2, 8, "e1")
	winDir := mgr.hlsWindowDir("ep:hls1", "1080p", 0)
	if winDir == "" {
		t.Fatalf("expected non-empty hlsWindowDir")
	}
	if _, ok := mgr.hasLocalHLSWindow("ep:hls1", "1080p", 0); ok {
		t.Fatalf("expected no local HLS hit before playlist/segments exist")
	}
	_ = os.WriteFile(filepath.Join(winDir, "index.m3u8"), []byte("#EXTM3U\n#EXT-X-TARGETDURATION:4\n#EXTINF:4.0,\nseg0.ts\n"), 0o600)
	_ = os.WriteFile(filepath.Join(winDir, "seg0.ts"), []byte("fake-ts-bytes"), 0o600)

	gotDir, ok := mgr.hasLocalHLSWindow("ep:hls1", "1080p", 0)
	if !ok || gotDir != winDir {
		t.Fatalf("expected local HLS hit at %s, got ok=%t dir=%s", winDir, ok, gotDir)
	}
	mgr.recordLocalHLSWindow("ep:hls1", "1080p", 0, 1440)
	if _, entry, ok := mgr.lookup("ep:hls1"); !ok || len(entry.HLSRanges) != 1 || entry.Duration != 1440 {
		t.Fatalf("expected recorded HLS range and duration, got ok=%t entry=%+v", ok, entry)
	}
}

func TestEpisodeStoragePreferredMagnetsAndAudioHints(t *testing.T) {
	base := t.TempDir()
	mgr := &episodeStorageManager{entries: map[string]*episodeIndexEntry{}}
	mgr.init(base)

	m1 := "magnet:?xt=urn:btih:1111111111111111111111111111111111111111&dn=Ep1A"
	m2 := "magnet:?xt=urn:btih:2222222222222222222222222222222222222222&dn=Ep1B"
	mgr.recordMagnets("mal:61014:s1e9", "Test Anime", "", 1, 9, "", []string{m1, m2})
	mgr.recordAudioHints("mal:61014:s1e9", map[string]string{m2: "jpn"})
	mgr.recordExternalSubtitles("mal:61014:s1e9", []ProviderSubtitle{{Language: "por", Title: "PT-BR", URL: "https://subs.example/ep9.vtt"}})
	mgr.recordPreferredMagnet("mal:61014:s1e9", m2, "Test.Ep09.mkv")

	// Reload from disk to verify persistence across restarts.
	reloaded := &episodeStorageManager{entries: map[string]*episodeIndexEntry{}}
	reloaded.init(base)
	ordered, hints, extSubs, ok := reloaded.orderedMagnetsForEpisode("mal:61014:s1e9")
	if !ok || len(ordered) != 2 {
		t.Fatalf("expected 2 ordered magnets after reload, got ok=%t len=%d", ok, len(ordered))
	}
	if ordered[0] != m2 {
		t.Fatalf("expected preferred magnet %s first, got %s", m2, ordered[0])
	}
	if hints[m2] != "jpn" {
		t.Fatalf("expected audio hint jpn for m2, got %+v", hints)
	}
	if len(extSubs) != 1 || extSubs[0].URL != "https://subs.example/ep9.vtt" {
		t.Fatalf("expected 1 persisted external subtitle, got %+v", extSubs)
	}
}

func TestEpisodeStorageHLSTrackWindowReuse(t *testing.T) {
	base := t.TempDir()
	mgr := &episodeStorageManager{entries: map[string]*episodeIndexEntry{}}
	mgr.init(base)
	mgr.ensureEpisodeDir("mal:61014:s1e9", "Test Anime", "", 1, 9, "")

	srcDir := t.TempDir()
	playlist := "#EXTM3U\n#EXT-X-VERSION:3\n#EXT-X-TARGETDURATION:4\n#EXT-X-MEDIA-SEQUENCE:0\n#EXT-X-PLAYLIST-TYPE:VOD\n#EXTINF:4.000,\nsegment-000000.ts\n#EXT-X-ENDLIST\n"
	if err := os.WriteFile(filepath.Join(srcDir, "index.m3u8"), []byte(playlist), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(srcDir, "segment-000000.ts"), []byte("ts-payload"), 0o600); err != nil {
		t.Fatal(err)
	}

	sourceHash := "2222222222222222222222222222222222222222"
	if savedDir, ok := mgr.saveHLSTrackWindow("mal:61014:s1e9", "video", "1080p", sourceHash, 0, 4, 4, 2500000, srcDir); !ok || savedDir == "" {
		t.Fatalf("expected saveHLSTrackWindow to succeed")
	}

	// Remove original generation work dir and verify persisted HLS still restores into a fresh work dir.
	_ = os.RemoveAll(srcDir)
	workDir := filepath.Join(t.TempDir(), "gen2-work")
	entry, matchedKey, ok := mgr.lookupHLSTrackWindow("mal:61014:s1e9", "video", "1080p", []string{sourceHash}, 0, 4, workDir)
	if !ok || entry == nil || matchedKey != sourceHash {
		t.Fatalf("expected HLS disk cache hit, got ok=%t entry=%+v key=%q", ok, entry, matchedKey)
	}
	if _, err := os.Stat(filepath.Join(workDir, "segment-000000.ts")); err != nil {
		t.Fatalf("expected materialized segment in workDir: %v", err)
	}
}

func TestEpisodeStorageSubtitleHydrationAcrossGenerations(t *testing.T) {
	base := t.TempDir()
	mgr := &episodeStorageManager{entries: map[string]*episodeIndexEntry{}}
	mgr.init(base)
	mgr.ensureEpisodeDir("mal:61014:s1e9", "Test Anime", "", 1, 9, "")

	sourceHash := "2222222222222222222222222222222222222222"
	mgr.saveSubtitle("mal:61014:s1e9", persistedSubtitleBlock{
		TrackID:        "subtitle-1-0-2",
		Language:       "por",
		Title:          "Portuguese (Brazil)",
		Kind:           "embedded",
		SourceHash:     sourceHash,
		StreamIndex:    2,
		HasStreamIndex: true,
		Start:          0,
		End:            60,
		VTT:            "WEBVTT\n\n00:00:02.000 --> 00:00:04.000\nOlá mundo\n",
	})
	mgr.saveSubtitle("mal:61014:s1e9", persistedSubtitleBlock{
		TrackID:     "external-1-0",
		Language:    "por",
		Title:       "External PT-BR",
		Kind:        "external",
		ExternalURL: "https://subs.example/ep9.vtt",
		Start:       0,
		End:         86400,
		Complete:    true,
		VTT:         "WEBVTT\n\n00:00:05.000 --> 00:00:07.000\nLegenda externa\n",
	})

	saved := mgr.loadSubtitles("mal:61014:s1e9")
	if len(saved) != 2 {
		t.Fatalf("expected 2 persisted subtitle blocks, got %d", len(saved))
	}

	cache := newMediaInputCache(t.Context(), func(context.Context, string, int) (string, error) { return "", nil }, func(string) {})
	b := cache.bundle()
	gen2Track := SubtitleTrack{
		ID:          "subtitle-2-0-2",
		Language:    "por",
		Title:       "Portuguese (Brazil)",
		Kind:        "embedded",
		StreamIndex: 2,
		Source:      "magnet:?xt=urn:btih:" + sourceHash,
	}
	b.mu.Lock()
	embState := &bundledSubtitle{ID: gen2Track.ID, Language: gen2Track.Language, Title: gen2Track.Title, Status: "preparing", Embedded: true, track: gen2Track}
	extState := &bundledSubtitle{ID: "external-2-0", Language: "por", Title: "External PT-BR", Status: "preparing", track: SubtitleTrack{ID: "external-2-0", Kind: "external", StreamIndex: -1}}
	okEmb := b.hydratePersistedTrackLocked(embState, saved, "")
	okExt := b.hydratePersistedTrackLocked(extState, saved, "https://subs.example/ep9.vtt")
	b.mu.Unlock()

	if !okEmb || embState.Status != "ready" || len(embState.Parts) != 1 || len(embState.Parts[0].Cues) != 1 {
		t.Fatalf("expected embedded subtitle hydrated for gen2, got ok=%t state=%+v", okEmb, embState)
	}
	if !okExt || !extState.Complete || extState.Status != "ready" {
		t.Fatalf("expected external subtitle hydrated as complete for gen2, got ok=%t state=%+v", okExt, extState)
	}
}

func TestResolveEpisodeCacheKeyConsistency(t *testing.T) {
	if got := resolveEpisodeCacheKey(PlaybackPrepareRequest{MALID: 61014, Season: 1, Episode: 9}); got != "mal:61014:s1e9" {
		t.Fatalf("expected mal:61014:s1e9, got %q", got)
	}
	if got := resolveEpisodeCacheKey(PlaybackPrepareRequest{EpisodeID: "ABC-123", MALID: 61014, Season: 1, Episode: 9}); got != "ep:abc-123" {
		t.Fatalf("expected ep:abc-123, got %q", got)
	}
	if got := resolveEpisodeCacheKey(PlaybackPrepareRequest{Title: "Frieren", Season: 2, Episode: 3}); got != "title:frieren:s2e3" {
		t.Fatalf("expected title:frieren:s2e3, got %q", got)
	}
}
