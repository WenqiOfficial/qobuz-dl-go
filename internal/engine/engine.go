// Package engine provides the core download and processing functionality.
// It orchestrates API calls, file downloads, and metadata tagging.
package engine

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	_ "image/png" // Support PNG decoding
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"golang.org/x/image/draw"

	"github.com/WenqiOfficial/qobuz-dl-go/internal/api"
)

type Progress struct {
	Transfer   Transfer
	Title      string
	Percent    int
	Total      int
	Completed  int
	Failed     int
	Skipped    int
	Restricted int
	Previews   int
	Tracks     []TrackProgress
}

var ErrPreviewSkipped = errors.New("preview skipped")

// Engine is the core download engine that coordinates API calls,
// file downloads, and metadata tagging operations.
type Engine struct {
	OnProgress         func(Progress)
	ConfirmPreview     func(string) bool
	ConfirmDowngrade   func(Downgrade) bool
	ConfirmAlternative func(Alternative) bool
	Client             *api.Client
	Tagger             *Tagger
	Concurrency        int // Number of concurrent downloads (default: 3)
}

// New creates a new Engine instance with the given API client.
func New(client *api.Client) *Engine {
	return &Engine{
		Client:      client,
		Tagger:      NewTagger(),
		Concurrency: 3, // Default concurrency
	}
}

// SetConcurrency sets the number of concurrent download threads.
func (e *Engine) SetConcurrency(n int) {
	if n < 1 {
		n = 1
	}
	if n > 10 {
		n = 10 // Cap at 10 to avoid API rate limiting
	}
	e.Concurrency = n
}

// ProgressCallback is invoked during download with current bytes and total size.
type ProgressCallback func(current, total int64)

// illegalCharsRegex matches characters that are not allowed in file/folder names.
var illegalCharsRegex = regexp.MustCompile(`[<>:"/\\|?*\x00-\x1f]`)

// sanitizeFilename removes or replaces characters that are illegal in file names.
func sanitizeFilename(name string) string {
	name = illegalCharsRegex.ReplaceAllString(name, "_")
	name = strings.TrimSpace(name)
	// Limit length to avoid path issues (Windows max path component is 255)
	if len(name) > 200 {
		name = name[:200]
		for !utf8.ValidString(name) {
			name = name[:len(name)-1]
		}
	}
	return name
}

// getFileExtensionFromMimeType returns the appropriate file extension based on MIME type.
// This uses the actual format returned by the server, which is more accurate than the requested quality.
func getFileExtensionFromMimeType(mimeType string) string {
	mediaType, _, _ := strings.Cut(mimeType, ";")
	switch strings.ToLower(strings.TrimSpace(mediaType)) {
	case "audio/mpeg", "audio/mp3":
		return ".mp3"
	case "audio/flac":
		return ".flac"
	default:
		// Default to flac for unknown types
		return ".flac"
	}
}

func existingTrack(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular() && info.Size() > 0
}

type trackTask struct {
	Track    api.TrackMetadata
	FileName string
	Index    int
}

type TrackStatus int

const (
	StatusQueued TrackStatus = iota
	StatusDownloading
	StatusConfirming
	StatusDowngrade
	StatusAlternative
	StatusComplete
	StatusFailed
	StatusExisting
	StatusRestricted
	StatusPreviewSkipped
	StatusPreviewSaved
	StatusInterrupted
)

// TrackProgress is a snapshot, in album order, of a selected track.
type TrackProgress struct {
	Transfer Transfer
	Index    int
	FileName string
	Status   TrackStatus
	Progress int
	Err      error
}

// displayConfig holds display configuration for cross-platform compatibility.
type displayConfig struct {
	Width        int  // Display width
	UseANSI      bool // Whether ANSI escape codes are supported
	MaxSongLines int  // Maximum song lines to display (0 = all)
}

// getDisplayConfig returns display configuration based on platform.
func getDisplayConfig() displayConfig {
	cfg := displayConfig{
		Width:        70,
		UseANSI:      true,
		MaxSongLines: 0,
	}

	// Windows cmd.exe before Windows 10 may not support ANSI
	// Most modern terminals support ANSI, so we default to true
	// Users can set NO_COLOR or TERM=dumb to disable
	if os.Getenv("NO_COLOR") != "" || os.Getenv("TERM") == "dumb" {
		cfg.UseANSI = false
	}

	return cfg
}

