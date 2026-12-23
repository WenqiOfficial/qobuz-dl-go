package engine

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/WenqiOfficial/qobuz-dl-go/internal/api"
)

// A shared identifier is necessary but does not imply byte-identical masters.
func sameRecording(track, candidate api.TrackMetadata) bool {
	if candidate.ID <= 0 || track.ID == candidate.ID || candidate.Album == nil || strings.TrimSpace(candidate.Album.Title) == "" ||
		track.Album != nil && track.Album.ID != "" && track.Album.ID == candidate.Album.ID ||
		candidate.Streamable != nil && !*candidate.Streamable {
		return false
	}
	if strings.TrimSpace(track.ISRC) == "" || !strings.EqualFold(track.ISRC, candidate.ISRC) ||
		track.Duration <= 0 || track.Duration != candidate.Duration ||
		!strings.EqualFold(track.Title, candidate.Title) || !strings.EqualFold(track.Version, candidate.Version) {
		return false
	}
	if track.Performer.ID > 0 && candidate.Performer.ID > 0 {
		return track.Performer.ID == candidate.Performer.ID
	}
	return track.Performer.Name != "" && strings.EqualFold(track.Performer.Name, candidate.Performer.Name)
}

// Limit optional discovery to one catalogue search and at most two matching
// releases. No media is requested until the listener accepts that release.
func findAlternative(client *api.Client, track api.TrackMetadata, original audioSource) (*audioSource, error) {
	if strings.TrimSpace(track.ISRC) == "" || track.Duration <= 0 || track.Performer.Name == "" || track.Title == "" {
		return nil, nil
	}
	results, err := client.SearchTracks(track.Performer.Name+" "+track.Title, 40)
	if err != nil {
		return nil, err
	}
	checked := 0
	for _, candidate := range results.Tracks.Items {
		if !sameRecording(track, candidate) {
			continue
		}
		if checked == 2 {
			break
		}
		checked++
		info, err := client.GetTrackURL(strconv.Itoa(candidate.ID), original.formatID)
		if errors.Is(err, api.ErrTrackUnavailable) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if sameAudio(original.info, *info) {
			return &audioSource{trackID: candidate.ID, formatID: original.formatID, info: *info, album: candidate.Album.Title}, nil
		}
	}
	return nil, nil
}

func exhausted(err error) *TransferError {
	var failure *TransferError
	if errors.As(err, &failure) && failure.Attempt == transferAttempts && interrupted(failure.Err) {
		return failure
	}
	return nil
}

type confirmTransfer func(TrackStatus, func() bool) bool

// Each approved recovery starts a separate staged file. Keep the listener's
// selected path and metadata, including the original album's disc/track number.
func (e *Engine) downloadFile(ctx context.Context, client *api.Client, track api.TrackMetadata, plan trackPlan, report func(Transfer), confirm confirmTransfer, tag func(string) error) error {
	download := func(src audioSource) error {
		return e.downloadSource(ctx, client, src, plan.path, report, tag)
	}
	original := plan.source
	err := download(original)
	failure := exhausted(err)
	if failure == nil || plan.preview || !strings.EqualFold(original.info.MimeType, "audio/flac") ||
		original.info.BitDepth <= 16 || original.info.SamplingRate <= 0 || track.Streamable != nil && !*track.Streamable {
		return err
	}
	if e.ConfirmAlternative != nil {
		other, lookupErr := findAlternative(client, track, original)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if lookupErr != nil {
			// Discovery is optional, but never continue past an access or rate refusal.
			var status *api.StatusError
			if errors.Is(lookupErr, api.ErrRateLimited) || errors.Is(lookupErr, api.ErrTokenInvalid) ||
				errors.As(lookupErr, &status) && (status.Code == http.StatusUnauthorized || status.Code == http.StatusForbidden) {
				return fmt.Errorf("check alternate release: %w", lookupErr)
			}
		}
		if other != nil && confirm(StatusAlternative, func() bool {
			return e.ConfirmAlternative(Alternative{Title: track.Title, Album: other.album, Quality: other.quality(), Failure: failure})
		}) {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			err = download(*other)
			failure = exhausted(err)
			if failure == nil {
				return err
			}
		}
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if e.ConfirmDowngrade == nil || !confirm(StatusDowngrade, func() bool {
		return e.ConfirmDowngrade(Downgrade{Title: track.Title, From: original.quality(), To: "FLAC 16/44.1", Failure: failure})
	}) {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return err
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	info, err := client.GetTrackURL(strconv.Itoa(track.ID), 6)
	if err != nil {
		return err
	}
	if !strings.EqualFold(info.MimeType, "audio/flac") || info.BitDepth != 16 || info.SamplingRate != 44.1 ||
		info.Sample || needsPreviewConfirmation(track.Duration, info.Duration) || original.info.Duration != info.Duration {
		return ErrMediaChanged
	}
	return download(audioSource{trackID: track.ID, formatID: 6, info: *info})
}
