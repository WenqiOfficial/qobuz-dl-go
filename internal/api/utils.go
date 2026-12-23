package api

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// urlRegex matches various Qobuz URL formats and extracts resource type and ID.
// Supports: www.qobuz.com, open.qobuz.com, play.qobuz.com with optional locale prefix.
var urlRegex = regexp.MustCompile(`(?i)^(?:(?:https?://|//)?(?:www\.|open\.|play\.)?qobuz\.com)?` +
	`(?:/[a-z]{2}-[a-z]{2})?/(album|artist|track|playlist|label)(?:/[^/?#]+)?/(\w+)/?(?:[?#].*)?$`)

// ResourceType represents the type of Qobuz resource (album, track, etc.).
type ResourceType string

// Supported Qobuz resource types.
const (
	TypeAlbum    ResourceType = "album"
	TypeArtist   ResourceType = "artist"
	TypeTrack    ResourceType = "track"
	TypePlaylist ResourceType = "playlist"
	TypeLabel    ResourceType = "label"
)

// DownloadTarget accepts album and track URLs or a positive track ID.
func DownloadTarget(input string) (ResourceType, string, error) {
	input = strings.TrimSpace(input)
	if number, err := strconv.ParseUint(input, 10, 64); err == nil && number > 0 {
		return TypeTrack, input, nil
	}
	kind, id, err := ParseURL(input)
	if err != nil || (kind != TypeTrack && kind != TypeAlbum) {
		return "", "", fmt.Errorf("expected a Qobuz track or album URL or a positive track ID")
	}
	return kind, id, nil
}

// ParseURL extracts the resource type and ID from a Qobuz URL.
// Supports URLs from www.qobuz.com, open.qobuz.com, and play.qobuz.com.
// Returns an error if the URL format is not recognized.
func ParseURL(input string) (ResourceType, string, error) {
	matches := urlRegex.FindStringSubmatch(strings.TrimSpace(input))
	if len(matches) == 3 {
		kind, id := ResourceType(strings.ToLower(matches[1])), matches[2]
		if kind == TypeTrack {
			number, err := strconv.ParseUint(id, 10, 64)
			if err != nil || number == 0 {
				return "", "", fmt.Errorf("invalid Qobuz track ID")
			}
		}
		return kind, id, nil
	}
	return "", "", fmt.Errorf("invalid Qobuz URL format")
}
