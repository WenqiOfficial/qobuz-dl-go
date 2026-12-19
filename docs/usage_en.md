# 📖 Usage Guide

**English** | [中文](usage.md)

## Full-screen terminal

Run `qobuz-dl-go` or `qobuz-dl-go tui` in an interactive terminal. The menus use Chinese labels. Navigate with the arrow keys and Enter, number keys, or the mouse. Press `Esc` to go back, `F1` for home, and `Q` to quit.

Press `/` to search and Tab to switch between albums, tracks and artists. Select a track or album, then press Enter to queue it. Wide terminals show a queue on the right. Press `F2` to manage tasks, cancel or retry a download, or answer a pending preview prompt. Downloads run inside the app. Quitting with unfinished tasks prompts for confirmation.

The home screen reads the local account. Search and download check your session as needed. After browser, email or token sign-in, choose whether to remember the account. Use `tui --nosave` for a temporary session. The account page can also validate the app credentials and any existing token online.

## 1. Basic Download

Download a track or album by providing the URL or ID:

```bash
# Download an album
./qobuz-dl-go dl https://play.qobuz.com/album/j3wq4jjuhznjb

# Download a single track
./qobuz-dl-go dl https://play.qobuz.com/track/123456
```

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

Use a registered Qobuz app that allows loopback callbacks. In the TUI, choose 账户 → 登录 → 浏览器登录 and enter your App ID and App Secret. If the matching secret is already saved, enter just the App ID. Signing in resumes the pending search or download.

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

Generate shell auto-completion scripts:

```bash
# Bash
./qobuz-dl-go completion bash > /etc/bash_completion.d/qobuz-dl-go

# Zsh
./qobuz-dl-go completion zsh > "${fpath[1]}/_qobuz-dl-go"

# Fish
./qobuz-dl-go completion fish > ~/.config/fish/completions/qobuz-dl-go.fish

# PowerShell
./qobuz-dl-go completion powershell | Out-String | Invoke-Expression
```

## 📂 Configuration Files

The program generates the following files in the same directory:

*   `account.json` stores account details and locally obfuscates passwords, tokens, and app secrets. Older plaintext account files are still supported.
*   `config.json` stores the terminal interface's directory, quality, album concurrency and connection mode when you save defaults in Settings.