// runeWidth returns the display width of a rune (CJK = 2, others = 1).
func runeWidth(r rune) int {
	// CJK characters and fullwidth forms take 2 columns
	if r >= 0x1100 && r <= 0x115F || // Hangul Jamo
		r >= 0x2E80 && r <= 0x9FFF || // CJK ranges (including radicals, ideographs)
		r >= 0xA960 && r <= 0xA97F || // Hangul Jamo Extended-A
		r >= 0xAC00 && r <= 0xD7FF || // Hangul Syllables + Jamo Extended-B
		r >= 0xF900 && r <= 0xFAFF || // CJK Compatibility Ideographs
		r >= 0xFE10 && r <= 0xFE1F || // Vertical Forms
		r >= 0xFE30 && r <= 0xFE6F || // CJK Compatibility Forms
		r >= 0xFF00 && r <= 0xFF60 || // Fullwidth ASCII
		r >= 0xFFE0 && r <= 0xFFE6 || // Fullwidth symbols
		r >= 0x20000 && r <= 0x2FFFF || // CJK Extension B-F
		r >= 0x30000 && r <= 0x3FFFF { // CJK Extension G+
		return 2
	}
	// Control characters and zero-width
	if r < 0x20 || r == 0x7F || // Control chars
		r >= 0x200B && r <= 0x200F || // Zero-width chars
		r >= 0x2028 && r <= 0x202E || // Line/paragraph separators
		r >= 0xFE00 && r <= 0xFE0F || // Variation Selectors
		r == 0xFEFF { // BOM
		return 0
	}
	return 1
}

// stringDisplayWidth calculates the display width of a string.
func stringDisplayWidth(s string) int {
	width := 0
	for _, r := range s {
		width += runeWidth(r)
	}
	return width
}

// padRight pads a string to a fixed display width using spaces.
// Handles CJK and other wide characters correctly.
func padRight(s string, targetWidth int) string {
	currentWidth := stringDisplayWidth(s)
	if currentWidth >= targetWidth {
		return truncateToWidth(s, targetWidth)
	}
	// Fill remaining space with spaces
	return s + strings.Repeat(" ", targetWidth-currentWidth)
}

// padLeft pads a string to a fixed display width with leading spaces.
func padLeft(s string, targetWidth int) string {
	currentWidth := stringDisplayWidth(s)
	if currentWidth >= targetWidth {
		return truncateToWidth(s, targetWidth)
	}
	return strings.Repeat(" ", targetWidth-currentWidth) + s
}

// truncateToWidth truncates a string to fit within a display width.
// Adds "..." suffix if truncation occurs.
func truncateToWidth(s string, maxWidth int) string {
	if maxWidth <= 0 {
		return ""
	}
	if maxWidth <= 3 {
		return strings.Repeat(".", maxWidth)
	}

	currentWidth := stringDisplayWidth(s)
	if currentWidth <= maxWidth {
		return s
	}

	// Need to truncate
	targetWidth := maxWidth - 3 // Reserve space for "..."
	width := 0
	var result []rune

	for _, r := range s {
		w := runeWidth(r)
		if width+w > targetWidth {
			break
		}
		result = append(result, r)
		width += w
	}

	return string(result) + "..."
}

// printBox prints a nicely formatted box with proper alignment.
func printBox(lines []string, width int) {
	border := strings.Repeat("═", width-2)
	fmt.Printf("╔%s╗\n", border)
	for _, line := range lines {
		fmt.Printf("║ %s ║\n", padRight(line, width-4))
	}
	fmt.Printf("╚%s╝\n", border)
}

// makeProgressBar creates a text progress bar.
func makeProgressBar(percent int, width int) string {
	if percent < 0 {
		percent = 0
	}
	if percent > 100 {
		percent = 100
	}
	filled := width * percent / 100
	empty := width - filled
	return "[" + strings.Repeat("#", filled) + strings.Repeat("-", empty) + "]"
}

func isLikelyPreviewTrack(duration int) bool {
	return duration > 0 && duration <= 45
}

// displayState manages the terminal display state.
type displayState struct {
	buffer    bytes.Buffer
	mu        sync.Mutex
	config    displayConfig
	lastLines int // Number of lines in last render
}

