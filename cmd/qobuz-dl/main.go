package main

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"

	"github.com/spf13/cobra"
	"golang.org/x/term"

	"github.com/WenqiOfficial/qobuz-dl-go/internal/api"
	"github.com/WenqiOfficial/qobuz-dl-go/internal/engine"
	"github.com/WenqiOfficial/qobuz-dl-go/internal/server"
	"github.com/WenqiOfficial/qobuz-dl-go/internal/tui"
	"github.com/WenqiOfficial/qobuz-dl-go/internal/updater"
	"github.com/WenqiOfficial/qobuz-dl-go/internal/version"
)

var (
	// Flags
	flagAppID      string
	flagAppSecret  string
	flagEmail      string
	flagPassword   string
	flagToken      string
	flagQuality    int
	flagOutputDir  string
	flagProxy      string
	flagNoSave     bool
	flagPort       string
	flagThreads    int
	flagNoCDN      bool   // Disable CDN proxy site
	flagSearchType string // Search type: album, track, artist
)

func main() {
	cobra.MousetrapHelpText = ""
	// Clean up leftover backup from previous update
	cleanupOldBinary()
	if err := executeCLI(newRootCommand()); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func executeCLI(root *cobra.Command) error {
	executed, err := root.ExecuteC()
	if err != nil {
		return err
	}
	// Help, shell completions and local commands must stay offline. The
	// explicit update command has already checked the release once.
	switch executed.Name() {
	case "dl", "search", "doctor":
		help, _ := executed.Flags().GetBool("help")
		jsonOutput, _ := executed.Flags().GetBool("json")
		if !help && !jsonOutput {
			showVersionInfo(executed.OutOrStdout())
		}
	}
	return nil
}

func interactiveTerminal(cmd *cobra.Command) bool {
	input, inputOK := cmd.InOrStdin().(*os.File)
	output, outputOK := cmd.OutOrStdout().(*os.File)
	return inputOK && outputOK && (runtime.GOOS == "windows" || os.Getenv("TERM") != "dumb") &&
		term.IsTerminal(int(input.Fd())) && term.IsTerminal(int(output.Fd()))
}

func openTerminal(cmd *cobra.Command, _ []string) error {
	cmd.SilenceUsage, cmd.SilenceErrors = true, true
	if !interactiveTerminal(cmd) {
		if cmd.HasParent() {
			return fmt.Errorf("tui requires an interactive terminal")
		}
		return cmd.Help()
	}
	if err := validateLoginFlags(cmd, nil); err != nil {
		return err
	}
	return tui.Run(authOptions(false, true))
}

func validateLoginFlags(cmd *cobra.Command, _ []string) error {
	if cmd.Flags().Changed("email") && strings.TrimSpace(flagEmail) == "" {
		return fmt.Errorf("--email requires an email address")
	}
	if cmd.Flags().Changed("token") && strings.TrimSpace(flagToken) == "" {
		return fmt.Errorf("--token requires a token")
	}
	return nil
}

func validateDownloadFlags(cmd *cobra.Command, args []string) error {
	switch flagQuality {
	case 5, 6, 7, 27:
	default:
		return fmt.Errorf("--quality must be 5, 6, 7 or 27")
	}
	if flagThreads < 1 || flagThreads > 10 {
		return fmt.Errorf("--threads must be between 1 and 10")
	}
	return validateLoginFlags(cmd, args)
}

func newRootCommand() *cobra.Command {
	var rootCmd = &cobra.Command{
		Use:           "qobuz-dl-go",
		Short:         "A high performance Qobuz music downloader",
		Long:          "Launch the interactive music downloader or run a command.",
		Version:       version.Short(),
		Args:          cobra.NoArgs,
		RunE:          openTerminal,
		SilenceErrors: true,
	}

	// Custom version template
	rootCmd.SetVersionTemplate(fmt.Sprintf("%s\n", version.Full()))

	var serveCmd = &cobra.Command{
		Use:     "serve",
		Short:   "Start the web server",
		Args:    cobra.NoArgs,
		PreRunE: validateLoginFlags,
		RunE: func(cmd *cobra.Command, args []string) error {
			if _, err := strconv.ParseUint(flagPort, 10, 16); err != nil {
				return fmt.Errorf("invalid server port %q", flagPort)
			}
			client, _, err := setupClient(true)
			if err != nil {
				return fmt.Errorf("startup error: %w", err)
			}

			eng := engine.New(client)
			fmt.Printf("Starting Server on port %s...\n", flagPort)
			return server.Start(eng, flagPort)
		},
	}
	serveCmd.Flags().StringVarP(&flagPort, "port", "P", "8080", "Server port")

	var albumPositions []int
	var dlCmd = &cobra.Command{
		Use:     "dl [track_id/url]",
		Short:   "Download a track or album by ID or URL",
		Args:    cobra.ExactArgs(1),
		PreRunE: validateDownloadFlags,
		RunE: func(cmd *cobra.Command, args []string) error {
			resType, id, err := api.DownloadTarget(args[0])
			if err != nil {
				return err
			}

			if resType != api.TypeAlbum && cmd.Flags().Changed("tracks") {
				return fmt.Errorf("--tracks requires an album URL (see qobuz-dl-go dl --help)")
			}

			cmd.SilenceUsage = true
			eng, _, err := setupDownload(cmd)
			if err != nil {
				return err
			}

			output := cmd.OutOrStdout()
			fmt.Fprintf(output, "Processing %s ID: %s\n", resType, id)
			if resType == api.TypeAlbum {
				if cmd.Flags().Changed("tracks") {
					err = eng.DownloadAlbumTracks(cmd.Context(), id, flagQuality, flagOutputDir, albumPositions)
				} else {
					err = eng.DownloadAlbum(cmd.Context(), id, flagQuality, flagOutputDir)
				}
				if err != nil {
					return fmt.Errorf("album download failed: %w", err)
				}
			} else {
				fmt.Fprintf(output, "Downloading track %s...\n", id)
				if err := downloadTrack(cmd, eng, id); err != nil {
					return err
				}
			}

			fmt.Fprintln(output, "Work complete!")
			return nil
		},
	}

	// dlCmd Flags
	dlCmd.Flags().IntVarP(&flagQuality, "quality", "q", 6, "Quality ID (5=MP3, 6=FLAC 16bit, 7=FLAC 24bit, 27=FLAC 24bit>96)")
	dlCmd.Flags().StringVarP(&flagOutputDir, "output", "o", ".", "Output directory")
	dlCmd.Flags().IntVarP(&flagThreads, "threads", "n", 3, "Number of concurrent download threads (1-10)")
	dlCmd.Flags().IntSliceVar(&albumPositions, "tracks", nil, "Track positions in the album, starting at 1 (e.g. --tracks 1,3,5). Omit for the full album")

	// Update Command
	var updateCmd = &cobra.Command{
		Use:   "update",
		Short: "Update to the latest version",
		Args:  cobra.NoArgs,
		PreRunE: func(cmd *cobra.Command, args []string) error {
			return updater.SetProxy(flagProxy)
		},
		Run: func(cmd *cobra.Command, args []string) {
			fmt.Println("Checking for updates...")

			// Use CDN unless --nocdn is specified
			useCDN := !flagNoCDN
			result, err := updater.CheckForUpdate(useCDN)
			if err != nil {
				fmt.Printf("Failed to check for updates: %v\n", err)
				os.Exit(1)
			}

			if !result.HasUpdate {
				fmt.Printf("Already up to date (v%s)\n", result.CurrentVersion)
				return
			}

			fmt.Printf("Update available: v%s -> v%s\n", result.CurrentVersion, result.LatestVersion)

			// Get platform-specific asset
			asset, err := result.ReleaseInfo.GetPlatformAsset()
			if err != nil {
				fmt.Printf("No release found for your platform: %v\n", err)
				os.Exit(1)
			}

			fmt.Printf("Downloading %s (%.2f MB)...\n", asset.Name, float64(asset.Size)/1024/1024)

			// Download and apply update atomically
			err = updater.DownloadAndApply(asset, result.ReleaseInfo.TagName, func(current, total int64) {
				if total <= 0 {
					return
				}
				percent := int(float64(current) / float64(total) * 100)
				fmt.Printf("\r  Progress: %d%%", percent)
			})
			if err != nil {
				fmt.Printf("\nUpdate failed: %v\n", err)
				os.Exit(1)
			}

			fmt.Printf("\n\nUpdate complete! v%s -> v%s\n", result.CurrentVersion, result.LatestVersion)
			fmt.Println("Please restart the application to use the new version.")
			os.Exit(0)
		},
	}

	// Completion Command - generates completion scripts to files
	var completionCmd = &cobra.Command{
		Use:   "completion [bash|zsh|fish|powershell]",
		Short: "Generate shell completion script files",
		Long: `Generate shell completion scripts and save them to the current directory.

Generated files:
  bash:       qobuz-dl-go.bash
  zsh:        _qobuz-dl-go
  fish:       qobuz-dl-go.fish
  powershell: qobuz-dl-go.ps1`,
		Args:      cobra.ExactArgs(1),
		ValidArgs: []string{"bash", "zsh", "fish", "powershell"},
		Run: func(cmd *cobra.Command, args []string) {
			var filename string
			var content strings.Builder

			switch args[0] {
			case "bash":
				filename = "qobuz-dl-go.bash"
				rootCmd.GenBashCompletion(&content)
			case "zsh":
				filename = "_qobuz-dl-go"
				rootCmd.GenZshCompletion(&content)
			case "fish":
				filename = "qobuz-dl-go.fish"
				rootCmd.GenFishCompletion(&content, true)
			case "powershell":
				filename = "qobuz-dl-go.ps1"
				rootCmd.GenPowerShellCompletionWithDesc(&content)
			default:
				fmt.Printf("Unknown shell: %s\n", args[0])
				fmt.Println("Valid options: bash, zsh, fish, powershell")
				os.Exit(1)
			}

			if err := os.WriteFile(filename, []byte(content.String()), 0644); err != nil {
				fmt.Printf("Failed to write completion file: %v\n", err)
				os.Exit(1)
			}

			fmt.Printf("Completion script generated: %s\n", filename)
			os.Exit(0)
		},
	}

	rootCmd.AddCommand(&cobra.Command{
		Use: "tui", Short: "Open the interactive terminal interface",
		Args: cobra.NoArgs, RunE: openTerminal,
	})
	rootCmd.AddCommand(dlCmd)
	rootCmd.AddCommand(searchCmd(dlCmd))
	rootCmd.AddCommand(serveCmd)
	rootCmd.AddCommand(updateCmd)
	rootCmd.AddCommand(completionCmd)
	rootCmd.AddCommand(newAuthCommand())
	addAccountCommands(rootCmd)

	// Global Flags
	rootCmd.PersistentFlags().StringVar(&flagAppID, "app-id", "", "Qobuz App ID")
	rootCmd.PersistentFlags().StringVar(&flagAppSecret, "app-secret", "", "Qobuz App Secret")
	rootCmd.PersistentFlags().StringVarP(&flagEmail, "email", "e", "", "User Email")
	rootCmd.PersistentFlags().StringVarP(&flagPassword, "password", "p", "", "User Password")
	rootCmd.PersistentFlags().StringVarP(&flagToken, "token", "t", "", "User Auth Token")
	rootCmd.PersistentFlags().StringVar(&flagProxy, "proxy", "", "Proxy URL (http/https/socks5), overrides HTTP_PROXY/HTTPS_PROXY env")
	rootCmd.PersistentFlags().BoolVar(&flagNoSave, "nosave", false, "Do not save credentials to account.json")
	rootCmd.PersistentFlags().BoolVar(&flagNoCDN, "nocdn", false, "Disable CDN proxy, connect to Qobuz directly")
	rootCmd.PersistentFlags().BoolVar(&flagNoCDN, "noproxy", false, "Disable the built-in reverse proxy (alias for --nocdn)")

	return rootCmd
}

// searchCmd creates the search command with download integration.
func searchCmd(dlCmd *cobra.Command) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "search [query]",
		Short: "Search and download music from Qobuz",
		Long: `Search for albums, tracks, or artists on Qobuz and interactively select items to download.

Results are displayed in a numbered list. Enter the number to download.

Search types:
  album   Search for albums (default)
  track   Search for tracks
  artist  Search for artists (lists their albums for selection)`,
		Args:    cobra.MinimumNArgs(1),
		PreRunE: validateDownloadFlags,
		RunE: func(cmd *cobra.Command, args []string) error {
			query := strings.Join(args, " ")
			if len(strings.TrimSpace(query)) < 2 {
				return fmt.Errorf("search query too short (minimum 2 characters)")
			}
			searchType := strings.ToLower(flagSearchType)
			if searchType != "album" && searchType != "track" && searchType != "artist" {
				return fmt.Errorf("unknown search type %q (use album, track, or artist)", searchType)
			}

			cmd.SilenceUsage = true
			eng, reader, err := setupDownload(cmd)
			if err != nil {
				return err
			}

			switch searchType {
			case "album":
				return runAlbumSearch(cmd, reader, eng, query)
			case "track":
				return runTrackSearch(cmd, reader, eng, query)
			default:
				return runArtistSearch(cmd, reader, eng, query)
			}
		},
	}

	cmd.Flags().StringVarP(&flagSearchType, "type", "T", "album", "Search type: album, track, artist")
	cmd.Flags().IntVarP(&flagQuality, "quality", "q", 6, "Quality ID (5=MP3, 6=FLAC 16bit, 7=FLAC 24bit, 27=FLAC 24bit>96)")
	cmd.Flags().StringVarP(&flagOutputDir, "output", "o", ".", "Output directory")
	cmd.Flags().IntVarP(&flagThreads, "threads", "n", 3, "Number of concurrent download threads (1-10)")

	return cmd
}

