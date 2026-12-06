package main

import (
	"strings"
	"testing"
)

func TestConvertASSToEnrichedWebVTTPreservesPositioningAndRoles(t *testing.T) {
	ass := `[Script Info]
ScriptType: v4.00+
PlayResX: 1920
PlayResY: 1080

[V4+ Styles]
Format: Name, Fontname, Fontsize, PrimaryColour, Alignment, MarginV
Style: Default,Arial,48,&H00FFFFFF,2,40
Style: Signs,Arial,42,&H00FFFFFF,8,30

[Events]
Format: Layer, Start, End, Style, Name, MarginL, MarginR, MarginV, Effect, Text
Dialogue: 0,0:00:05.00,0:00:09.00,Default,,0,0,0,,Normal bottom dialogue
Dialogue: 1,0:00:05.50,0:00:08.50,Default,,0,0,0,,Overlapping background voice
Dialogue: 0,0:00:10.00,0:00:14.00,Signs,,0,0,0,,{\pos(960,216)}Tokyo Station
Dialogue: 0,0:00:15.00,0:00:18.00,Default,,0,0,0,,{\an8}Top notice
Dialogue: 0,0:00:19.00,0:00:21.00,Signs,,0,0,0,,{\p1}m 0 0 l 100 0 100 100 0 100
`

	vtt, ok := convertASSToEnrichedWebVTT(ass, false)
	if !ok {
		t.Fatal("expected ASS conversion to succeed")
	}
	if strings.Contains(vtt, "m 0 0 l 100") {
		t.Fatalf("vector drawing commands leaked into VTT:\n%s", vtt)
	}
	if !strings.Contains(vtt, "line:20.0% position:50.0%") {
		t.Fatalf("expected \\pos(960,216) to map to line:20.0%% position:50.0%%, got:\n%s", vtt)
	}
	if !strings.Contains(vtt, "<c.complementary>Tokyo Station</c>") {
		t.Fatalf("expected Signs cue to be tagged complementary, got:\n%s", vtt)
	}
	if !strings.Contains(vtt, "<c.complementary>Top notice</c>") {
		t.Fatalf("expected \\an8 cue to be tagged complementary, got:\n%s", vtt)
	}

	cues, err := parseBundleCues(vtt, 0)
	if err != nil {
		t.Fatalf("parseBundleCues failed: %v", err)
	}
	if len(cues) != 4 {
		t.Fatalf("expected 4 cues (vector drawing dropped), got %d: %+v", len(cues), cues)
	}

	// Overlapping secondary cue at 5.5s should have been promoted to top
	if cues[0].Zone != "" && cues[0].Zone != "bottom" {
		t.Fatalf("expected primary dialogue cue at bottom, got %+v", cues[0])
	}
	if cues[1].Zone != "top" || cues[1].Role != "complementary" {
		t.Fatalf("expected overlapping secondary cue promoted to top+complementary, got %+v", cues[1])
	}
	if cues[2].Zone != "pos" || cues[2].Role != "complementary" || cues[2].Pos == nil || *cues[2].Pos != 50.0 {
		t.Fatalf("expected positioned sign cue, got %+v", cues[2])
	}
	if cues[3].Zone != "top" || cues[3].Role != "complementary" {
		t.Fatalf("expected \\an8 cue at top+complementary, got %+v", cues[3])
	}
}