// newDisplayState creates a new display state.
func newDisplayState() *displayState {
	return &displayState{
		config:    getDisplayConfig(),
		lastLines: 0,
	}
}

func (d *displayState) clearLocked() {
	d.buffer.Reset()

	// Move cursor up and clear previous lines if ANSI supported
	if d.config.UseANSI && d.lastLines > 0 {
		// Move up N lines and clear each
		for i := 0; i < d.lastLines; i++ {
			d.buffer.WriteString("\033[A")  // Move up
			d.buffer.WriteString("\033[2K") // Clear line
		}
	}
	d.lastLines = 0
}

// clearAndRender clears previous output and renders new content.
func (d *displayState) clearAndRender(content string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.clearLocked()
	d.buffer.WriteString(content)

	// Count new lines for next clear
	d.lastLines = strings.Count(content, "\n")

	// Output buffer atomically
	fmt.Print(d.buffer.String())
}

// renderFinal renders final output without cursor manipulation.
func (d *displayState) renderFinal(content string) {
	d.mu.Lock()
	defer d.mu.Unlock()

	d.clearLocked()
	fmt.Print(d.buffer.String(), content)
}

func (d *displayState) confirm(ctx context.Context, ask func() bool) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	if ctx.Err() != nil || ask == nil {
		return false
	}
	d.clearLocked()
	if d.buffer.Len() > 0 {
		fmt.Print(d.buffer.String())
	}
	return ask()
}

// buildThreadLine builds a single thread status line with fixed width.
func buildThreadLine(workerID int, songName string, progress int, isWorking bool, width int) string {
	// Layout: "  Thread N: " (fixed 12) + songName (variable) + " " + bar (12) + " " + percent (4)
	// Example: "  Thread 1: Song Name Here      [####----] 100%"

	// Fixed widths
	const prefixFmt = "  Thread %d: "
	prefix := fmt.Sprintf(prefixFmt, workerID+1)
	prefixWidth := len(prefix) // ASCII only

	if !isWorking {
		// Idle state: fill rest with spaces for consistent width
		idleText := "Idle"
		remaining := width - prefixWidth - len(idleText)
		if remaining < 0 {
			remaining = 0
		}
		return prefix + idleText + strings.Repeat(" ", remaining)
	}

	// Working state layout
	const barWidth = 12    // [##########]
	const percentWidth = 5 // " 100%"
	const spacing = 2      // spaces between elements
	songWidth := width - prefixWidth - barWidth - percentWidth - spacing

	if songWidth < 8 {
		songWidth = 8
	}

	// Build components with exact widths
	songPadded := padRight(songName, songWidth)
	bar := makeProgressBar(progress, barWidth)
	percentStr := fmt.Sprintf("%4d%%", progress) // Right-aligned percentage

	return prefix + songPadded + " " + bar + percentStr
}

// buildSongLine builds a single song status line with fixed width.
func buildSongLine(songName string, status TrackStatus, progress int, width int) string {
	// Layout: "  " + songName (variable) + "  " + status (fixed 10)
	// Example: "  01. Song Name Here              v Complete"

	const statusWidth = 10 // "v Complete" or "x Failed  " etc.
	const margins = 4      // "  " prefix + "  " separator
	songWidth := width - margins - statusWidth

	if songWidth < 10 {
		songWidth = 10
	}

	songPadded := padRight(songName, songWidth)

	var statusStr string
	switch status {
	case StatusQueued:
		statusStr = "o Queued  "
	case StatusDownloading:
		statusStr = fmt.Sprintf("> %3d%%    ", progress)
	case StatusConfirming:
		statusStr = "? Preview "
	case StatusAlternative:
		statusStr = "? Edition "
	case StatusDowngrade:
		statusStr = "? Quality "
	case StatusComplete:
		statusStr = "v Complete"
	case StatusFailed:
		statusStr = "x Failed  "
	case StatusExisting:
		statusStr = "- Existing"
	case StatusRestricted:
		statusStr = "- No access"
	case StatusPreviewSkipped:
		statusStr = "- Sample  "
	case StatusPreviewSaved:
		statusStr = "v Preview "
	case StatusInterrupted:
		statusStr = "- Stopped "
	default:
		statusStr = "  Unknown "
	}

	return "  " + songPadded + "  " + statusStr
}

