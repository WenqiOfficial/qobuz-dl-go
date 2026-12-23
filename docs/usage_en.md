# 📖 Usage Guide

**English** | [中文](usage.md)

## Full-screen terminal

Run `qobuz-dl-go` or `qobuz-dl-go tui` in an interactive terminal. Navigate with the arrow keys and Enter, number keys, or the mouse. Press `Esc` to go back, `F1` for home, and `Q` to quit.

The interface follows your system language by default. Chinese locales use Simplified Chinese. Other or unknown locales use English. Choose **Settings → Language / 语言** to select **System default**, **简体中文** or **English**. Your choice takes effect immediately and is saved separately in `config.json` next to the executable. Press `Ctrl+L` to redraw the screen.

Press `/` to search and Tab to switch between albums, tracks and artists. Paste an album URL or choose an album from search results to see the track list and playback restrictions.

- All tracks start selected. Use the arrow keys to move and Space, Enter or a mouse click to toggle a track. Press `A` for all or none, `P` to exclude tracks the catalog marks as restricted or preview-only, and `D` to queue your selection. Actual availability is checked when requesting audio.
- Press `F2` and open an album for per-track progress, existing files and playback restrictions. **Task actions** lets you cancel, retry the same selection or choose tracks again. Quitting with pending work asks for confirmation.
- Press `F2` when a preview decision is pending. The default action skips it. Only **Save as [Preview]** saves the excerpt. Esc skips it. Unmarked clips saved by older versions are left untouched.

The home screen reads the local account offline. Search and download check the session when needed. After sign-in, choose **Remember account** to remember the account or **This session only** to use it for this session. The pending action then resumes. Run `tui --nosave` to keep new credentials in memory only.

### Email and password

Choose **Account → Sign in → Email and password**. Enter your email, press Enter to move to the password field, then press Enter again to sign in with automatic app selection. To select an app, press Tab from the password field and Enter to expand **Advanced**. Enter the App ID and optional App Secret, then choose **Verify and sign in**. Passwords and secrets stay masked.

Correcting an app credential keeps your email and password in place. If sign-in rejects the email or password, enter the password again. Editing the email disables automatic reuse of the original account's password.

### Token sign-in

1. Choose **Account → Sign in → Token sign-in**, paste the user token and press Enter. The app tries existing app credentials first and discovers missing credentials automatically.
2. If the token requires a particular app, click **Advanced** or press Tab and Enter. Supply the App ID alone or enter both the App ID and App Secret. A blank secret lets the app reuse a matching local secret. Tokens and secrets stay masked.
3. Tab and Shift+Tab move between fields. Ctrl+U clears the current field. A failed check keeps the inputs and selects the field that needs attention. A rate limit with a server-provided wait time shows a countdown. Press Esc during validation to return to the form.

### Account center

**Saved** means the account exists locally. Choose **Check connection** for online token and app credential results, a masked App ID and the active route. This check never submits a password or writes the account file.

- **Manage app credentials** validates the new app credentials and any current token before applying changes. You can also configure app credentials while signed out. Changes during a temporary session stay in memory.
- **Sign in again** lets you review the app credentials and reuse the current account's saved password, or opens a prefilled token form for a token-only account. **Switch account** starts a fresh sign-in.
- If a custom app check fails, choose **Back to edit** or press Esc to return to the form. **Save anyway** stores the pending app separately and keeps your current session intact. The next interactive email or token sign-in pre-fills those fields. With a complete pending pair, the app signs in first and checks the credentials with that session. Both steps must succeed before the session can replace the current one. With `--nosave`, **Keep this session** keeps the draft in memory only.
- Pending downloads block account switching, app credential changes and sign-out. If the queue pauses for authentication, sign in and resume from the account or task center.

## 1. Basic Download

Pass a track or album URL, or a numeric track ID.

```bash
# Download an album
./qobuz-dl-go dl https://play.qobuz.com/album/j3wq4jjuhznjb

# Download positions 1, 3 and 5 in album order, counting across discs
./qobuz-dl-go dl https://play.qobuz.com/album/j3wq4jjuhznjb --tracks 1,3,5

# Download a single track
./qobuz-dl-go dl https://play.qobuz.com/track/123456
```

The CLI and terminal UI share selection, quality fallback, preview detection and file checks. Albums continue past restricted tracks and report them separately. The CLI only saves an excerpt when you enter `y` or `yes`, and adds `[Preview]` to its filename. Move any conflicting empty file or directory before retrying.

### Interrupted downloads

Press `F2` and open a single track or a track within an album to see the actual quality, bytes received, total size, attempt count and failure reason. The CLI shows these details in its progress and retry messages.

- After an interrupted transfer, the downloader requests a fresh URL for the same quality. It makes up to three attempts per source. It resumes only when the file identifier, total length and byte range match. Otherwise it restarts or stops. Resume applies to the running job only. Cancelling removes the partial file.
- If a high-resolution FLAC keeps cutting out, the downloader may offer another release with the same recording code (ISRC), performer, title, version, duration and quality. Choose **Download from start** to keep the original filename and album tags. Transfer details show the source album. Mastering can vary between releases.
- If no matching release is available, you decline it or the other transfer also cuts out, you can separately approve FLAC 16-bit / 44.1 kHz for the original track. Both prompts default to declining. Enter `y` or `yes` in the CLI to accept. Each change starts a new file. Previews, access denials and rate limits do not trigger either option.

## 2. Sign-in and account status

`login` reads `account.json` next to the executable. On first use, it prompts for an email and password. If a token is saved, it validates the token online and can use the saved password to sign in again when the token expires. `dl` and `search` can also sign in when needed.

```bash
./qobuz-dl-go login
./qobuz-dl-go login --email user@example.com
./qobuz-dl-go login --token "<user-auth-token>" --nosave
```