// formatDuration formats seconds into a human-readable mm:ss or h:mm:ss string.
func formatDuration(seconds int) string {
	if seconds <= 0 {
		return "0:00"
	}
	h := seconds / 3600
	m := (seconds % 3600) / 60
	s := seconds % 60
	if h > 0 {
		return fmt.Sprintf("%d:%02d:%02d", h, m, s)
	}
	return fmt.Sprintf("%d:%02d", m, s)
}

// qualityTag returns a concise quality label for display.
func qualityTag(hiRes bool, bitDepth int, sampleRate float64) string {
	if hiRes {
		return fmt.Sprintf("Hi-Res %d/%gkHz", bitDepth, sampleRate)
	}
	return "Lossless"
}

// runeWidth returns the display width of a rune (CJK = 2, others = 1).
func runeWidth(r rune) int {
	if r >= 0x1100 && r <= 0x115F ||
		r >= 0x2E80 && r <= 0x9FFF ||
		r >= 0xA960 && r <= 0xA97F ||
		r >= 0xAC00 && r <= 0xD7FF ||
		r >= 0xF900 && r <= 0xFAFF ||
		r >= 0xFE10 && r <= 0xFE1F ||
		r >= 0xFE30 && r <= 0xFE6F ||
		r >= 0xFF00 && r <= 0xFF60 ||
		r >= 0xFFE0 && r <= 0xFFE6 ||
		r >= 0x20000 && r <= 0x2FFFF ||
		r >= 0x30000 && r <= 0x3FFFF {
		return 2
	}
	if r < 0x20 || r == 0x7F ||
		r >= 0x200B && r <= 0x200F ||
		r >= 0x2028 && r <= 0x202E ||
		r >= 0xFE00 && r <= 0xFE0F ||
		r == 0xFEFF {
		return 0
	}
	return 1
}