// buildDisplayContent builds the entire display content as a string.
func buildDisplayContent(
	numWorkers int,
	threadTasks []int,
	threadProgress []int,
	tasks []trackTask,
	trackStates []TrackProgress,
	width int,
) string {
	var buf bytes.Buffer

	separator := strings.Repeat("-", width)

	// Thread Status Section
	buf.WriteString(separator + "\n")
	buf.WriteString("  THREAD STATUS\n")
	buf.WriteString(separator + "\n")

	for i := range numWorkers {
		taskIdx := threadTasks[i]
		isWorking := taskIdx >= 0 && taskIdx < len(tasks)

		var songName string
		var progress int
		if isWorking {
			songName = tasks[taskIdx].FileName
			progress = threadProgress[i]
		}

		line := buildThreadLine(i, songName, progress, isWorking, width)
		buf.WriteString(line + "\n")
	}

	// Song Status Section
	buf.WriteString(separator + "\n")
	buf.WriteString("  SONG STATUS\n")
	buf.WriteString(separator + "\n")

	for _, ts := range trackStates {
		name := ts.FileName
		if ts.Transfer.Quality != "" && (ts.Status == StatusComplete || ts.Status == StatusPreviewSaved) {
			name = truncateToWidth(name, width-17-len(ts.Transfer.Quality)) + " · " + ts.Transfer.Quality
		}
		line := buildSongLine(name, ts.Status, ts.Progress, width)
		buf.WriteString(line + "\n")
		if t := ts.Transfer; t.Attempt > 0 && (ts.Status == StatusDownloading || ts.Err != nil || t.Source != "") {
			t.Err = nil
			buf.WriteString("    " + t.String() + "\n")
			if t.Source != "" {
				buf.WriteString("    From " + truncateToWidth(fmt.Sprintf("%q", t.Source), width-9) + "\n")
			}
			if ts.Err != nil {
				buf.WriteString("    " + transferReason(ts.Err) + "\n")
			} else if ts.Transfer.Err != nil && ts.Status == StatusDownloading {
				buf.WriteString("    Retrying: " + transferReason(ts.Transfer.Err) + "\n")
			}
		}
	}

	buf.WriteString(separator + "\n")

	return buf.String()
}

// DownloadAlbum downloads the full album.
func (e *Engine) DownloadAlbum(ctx context.Context, albumID string, quality int, outputDir string) error {
	return e.DownloadAlbumTracks(ctx, albumID, quality, outputDir, nil)
}

func (e *Engine) DownloadAlbumTracks(ctx context.Context, albumID string, quality int, outputDir string, positions []int) error {
	album, err := e.Client.WithContext(ctx).GetAlbum(albumID)
	if err != nil {
		return fmt.Errorf("failed to get album metadata: %w", err)
	}
	return e.DownloadSelection(ctx, album, quality, outputDir, positions)
}

