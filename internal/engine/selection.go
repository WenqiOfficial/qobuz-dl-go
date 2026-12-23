package engine

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/WenqiOfficial/qobuz-dl-go/internal/api"
)

// Reserve names for the entire listing before filtering. Different selections
// of a multi-disc album must agree on filenames even when disc numbers reset.
func albumTasks(album *api.AlbumMetadata, positions []int) ([]trackTask, error) {
	tracks := album.Tracks.Items
	chosen := make([]bool, len(tracks))
	if positions != nil && len(positions) == 0 {
		return nil, errors.New("no tracks selected")
	}
	for _, n := range positions {
		if n < 1 || n > len(tracks) {
			return nil, fmt.Errorf("track position %d outside 1-%d", n, len(tracks))
		}
		if chosen[n-1] {
			return nil, fmt.Errorf("duplicate track position %d", n)
		}
		chosen[n-1] = true
	}
	used := make(map[string]bool, len(tracks))
	var tasks []trackTask
	for i, track := range tracks {
		name := sanitizeFilename(fmt.Sprintf("%02d. %s", track.TrackNumber, track.Title))
		if used[strings.ToLower(name)] {
			name += fmt.Sprintf(" [%d]", track.ID)
			if used[strings.ToLower(name)] {
				name = fmt.Sprintf("%d - %s", i+1, name)
			}
		}
		used[strings.ToLower(name)] = true
		if positions == nil || chosen[i] {
			tasks = append(tasks, trackTask{Track: track, FileName: name, Index: i + 1})
		}
	}
	return tasks, nil
}

type trackPlan struct {
	status  TrackStatus
	path    string
	preview bool
	source  audioSource
}

// The API's sample flag takes precedence over the duration heuristic. Never
// publish an approved excerpt under the filename reserved for a full track.
func resolveTrack(client *api.Client, track api.TrackMetadata, quality int, base string, ask func(string) bool) (trackPlan, error) {
	if existingTrack(base + ".flac") {
		return trackPlan{status: StatusExisting, path: base + ".flac"}, nil
	}
	// Legacy MP3s may be unmarked samples. Don't let them hide a restriction
	// or a full lossless version when retrying an older album.
	if quality == 5 && (track.Streamable == nil || *track.Streamable) && existingTrack(base+".mp3") {
		return trackPlan{status: StatusExisting, path: base + ".mp3"}, nil
	}
	info, formatID, err := client.GetTrackURLWithFallback(strconv.Itoa(track.ID), quality)
	if errors.Is(err, api.ErrTrackUnavailable) {
		return trackPlan{status: StatusRestricted}, nil
	}
	if err != nil {
		return trackPlan{}, err
	}
	preview := info.Sample || needsPreviewConfirmation(track.Duration, info.Duration)
	if preview {
		base += " [Preview]"
	}
	path := base + getFileExtensionFromMimeType(info.MimeType)
	if f, err := os.Lstat(path); err == nil {
		if !f.Mode().IsRegular() || f.Size() == 0 {
			return trackPlan{}, fmt.Errorf("%s is empty or not a regular file: %w", filepath.Base(path), os.ErrExist)
		}
		status := StatusExisting
		if preview {
			status = StatusPreviewSaved
		}
		return trackPlan{status: status, path: path}, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return trackPlan{}, err
	}
	if preview {
		title := track.Title
		if info.Duration > 0 {
			title += fmt.Sprintf(" · %d:%02d", info.Duration/60, info.Duration%60)
		}
		if ask == nil || !ask(title) {
			return trackPlan{status: StatusPreviewSkipped}, nil
		}
	}
	return trackPlan{status: StatusDownloading, source: audioSource{trackID: track.ID, formatID: formatID, info: *info}, path: path, preview: preview}, nil
}
