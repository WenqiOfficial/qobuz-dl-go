package engine

import "testing"

func TestIsLikelyPreviewTrack(t *testing.T) {
	tests := []struct {
		name     string
		duration int
		preview  bool
	}{
		{name: "thirty seconds", duration: 30, preview: true},
		{name: "boundary", duration: 45, preview: true},
		{name: "zero duration", duration: 0, preview: false},
		{name: "full track", duration: 120, preview: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := isLikelyPreviewTrack(tt.duration); got != tt.preview {
				t.Fatalf("isLikelyPreviewTrack(%d) = %v, want %v", tt.duration, got, tt.preview)
			}
		})
	}
}

func TestNeedsPreviewConfirmation(t *testing.T) {
	for _, test := range []struct {
		catalog, audio int
		confirm        bool
	}{
		{180, 30, true},
		{30, 30, false},
		{32, 30, false},
		{0, 30, true},
		{30, 0, true},
		{30, 180, false},
		{180, 0, false},
		{0, 0, false},
	} {
		if got := needsPreviewConfirmation(test.catalog, test.audio); got != test.confirm {
			t.Errorf("catalog %d, audio %d: got %t, want %t", test.catalog, test.audio, got, test.confirm)
		}
	}
}