// DownloadSelection uses the exact album listing shown to the listener. Positions
// are one-based across discs. A nil selection means the whole album.
func (e *Engine) DownloadSelection(ctx context.Context, album *api.AlbumMetadata, quality int, outputDir string, positions []int) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if album == nil || len(album.Tracks.Items) == 0 {
		return fmt.Errorf("empty album: %w", api.ErrInvalidResponse)
	}
	tasks, err := albumTasks(album, positions)
	if err != nil {
		return err
	}
	totalTracks := len(tasks)
	client := e.Client.WithContext(ctx)

	const boxWidth = 74
	if e.OnProgress == nil {
		// Print header with proper alignment
		fmt.Println()
		headerLines := []string{
			fmt.Sprintf("Album:  %s", truncateToWidth(album.Title, boxWidth-14)),
			fmt.Sprintf("Artist: %s", truncateToWidth(album.Artist.Name, boxWidth-14)),
			fmt.Sprintf("Tracks: %d", totalTracks),
			fmt.Sprintf("Threads: %d", e.Concurrency),
		}
		printBox(headerLines, boxWidth)
		fmt.Println()
	} else {
		e.OnProgress(Progress{Title: album.Artist.Name + " - " + album.Title, Total: totalTracks})
	}

	// 2. Prepare Album Directory
	folderName := sanitizeFilename(fmt.Sprintf("%s - %s", album.Artist.Name, album.Title))
	folderName = strings.TrimRight(folderName, ". ")
	albumDir := filepath.Join(outputDir, folderName)
	if err := os.MkdirAll(albumDir, 0755); err != nil {
		return err
	}

	// 3. Download Cover Art first
	// Save original quality locally, optimize for embedding (resize/compress if needed)
	var coverDataSave []byte  // Original quality for saving to cover.jpg
	var coverDataEmbed []byte // Optimized for embedding in audio files
	if album.Image.Large != "" {
		if e.OnProgress == nil {
			fmt.Print("[Cover] Downloading... ")
		}

		// Always download original quality
		coverDataSave, err = e.downloadCoverOriginal(ctx, album.Image.Large)
		if err == nil && ctx.Err() == nil {
			err = e.saveCoverFile(albumDir, coverDataSave)
			// Optimize for embedding (resize if >1600px, compress if >2MB)
			coverDataEmbed = optimizeCoverForEmbed(coverDataSave)
		}

		if e.OnProgress == nil {
			if err == nil {
				fmt.Println("Done")
			} else if coverDataSave != nil {
				fmt.Printf("Could not save cover.jpg: %v\n", err)
			} else {
				fmt.Println("Failed (continuing without cover)")
			}
		}
	}
	if e.OnProgress == nil {
		fmt.Println()
	}

	trackStates := make([]TrackProgress, len(tasks))
	for i, task := range tasks {
		trackStates[i] = TrackProgress{Index: task.Index, FileName: task.FileName}
	}

	// Thread states: which song each thread is working on (-1 = rest)
	threadTasks := make([]int, e.Concurrency) // index into tasks array, -1 = rest
	threadProgress := make([]int, e.Concurrency)
	for i := range threadTasks {
		threadTasks[i] = -1
	}

	var stateMu sync.Mutex
	var failure error
	var stopQueue bool
	snapshot := func() Progress {
		progress := Progress{Title: album.Artist.Name + " - " + album.Title, Total: totalTracks, Tracks: append([]TrackProgress(nil), trackStates...)}
		sum := 0
		for _, track := range trackStates {
			switch track.Status {
			case StatusComplete:
				progress.Completed++
			case StatusFailed:
				progress.Failed++
			case StatusExisting:
				progress.Skipped++
			case StatusPreviewSkipped, StatusPreviewSaved:
				progress.Previews++
			case StatusRestricted:
				progress.Restricted++
			case StatusDownloading:
				sum += track.Progress
				continue
			default:
				continue
			}
			sum += 100
		}
		progress.Percent = sum / totalTracks
		return progress
	}
	if e.OnProgress != nil {
		e.OnProgress(snapshot())
	}
	numWorkers := e.Concurrency
	if numWorkers > len(tasks) {
		numWorkers = len(tasks)
	}

	// Initialize display state
	display := newDisplayState()
	displayWidth := display.config.Width

	// 6. Start display goroutine
	stopDisplay := make(chan struct{})
	displayDone := make(chan struct{})

	go func() {
		defer close(displayDone)
		ticker := time.NewTicker(150 * time.Millisecond)
		defer ticker.Stop()

		for {
			select {
			case <-stopDisplay:
				return
			case <-ticker.C:
				stateMu.Lock()
				if e.OnProgress != nil {
					progress := snapshot()
					stateMu.Unlock()
					e.OnProgress(progress)
					continue
				}
				content := buildDisplayContent(numWorkers, threadTasks, threadProgress, tasks, trackStates, displayWidth)
				stateMu.Unlock()
				display.clearAndRender(content)
			}
		}
	}()

	// 7. Create worker pool
	taskChan := make(chan int, len(tasks)) // send task index
	var wg sync.WaitGroup

	for w := range numWorkers {
		wg.Add(1)
		go func(workerID int) {
			defer wg.Done()
			for taskIdx := range taskChan {
				if ctx.Err() != nil {
					return
				}
				task := tasks[taskIdx]

				// Update state: downloading
				stateMu.Lock()
				if stopQueue {
					stateMu.Unlock()
					return
				}
				threadTasks[workerID] = taskIdx
				threadProgress[workerID] = 0
				trackStates[taskIdx].Status = StatusDownloading
				trackStates[taskIdx].Progress = 0
				stateMu.Unlock()

				failed := func(err error) {
					stateMu.Lock()
					defer stateMu.Unlock()
					trackStates[taskIdx].Err = err
					var transferErr *TransferError
					if errors.As(err, &transferErr) {
						trackStates[taskIdx].Transfer = transferErr.Transfer
					}
					threadTasks[workerID] = -1
					trackStates[taskIdx].Status = StatusFailed
					err = fmt.Errorf("%s: %w", task.FileName, err)
					if errors.Is(err, api.ErrTokenInvalid) || errors.Is(err, api.ErrRateLimited) {
						stopQueue = true
						failure = errors.Join(err, failure)
					} else {
						failure = errors.Join(failure, err)
					}
				}
				confirm := func(status TrackStatus, ask func() bool) bool {
					stateMu.Lock()
					trackStates[taskIdx].Status = status
					stateMu.Unlock()
					approved := display.confirm(ctx, ask)
					stateMu.Lock()
					trackStates[taskIdx].Status = StatusDownloading
					stateMu.Unlock()
					return approved
				}
				plan, err := resolveTrack(client, task.Track, quality, filepath.Join(albumDir, task.FileName), func(title string) bool {
					return e.ConfirmPreview != nil && confirm(StatusConfirming, func() bool { return e.ConfirmPreview(title) })
				})
				if ctx.Err() != nil {
					stateMu.Lock()
					trackStates[taskIdx].Status = StatusInterrupted
					threadTasks[workerID] = -1
					stateMu.Unlock()
					return
				}
				if err != nil {
					failed(err)
					continue
				}
				if plan.status != StatusDownloading {
					stateMu.Lock()
					trackStates[taskIdx].Status = plan.status
					if plan.path != "" {
						trackStates[taskIdx].FileName = filepath.Base(plan.path)
					}
					threadTasks[workerID] = -1
					stateMu.Unlock()
					continue
				}

				report := func(t Transfer) {
					stateMu.Lock()
					trackStates[taskIdx].Transfer = t
					threadProgress[workerID] = t.percent()
					trackStates[taskIdx].Progress = threadProgress[workerID]
					stateMu.Unlock()
				}
				err = e.downloadFile(ctx, client, task.Track, plan, report, confirm, func(path string) error {
					return e.Tagger.WriteTags(path, &task.Track, album, coverDataEmbed)
				})
				if err != nil {
					failed(err)
					continue
				}

				// Update state: complete
				stateMu.Lock()
				trackStates[taskIdx].FileName = filepath.Base(plan.path)
				trackStates[taskIdx].Status = StatusComplete
				if plan.preview {
					trackStates[taskIdx].Status = StatusPreviewSaved
				}
				trackStates[taskIdx].Progress = 100
				threadTasks[workerID] = -1
				stateMu.Unlock()
			}
		}(w)
	}

	// Send tasks by index
	for i := range tasks {
		taskChan <- i
	}
	close(taskChan)

	// Wait for completion
	wg.Wait()
	close(stopDisplay)
	<-displayDone
	for i := range trackStates {
		if trackStates[i].Status == StatusQueued || (ctx.Err() != nil && errors.Is(trackStates[i].Err, context.Canceled)) {
			trackStates[i].Status = StatusInterrupted
		}
	}
	progress := snapshot()
	if e.OnProgress != nil {
		e.OnProgress(progress)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return failure
	}

	// Render final status
	stateMu.Lock()
	finalContent := buildDisplayContent(numWorkers, threadTasks, threadProgress, tasks, trackStates, displayWidth)
	stateMu.Unlock()
	display.renderFinal(finalContent)

	// Print summary
	fmt.Println()
	title := "Download complete"
	if progress.Restricted+progress.Previews > 0 {
		title = "Finished with unavailable tracks or previews"
	}
	if ctx.Err() != nil || failure != nil {
		title = "Download incomplete"
	}
	summaryLines := []string{
		title,
		fmt.Sprintf("Completed: %d  |  Existing: %d  |  Failed: %d", progress.Completed, progress.Skipped, progress.Failed),
		fmt.Sprintf("Restricted: %d  |  Previews: %d", progress.Restricted, progress.Previews),
	}
	printBox(summaryLines, boxWidth)

	if ctx.Err() != nil {
		return ctx.Err()
	}
	return failure
}

