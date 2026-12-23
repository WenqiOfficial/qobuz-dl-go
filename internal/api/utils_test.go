package api

import "testing"

func TestParseURLUsesCompletePath(t *testing.T) {
	for _, test := range []struct {
		input string
		kind  ResourceType
		id    string
	}{
		{"https://www.qobuz.com/fr-fr/album/café-夜曲/abc123?ref=test", TypeAlbum, "abc123"},
		{"https://open.qobuz.com/track/name%20with%20spaces/42/", TypeTrack, "42"},
		{"https://play.qobuz.com/album/123#tracks", TypeAlbum, "123"},
		{"/track/123", TypeTrack, "123"},
		{"https://example.test/album/123", "", ""},
		{"https://play.qobuz.com/track/0", "", ""},
		{"https://play.qobuz.com/track/123abc", "", ""},
		{"https://play.qobuz.com/album/invalid-slug/", "", ""},
	} {
		got, id, err := ParseURL(test.input)
		if got != test.kind || id != test.id || (err != nil) != (test.id == "") {
			t.Errorf("ParseURL(%q) = %q, %q, %v", test.input, got, id, err)
		}
	}
}