Passing `--email` always starts a fresh password login, even for the same email. You can supply the password with `--password`. `--email` and `--token` are mutually exclusive. If Qobuz rejects a newly supplied token, the command returns an error. `login --nosave` checks credentials for the current process only. Later commands read the existing account file.

```bash
./qobuz-dl-go status
./qobuz-dl-go auth doctor
./qobuz-dl-go logout
```

`status` reads the local account offline. It reports a saved token, an email and password available for sign-in, or a signed-out state. Run `auth doctor` to check whether Qobuz still accepts the token.

`logout` clears the local email, password, user ID, token, and its issuing app binding. It preserves the App ID, App Secret, and saved player script fingerprint. Repeating `logout` succeeds without writing. `logout --nosave` returns an error because signing out requires a local write. Both `status` and `logout` skip update checks.

### Browser sign-in (OAuth)

Use a registered Qobuz app that allows loopback callbacks. In the TUI, choose **Account → Sign in → Browser sign-in · OAuth** and enter your App ID and App Secret. If the matching secret is already saved, enter just the App ID. Signing in resumes the pending search or download.

For the CLI, set `QOBUZ_OAUTH_APP_ID` and `QOBUZ_OAUTH_APP_SECRET`, then run `qobuz-dl-go login --oauth`. Explicit `--app-id` and `--app-secret` take precedence. Omit `--email`, `--password` and `--token`. Add `--nosave` for a temporary check.

- The default callback is `http://127.0.0.1:<ephemeral-port>/oauth/callback/<random-value>`. For a fixed registration, set `QOBUZ_OAUTH_REDIRECT_URL` to the registered address, for example `http://127.0.0.1:8765/oauth/callback`. A fixed callback requires the provider to echo `state`.
- If your app has a separate exchange key, set `QOBUZ_OAUTH_PRIVATE_KEY`. The app submits the code and key once directly to Qobuz, respecting `--proxy`. Token validation and ordinary API requests use the built-in reverse proxy by default. Use `--noproxy` to disable it.
- Complete authorization in the default browser on the same computer within five minutes. Press Esc in the TUI or Ctrl+C in the CLI to cancel. Failure or cancellation leaves the saved account intact.

Local fixtures cover this flow. Live compatibility depends on the app registration and Qobuz authorization service.

## 3. Download Quality

Use `-q` or `--quality` to specify audio quality:

*   `5`: MP3 320kbps
*   `6`: FLAC Lossless (16-bit / 44.1kHz) **(Default)**
*   `7`: FLAC 24-bit / 96kHz
*   `27`: FLAC 24-bit / 192kHz (Highest quality)

```bash
# Download in highest quality
./qobuz-dl-go dl <url> -q 27
```

## 4. Proxy Settings

The program automatically uses proxy settings from system environment variables (`HTTP_PROXY`, `HTTPS_PROXY`, `ALL_PROXY`).

You can also manually specify a proxy with `--proxy`:

```bash
# HTTP Proxy
./qobuz-dl-go dl <url> --proxy http://127.0.0.1:7890

# SOCKS5 Proxy
./qobuz-dl-go dl <url> --proxy socks5://127.0.0.1:1080
```

## 5. CDN Acceleration

CDN acceleration is enabled by default for Chinese mainland access. To disable:

```bash
./qobuz-dl-go dl <url> --nocdn
```

## 6. Search

Use the `search` command to search and download:

```bash
# Search albums (default)
./qobuz-dl-go search "Mili"

# Search tracks
./qobuz-dl-go search "world.execute(me)" -T track

# Search artists
./qobuz-dl-go search "Mili" -T artist
```

Search results are displayed as an interactive list. Select an item to download. You can set download preferences such as quality and proxy in advance.

## 7. Concurrent Downloads

Use `--threads` or `-n` to set the number of concurrent download threads (default 3, max 10):

```bash
./qobuz-dl-go dl <url> -n 5
```

## 8. Other Options

*   `--output`, `-o`: Specify output directory (defaults to current directory).
*   `--threads`, `-n`: Number of concurrent download threads (1-10, default 3).
*   `--nosave`: Don't save credentials to local `account.json`.
*   `--nocdn`: Disable CDN acceleration, connect directly to Qobuz servers.
*   `--noproxy`: Disable the built-in reverse proxy, equivalent to `--nocdn`; `--proxy` still configures your own transport proxy.
*   `--app-id`, `--app-secret`: Manually specify App ID and Secret (usually not needed - auto-fetched).

Scripts can read online diagnostics as JSON.

```bash
./qobuz-dl-go auth doctor --json
```

`auth doctor` is read-only: it does not submit a password or rewrite
`account.json`.
When available, the `bundle` diagnostic shows the SHA-256 of the player script
and whether it was observed this run or loaded from the saved account.
With `--json`, stdout contains a single JSON array on both success and failure.
On HTTP 429, the error detail includes the wait time supplied by the server.

## 9. Auto Update

Check and update to the latest version:

```bash
./qobuz-dl-go update
```

## 10. Shell Completion

Run the command for your shell. The app writes the named file in the current directory.

```bash
./qobuz-dl-go completion bash        # qobuz-dl-go.bash
./qobuz-dl-go completion zsh         # _qobuz-dl-go
./qobuz-dl-go completion fish        # qobuz-dl-go.fish
./qobuz-dl-go completion powershell  # qobuz-dl-go.ps1
```

## 📂 Configuration Files

The app stores these files next to the executable.

*   `account.json` stores account details and locally obfuscates passwords, tokens, and app secrets. Older plaintext account files are still supported.
*   `config.json` stores the `language` preference (`auto`, `zh-CN` or `en`). It also records the terminal interface's directory, quality, album concurrency and connection mode when you save defaults in Settings.