// Static CDN proxy for cover images
const (
	staticCDNProxy  = "https://static-qobuz.wenqi.icu"
	staticQobuzHost = "https://static.qobuz.com"
)

// downloadCoverOriginal downloads the original quality cover image.
// Used for saving cover.jpg locally.
func (e *Engine) downloadCoverOriginal(ctx context.Context, url string) ([]byte, error) {
	// Try maximum quality (original)
	maxUrl := strings.Replace(url, "_600.", "_org.", 1)
	urls := []string{maxUrl}
	if e.Client.UseProxy && strings.HasPrefix(maxUrl, staticQobuzHost+"/") {
		cdnUrl := strings.Replace(maxUrl, staticQobuzHost, staticCDNProxy, 1)
		urls = append([]string{cdnUrl}, urls...)
	}
	if url != maxUrl {
		urls = append(urls, url)
	}
	var lastErr error
	for _, address := range urls {
		resp, err := e.mediaResponse(ctx, address)
		if err == nil {
			var data []byte
			data, err = io.ReadAll(resp.Body)
			resp.Body.Close()
			if err == nil {
				if _, _, err = image.DecodeConfig(bytes.NewReader(data)); err == nil {
					return data, nil
				}
			}
		}
		if ctx.Err() != nil || errors.Is(err, api.ErrRateLimited) {
			return nil, err
		}
		lastErr = err
	}
	return nil, lastErr
}