// stringDisplayWidth calculates the total display width of a string.
func stringDisplayWidth(s string) int {
	w := 0
	for _, r := range s {
		w += runeWidth(r)
	}
	return w
}

// truncateToWidth truncates a string to fit within a given display width, adding "..." if needed.
func truncateToWidth(s string, maxWidth int) string {
	if maxWidth <= 0 {
		return ""
	}
	if maxWidth <= 3 {
		return strings.Repeat(".", maxWidth)
	}
	if stringDisplayWidth(s) <= maxWidth {
		return s
	}
	target := maxWidth - 3
	w := 0
	var result []rune
	for _, r := range s {
		rw := runeWidth(r)
		if w+rw > target {
			break
		}
		result = append(result, r)
		w += rw
	}
	return string(result) + "..."
}

// padRight pads a string to a fixed display width using spaces.
func padRight(s string, targetWidth int) string {
	cur := stringDisplayWidth(s)
	if cur >= targetWidth {
		return truncateToWidth(s, targetWidth)
	}
	return s + strings.Repeat(" ", targetWidth-cur)
}

// padLeft pads a string to a fixed display width with leading spaces.
func padLeft(s string, targetWidth int) string {
	cur := stringDisplayWidth(s)
	if cur >= targetWidth {
		return truncateToWidth(s, targetWidth)
	}
	return strings.Repeat(" ", targetWidth-cur) + s
}

