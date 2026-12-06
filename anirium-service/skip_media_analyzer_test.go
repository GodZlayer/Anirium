package main

import (
	"context"
	"math"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestAudioSpectralLandmarksMatchRecurringTheme(t *testing.T) {
	const sr = 11025.0
	// Synthesize a 4-second distinct musical motif
	motif := make([]float64, int(sr*4))
	for i := range motif {
		sec := float64(i) / sr
		f1 := 440.0
		f2 := 880.0
		if sec > 2.0 {
			f1 = 587.33
			f2 = 1174.66
		}
		motif[i] = 0.5*math.Sin(2*math.Pi*f1*sec) + 0.4*math.Sin(2*math.Pi*f2*sec)
	}
	// Embed motif at +2.0s inside a 8-second episode buffer
	episode := make([]float64, int(sr*8))
	copy(episode[int(sr*2):], motif)

	tplLM := extractSpectralLandmarks(motif)
	epLM := extractSpectralLandmarks(episode)
	if len(tplLM) == 0 || len(epLM) == 0 {
		t.Fatalf("expected non-empty landmarks, got tpl=%d ep=%d", len(tplLM), len(epLM))
	}
	offsetFrames, ratio := matchAudioLandmarks(epLM, tplLM)
	if ratio < 0.70 {
		t.Fatalf("expected high landmark match ratio, got %.2f (offset=%d)", ratio, offsetFrames)
	}
	expectedFrames := int(math.Round((sr * 2.0) / 512.0))
	if offsetFrames < expectedFrames-2 || offsetFrames > expectedFrames+2 {
		t.Fatalf("expected offset near %d frames, got %d", expectedFrames, offsetFrames)
	}
}

func TestRefineSkipIntervalTrimsLeadInAndDetectsActiveScene(t *testing.T) {
	base := SkipInterval{Start: 1200, End: 1290, Source: "spectral"}
	template := make([]visualFrameSig, 20)
	currentLeadIn := make([]visualFrameSig, 20)
	currentStoryED := make([]visualFrameSig, 20)

	for i := 0; i < 20; i++ {
		ts := 1200.0 + float64(i)*0.5
		template[i] = visualFrameSig{TimeSec: ts, DHash: 0x0F0F0F0F0F0F0F0F, DarkFrac: 0.2}
		if i < 6 {
			// First 3 seconds: completely different story scene over ED music
			currentLeadIn[i] = visualFrameSig{TimeSec: ts, DHash: 0xF0F0F0F0F0F0F0F0, DarkFrac: 0.1}
		} else {
			// Remaining frames match recurring ED animation
			currentLeadIn[i] = visualFrameSig{TimeSec: ts, DHash: 0x0F0F0F0F0F0F0F0F, DarkFrac: 0.2}
		}
		// Episodic story ED: visuals diverge for the entire song
		currentStoryED[i] = visualFrameSig{TimeSec: ts, DHash: 0xF0F0F0F0F0F0F0F0, DarkFrac: 0.1}
	}

	trimmed := refineSkipIntervalWithScreenshots(base, currentLeadIn, template)
	if trimmed.SceneActive {
		t.Fatalf("expected trimmed ED not to be flagged SceneActive: %+v", trimmed)
	}
	if trimmed.Start != 1203.0 {
		t.Fatalf("expected lead-in trimmed from 1200 to 1203.0, got %.1f", trimmed.Start)
	}

	story := refineSkipIntervalWithScreenshots(base, currentStoryED, template)
	if !story.SceneActive {
		t.Fatalf("expected full story ED to set SceneActive=true: %+v", story)
	}
}

func TestFetchAniSkipRejectsEpisodeLengthMismatch(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"found": true,
			"results": [
				{"interval": {"startTime": 80.0, "endTime": 170.0}, "skipType": "op", "episodeLength": 1440.0}
			]
		}`))
	}))
	defer srv.Close()

	prevURL, prevClient := aniSkipBaseURL, aniSkipClient
	aniSkipBaseURL, aniSkipClient = srv.URL, srv.Client()
	defer func() { aniSkipBaseURL, aniSkipClient = prevURL, prevClient }()

	// Actual video is 1425s (15s shorter than AniSkip's 1440s) -> must reject
	if got := fetchAniSkipTimesWithDuration(context.Background(), 12345, 1, 1425.0); got != nil {
		t.Fatalf("expected mismatched episodeLength to be rejected, got %+v", got)
	}
	// Matching duration (1439s) -> must accept
	if got := fetchAniSkipTimesWithDuration(context.Background(), 12345, 1, 1439.0); got == nil || got.OP == nil {
		t.Fatalf("expected matching episodeLength to be accepted, got %+v", got)
	}
}