func (e *Engine) saveCoverFile(dir string, data []byte) error {
	coverPath := filepath.Join(dir, "cover.jpg")
	if _, err := os.Lstat(coverPath); err == nil {
		return nil
	}
	file, err := os.CreateTemp(dir, ".qobuz-cover-*.part")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	_, err = file.Write(data)
	closeErr := file.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return publishFile(file.Name(), coverPath)
}

const (
	// Cover optimization constants
	embedMaxSize    = 2 * 1024 * 1024 // 2MB max for embedded cover
	embedMaxDim     = 1600            // Max dimension for embedded cover
	embedMinQuality = 60              // Minimum JPEG quality to try
)

// optimizeCoverForEmbed optimizes cover image for embedding in audio files.
// Strategy:
// 1. If size <= 2MB, use as-is
// 2. If size > 2MB and dimension > 1600px, resize to 1600px (keep quality)
// 3. If still > 2MB, progressively reduce JPEG quality (85%, 75%, 65%...)
// Supports JPEG and PNG input, outputs JPEG.
func optimizeCoverForEmbed(data []byte) []byte {
	// If already small enough, return as-is
	if len(data) <= embedMaxSize {
		return data
	}

	// Decode image
	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		// Can't decode, return original
		return data
	}

	bounds := img.Bounds()
	width := bounds.Dx()
	height := bounds.Dy()

	// Step 1: Resize if larger than 1600px
	needsResize := width > embedMaxDim || height > embedMaxDim
	if needsResize {
		img = resizeImage(img, embedMaxDim)
	}

	// Try encoding at different quality levels
	qualities := []int{95, 85, 75, 65, embedMinQuality}

	for _, quality := range qualities {
		var buf bytes.Buffer
		err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: quality})
		if err != nil {
			return data
		}

		if buf.Len() <= embedMaxSize {
			return buf.Bytes()
		}
	}

	// Even at minimum quality still too large, return last attempt
	var buf bytes.Buffer
	_ = jpeg.Encode(&buf, img, &jpeg.Options{Quality: embedMinQuality})
	return buf.Bytes()
}

// resizeImage resizes an image to fit within maxDim while maintaining aspect ratio.
func resizeImage(img image.Image, maxDim int) image.Image {
	bounds := img.Bounds()
	width := bounds.Dx()
	height := bounds.Dy()

	// Calculate new dimensions
	var newWidth, newHeight int
	if width > height {
		newWidth = maxDim
		newHeight = height * maxDim / width
	} else {
		newHeight = maxDim
		newWidth = width * maxDim / height
	}

	// Create new image and resize using high-quality algorithm
	dst := image.NewRGBA(image.Rect(0, 0, newWidth, newHeight))
	draw.CatmullRom.Scale(dst, dst.Bounds(), img, bounds, draw.Over, nil)
	return dst
}

