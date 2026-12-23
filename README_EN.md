# Qobuz-DL Go

**English** | [中文](README.md)

[![Go Version](https://img.shields.io/github/go-mod/go-version/WenqiOfficial/qobuz-dl-go?style=flat-square)](https://go.dev/)
[![Release](https://img.shields.io/github/v/release/WenqiOfficial/qobuz-dl-go?style=flat-square&color=blue)](https://github.com/WenqiOfficial/qobuz-dl-go/releases/latest)
[![License](https://img.shields.io/github/license/WenqiOfficial/qobuz-dl-go?style=flat-square)](LICENSE)
[![Go Report Card](https://goreportcard.com/badge/github.com/WenqiOfficial/qobuz-dl-go?style=flat-square)](https://goreportcard.com/report/github.com/WenqiOfficial/qobuz-dl-go)
[![Downloads](https://img.shields.io/github/downloads/WenqiOfficial/qobuz-dl-go/total?style=flat-square&color=green)](https://github.com/WenqiOfficial/qobuz-dl-go/releases)

Search Qobuz and download tracks or albums from your terminal. Keep browsing while the sidebar and status bar show download progress.

**[Download the latest release](https://github.com/WenqiOfficial/qobuz-dl-go/releases/latest)** · [Usage guide](docs/usage_en.md) · [Account settings](docs/usage_en.md#account-center) · [Report an issue](https://github.com/WenqiOfficial/qobuz-dl-go/issues)

![English home screen with the download queue and current album progress](docs/images/home-en.png)

## Get started

1. Choose the Windows, macOS or Linux archive for your processor (AMD64 or ARM64). Extract it to a writable folder.
2. Open a terminal in that folder. Run `.\qobuz-dl-go.exe` on Windows or `./qobuz-dl-go` on macOS and Linux.
3. Press `/` to search or select **Download** to paste a link. Sign in when prompted. The app then resumes your search or download.

**Language** follows the system by default. Chinese locales use Simplified Chinese. Other locales use English. Choose **Settings → Language / 语言** to change and save your preference immediately. From the Chinese home screen, press `4` → `5` → `3` for English.

| Action | Shortcut |
| --- | --- |
| Select an item | Arrow keys and `Enter`, a number key or a click |
| Search albums, tracks or artists | `/` to open, `Tab` to switch |
| View the queue, retry or cancel | `F2` |
| Go back or return home | `Esc` or `F1` |
| Redraw the screen | `Ctrl+L` |
| Quit | `Q` |

## Account and downloads

![Account details with saved session status, online checks and connection mode](docs/images/account-en.png)

*Both previews show the terminal interface rendered with a sample account and queue.*

- **Sign-in** accepts an email and password or a user token. Open **Advanced** to specify an App ID and an optional App Secret. [Browser sign-in](docs/usage_en.md#browser-sign-in-oauth) requires a registered app.
- **Connection** checks are available under **Account → Check connection**. The home screen reads local data offline. Use `--noproxy` to disable the built-in reverse proxy. Set a separate transport proxy with `--proxy`.
- **Audio** options include MP3 at 320 kbps and FLAC from 16-bit to 24-bit / 192 kHz, subject to availability and account access. Downloads include metadata and available artwork. Choose 1–10 concurrent tracks per album.
- **Local data** lives in `config.json` and `account.json` next to the executable. Passwords, tokens and secrets are reversibly obfuscated. Keep the account file private. Use `qobuz-dl-go tui --nosave` to keep new credentials in memory.

## Command line

```bash
./qobuz-dl-go login
./qobuz-dl-go status
./qobuz-dl-go search "Mili"
./qobuz-dl-go dl https://play.qobuz.com/album/j3wq4jjuhznjb -q 6
./qobuz-dl-go auth doctor
./qobuz-dl-go --help
```

Use `status` to read the local account, `auth doctor` to check the connection online and `logout` to clear local sign-in details. Run `serve --help` for streaming server options.

## Build from source

Requires [Go 1.25.5 or later](https://go.dev/dl/).

```bash
git clone https://github.com/WenqiOfficial/qobuz-dl-go.git
cd qobuz-dl-go
go build -o qobuz-dl-go ./cmd/qobuz-dl
```

## Disclaimer

This project is for technical research and educational purposes only. Do not use for copyright infringement or commercial purposes. Users are solely responsible for any legal consequences arising from the use of this project. Please support legitimate music.

## Acknowledgments

This project uses or references the following open-source projects and libraries:

*   [qobuz-dl (Python)](https://github.com/vitiko98/qobuz-dl) - Python-based Qobuz downloader
*   [tcell](https://github.com/gdamore/tcell) - Terminal screen and input handling
*   [Cobra](https://github.com/spf13/cobra) - Library for building CLI applications
*   [Echo](https://github.com/labstack/echo) - High-performance, minimalist Go web framework
*   [Req](https://github.com/imroc/req) - Simple and elegant Go HTTP client
*   [Go-Flac](https://github.com/go-flac/go-flac) - FLAC audio decoding library

## Contributing

Contributions of any kind are welcome! Whether it's reporting issues, suggesting features, or submitting code improvements, we appreciate it. Please follow these steps:

1.  Fork this repository.
2.  Create a new branch: `git checkout -b feature/your-feature-name`
3.  Commit your changes: `git commit -m 'Add some feature'`
4.  Push to the branch: `git push origin feature/your-feature-name`
5.  Submit a Pull Request.

Please run `go fmt` before submitting code to maintain consistent code style.

## Star History

<a href="https://star-history.com/#WenqiOfficial/qobuz-dl-go&Date">
 <picture>
   <source media="(prefers-color-scheme: dark)" srcset="https://api.star-history.com/svg?repos=WenqiOfficial/qobuz-dl-go&type=Date&theme=dark" />
   <source media="(prefers-color-scheme: light)" srcset="https://api.star-history.com/svg?repos=WenqiOfficial/qobuz-dl-go&type=Date" />
   <img alt="Star History Chart" src="https://api.star-history.com/svg?repos=WenqiOfficial/qobuz-dl-go&type=Date" />
 </picture>
</a>

## License

This project is licensed under the GPL v3 License. See the [LICENSE](LICENSE) file for details.

## Support Me

This project uses a self-hosted CDN. If you find it helpful, consider buying me a coffee to support CDN maintenance:

- [Afdian](https://afdian.com/a/wenqiofficial)
- [Donate](https://blog.wenqi.icu/donate)