// readSelection reads user input and returns the selected 1-based index.
// Returns -1 for quit, 0 for invalid input.
func readSelection(reader *bufio.Reader, output io.Writer, max int) int {
	fmt.Fprintf(output, "\nEnter number to download (1-%d, q to quit): ", max)
	line, _ := reader.ReadString('\n')
	line = strings.TrimSpace(line)

	if line == "" || strings.EqualFold(line, "q") || strings.EqualFold(line, "quit") {
		return -1
	}

	n, err := strconv.Atoi(line)
	if err != nil || n < 1 || n > max {
		return 0
	}
	return n
}

// runAlbumSearch performs an album search and handles interactive download.
func runAlbumSearch(cmd *cobra.Command, reader *bufio.Reader, eng *engine.Engine, query string) error {
	output := cmd.OutOrStdout()
	fmt.Fprintf(output, "Searching albums for %q...\n\n", query)

	result, err := eng.Client.WithContext(cmd.Context()).SearchAlbums(query, 10)
	if err != nil {
		return fmt.Errorf("search failed: %w", err)
	}

	items := result.Albums.Items
	if len(items) == 0 {
		fmt.Fprintln(output, "No albums found.")
		return nil
	}

	// Display results
	fmt.Fprintln(output, "  #  Artist - Album                                         Duration  Quality")
	fmt.Fprintln(output, strings.Repeat("─", 88))

	for i, album := range items {
		title := album.Title
		if album.Version != "" {
			title += " (" + album.Version + ")"
		}

		display := fmt.Sprintf("%s - %s", album.Artist.Name, title)
		dur := formatDuration(album.Duration)
		tag := qualityTag(album.HiresStreamable, album.MaximumBitDepth, album.MaximumSamplingRate)

		// Truncate display to fit
		maxDisplayWidth := 54
		displayPadded := padRight(display, maxDisplayWidth)
		durPadded := padLeft(dur, 8)

		fmt.Fprintf(output, " %2d  %s %s  [%s]\n", i+1, displayPadded, durPadded, tag)
	}

	// Interactive selection
	sel := readSelection(reader, output, len(items))
	if sel == -1 {
		return nil
	}
	if sel == 0 {
		fmt.Fprintln(output, "Invalid selection.")
		return nil
	}

	album := items[sel-1]
	fmt.Fprintln(output)
	return eng.DownloadAlbum(cmd.Context(), album.ID, flagQuality, flagOutputDir)
}