func needsPreviewConfirmation(catalog, audio int) bool {
	if audio <= 0 {
		return isLikelyPreviewTrack(catalog)
	}
	return isLikelyPreviewTrack(audio) && (catalog <= 0 || catalog > audio+2)
}

// DownloadTrack downloads a track by ID to a local file.
func (e *Engine) DownloadTrack(ctx context.Context, trackID string, quality int, outputDir string, onProgress ProgressCallback) error {
	// 1. Fetch Track Metadata first
	client := e.Client.WithContext(ctx)
	track, err := client.GetTrack(trackID)
	if err != nil {
		return fmt.Errorf("failed to get track metadata: %w", err)
	}

	if e.OnProgress != nil {
		e.OnProgress(Progress{Title: track.Performer.Name + " - " + track.Title, Total: 1})
	}
	base := filepath.Join(outputDir, sanitizeFilename(fmt.Sprintf("%s - %s", track.Performer.Name, track.Title)))
	plan, err := resolveTrack(client, *track, quality, base, e.ConfirmPreview)
	if err != nil {
		return err
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	progress := Progress{Title: track.Performer.Name + " - " + track.Title, Total: 1, Percent: 100}
	switch plan.status {
	case StatusRestricted:
		return api.ErrTrackUnavailable
	case StatusPreviewSkipped:
		return ErrPreviewSkipped
	case StatusPreviewSaved:
		progress.Previews = 1
		if e.OnProgress != nil {
			e.OnProgress(progress)
		} else {
			fmt.Printf("[Skip] Preview already exists: %s\n", plan.path)
		}
		return nil
	case StatusExisting:
		progress.Skipped = 1
		if e.OnProgress != nil {
			e.OnProgress(progress)
		} else {
			fmt.Printf("[Skip] File already exists: %s\n", plan.path)
		}
		return nil
	}
	if err := os.MkdirAll(outputDir, 0755); err != nil {
		return err
	}
	report := func(t Transfer) {
		progress.Transfer = t
		progress.Percent = t.percent()
		if e.OnProgress != nil {
			e.OnProgress(progress)
		}
		if t.Err == nil && t.Received > 0 && onProgress != nil {
			onProgress(t.Received, t.Total)
		}
	}
	confirm := func(_ TrackStatus, ask func() bool) bool { return ctx.Err() == nil && ask() }
	err = e.downloadFile(ctx, client, *track, plan, report, confirm, func(path string) error {
		var coverDataEmbed []byte
		if track.Album == nil {
			track.Album = &api.AlbumMetadata{Title: "Unknown Album"}
		} else if track.Album.Image.Large != "" {
			if data, err := e.downloadCoverOriginal(ctx, track.Album.Image.Large); err == nil {
				coverDataEmbed = optimizeCoverForEmbed(data)
			}
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return e.Tagger.WriteTags(path, track, track.Album, coverDataEmbed)
	})
	if err == nil && e.OnProgress != nil {
		progress.Percent = 100
		if plan.preview {
			progress.Previews = 1
		} else {
			progress.Completed = 1
		}
		e.OnProgress(progress)
	}
	return err
}

// StreamInfo contains information about the stream for setting HTTP headers.
type StreamInfo struct {
	MimeType string
}

// StreamTrack streams the track data to the provided writer.
// Returns StreamInfo with the actual MIME type from the server.
func (e *Engine) StreamTrack(ctx context.Context, trackID string, quality int, w io.Writer, onProgress ProgressCallback) (*StreamInfo, error) {
	// 1. Get Track URL (with fallback)
	info, _, err := e.Client.WithContext(ctx).GetTrackURLWithFallback(trackID, quality)
	if err != nil {
		return nil, fmt.Errorf("failed to get track URL: %w", err)
	}
	if info.Sample {
		return nil, ErrPreviewSkipped
	}

	resp, err := e.mediaResponse(ctx, info.URL)
	if err != nil {
		return nil, err
	}
	streamInfo := &StreamInfo{MimeType: info.MimeType}
	if response, ok := w.(http.ResponseWriter); ok && info.MimeType != "" {
		response.Header().Set("Content-Type", info.MimeType)
	}
	return streamInfo, copyAudio(w, resp, onProgress)
}