// runTrackSearch performs a track search and handles interactive download.
func runTrackSearch(cmd *cobra.Command, reader *bufio.Reader, eng *engine.Engine, query string) error {
	output := cmd.OutOrStdout()
	fmt.Fprintf(output, "Searching tracks for %q...\n\n", query)

	result, err := eng.Client.WithContext(cmd.Context()).SearchTracks(query, 10)
	if err != nil {
		return fmt.Errorf("search failed: %w", err)
	}

	items := result.Tracks.Items
	if len(items) == 0 {
		fmt.Fprintln(output, "No tracks found.")
		return nil
	}

	// Display results
	fmt.Fprintln(output, "  #  Artist - Title                                       Duration  Quality")
	fmt.Fprintln(output, strings.Repeat("─", 78))

	for i, track := range items {
		title := track.Title
		if track.Version != "" {
			title += " (" + track.Version + ")"
		}

		display := fmt.Sprintf("%s - %s", track.Performer.Name, title)
		dur := formatDuration(track.Duration)
		tag := qualityTag(track.HiresStreamable, track.MaximumBitDepth, track.MaximumSamplingRate)

		maxDisplayWidth := 54
		displayPadded := padRight(display, maxDisplayWidth)
		durPadded := padLeft(dur, 8)

		fmt.Fprintf(output, " %2d  %s %s  [%s]\n", i+1, displayPadded, durPadded, tag)
	}

	// Interactive selection
	sel := readSelection(reader, output, len(items))
	if sel == -1 {
		return nil
	}
	if sel == 0 {
		fmt.Fprintln(output, "Invalid selection.")
		return nil
	}

	track := items[sel-1]
	fmt.Fprintf(output, "\nDownloading %s - %s...\n", track.Performer.Name, track.Title)
	return downloadTrack(cmd, eng, strconv.Itoa(track.ID))
}

func downloadTrack(cmd *cobra.Command, eng *engine.Engine, trackID string) error {
	output := cmd.OutOrStdout()
	// Album downloads use the engine's own display. Keep these callbacks local
	// to the single track, including tracks picked from search results.
	single := *eng
	var result engine.Progress
	single.OnProgress = func(progress engine.Progress) {
		result = progress
		t := progress.Transfer
		switch {
		case t.Err != nil:
			fmt.Fprintf(output, "\n[Retry] %s\n", t)
		case t.Attempt > 0 && t.Total > 0:
			fmt.Fprintf(output, "\r  %3d%%  %-58s", progress.Percent, t)
		case t.Attempt > 0:
			fmt.Fprintf(output, "\r  %-64s", t)
		}
	}
	err := single.DownloadTrack(cmd.Context(), trackID, flagQuality, flagOutputDir, nil)
	if errors.Is(err, engine.ErrPreviewSkipped) {
		fmt.Fprintln(output, "Skipped preview.")
		return nil
	}
	if err != nil {
		return fmt.Errorf("download failed: %w", err)
	}
	printTrackResult(output, result)
	return nil
}

func printTrackResult(output io.Writer, result engine.Progress) {
	quality := result.Transfer.Quality
	switch {
	case result.Previews > 0 && quality == "":
		fmt.Fprintf(output, "[Skip] Preview already exists: %q\n", result.Title)
	case result.Skipped > 0:
		fmt.Fprintf(output, "[Skip] File already exists: %q\n", result.Title)
	case result.Previews > 0:
		fmt.Fprintf(output, "\n  Saved [Preview] (%s).\n", quality)
	case result.Transfer.Source != "":
		fmt.Fprintf(output, "\n  Done! %s from %q\n", quality, result.Transfer.Source)
	case quality != "":
		fmt.Fprintf(output, "\n  Done! %s\n", quality)
	default:
		fmt.Fprintln(output, "\n  Done!")
	}
}

// runArtistSearch performs an artist search, then lists albums for download.
func runArtistSearch(cmd *cobra.Command, reader *bufio.Reader, eng *engine.Engine, query string) error {
	output := cmd.OutOrStdout()
	fmt.Fprintf(output, "Searching artists for %q...\n\n", query)

	client := eng.Client.WithContext(cmd.Context())
	result, err := client.SearchArtists(query, 10)
	if err != nil {
		return fmt.Errorf("search failed: %w", err)
	}

	items := result.Artists.Items
	if len(items) == 0 {
		fmt.Fprintln(output, "No artists found.")
		return nil
	}

	// Display artist results
	fmt.Fprintln(output, "  #  Artist                                                        Albums")
	fmt.Fprintln(output, strings.Repeat("─", 78))

	for i, artist := range items {
		display := artist.Name
		maxDisplayWidth := 62
		displayPadded := padRight(display, maxDisplayWidth)

		fmt.Fprintf(output, " %2d  %s %5d\n", i+1, displayPadded, artist.AlbumsCount)
	}

	// Select artist
	sel := readSelection(reader, output, len(items))
	if sel == -1 {
		return nil
	}
	if sel == 0 {
		fmt.Fprintln(output, "Invalid selection.")
		return nil
	}

	artist := items[sel-1]
	fmt.Fprintf(output, "\nLoading albums for %s...\n\n", artist.Name)

	// Fetch artist's albums
	artistResp, err := client.GetArtistAlbums(strconv.Itoa(artist.ID), 10, 0)
	if err != nil {
		return fmt.Errorf("failed to get artist albums: %w", err)
	}

	albums := artistResp.Albums.Items
	if len(albums) == 0 {
		fmt.Fprintln(output, "No albums found for this artist.")
		return nil
	}

	// Display album list
	fmt.Fprintln(output, "  #  Album                                                Duration  Quality")
	fmt.Fprintln(output, strings.Repeat("─", 78))

	for i, album := range albums {
		title := album.Title
		if album.Version != "" {
			title += " (" + album.Version + ")"
		}

		dur := formatDuration(album.Duration)
		tag := qualityTag(album.HiresStreamable, album.MaximumBitDepth, album.MaximumSamplingRate)

		maxDisplayWidth := 54
		displayPadded := padRight(title, maxDisplayWidth)
		durPadded := padLeft(dur, 8)

		fmt.Fprintf(output, " %2d  %s %s  [%s]\n", i+1, displayPadded, durPadded, tag)
	}

	// Select album
	sel = readSelection(reader, output, len(albums))
	if sel == -1 {
		return nil
	}
	if sel == 0 {
		fmt.Fprintln(output, "Invalid selection.")
		return nil
	}

	album := albums[sel-1]
	fmt.Fprintln(output)
	return eng.DownloadAlbum(cmd.Context(), album.ID, flagQuality, flagOutputDir)
}

// showVersionInfo displays version information and checks for updates
func showVersionInfo(output io.Writer) {
	// Always show current version
	fmt.Fprintf(output, "\nQobuz DL Go v%s\n", version.Version)

	// Skip update check for dev builds
	if version.Version == "dev" || strings.HasPrefix(version.Version, "dev-") {
		fmt.Fprintln(output, "Skip check for dev version.")
		return
	}

	if err := updater.SetProxy(flagProxy); err != nil {
		return
	}
	result, err := updater.CheckForUpdate(!flagNoCDN)
	if err != nil {
		// Silently ignore update check failures
		return
	}

	if result.HasUpdate {
		fmt.Fprintf(output, "\nUpdate v%s available! Update with:\n", result.LatestVersion)
		fmt.Fprintln(output, "    qobuz-dl-go update")
	}
}

// cleanupOldBinary removes the backup file left by selfupdate after a successful update
func cleanupOldBinary() {
	exePath, err := os.Executable()
	if err != nil {
		return
	}
	// selfupdate renames old binary to: .{filename}.old
	// e.g., qobuz-dl-go.exe -> .qobuz-dl-go.exe.old
	dir := filepath.Dir(exePath)
	name := filepath.Base(exePath)
	oldPath := filepath.Join(dir, "."+name+".old")
	os.Remove(oldPath) // Silently ignore errors
}
