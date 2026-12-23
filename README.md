# Qobuz-DL Go

[English](README_EN.md) | **中文**

[![Go Version](https://img.shields.io/github/go-mod/go-version/WenqiOfficial/qobuz-dl-go?style=flat-square)](https://go.dev/)
[![Release](https://img.shields.io/github/v/release/WenqiOfficial/qobuz-dl-go?style=flat-square&color=blue)](https://github.com/WenqiOfficial/qobuz-dl-go/releases/latest)
[![License](https://img.shields.io/github/license/WenqiOfficial/qobuz-dl-go?style=flat-square)](LICENSE)
[![Go Report Card](https://goreportcard.com/badge/github.com/WenqiOfficial/qobuz-dl-go?style=flat-square)](https://goreportcard.com/report/github.com/WenqiOfficial/qobuz-dl-go)
[![Downloads](https://img.shields.io/github/downloads/WenqiOfficial/qobuz-dl-go/total?style=flat-square&color=green)](https://github.com/WenqiOfficial/qobuz-dl-go/releases)

在终端里搜索 Qobuz、下载单曲或专辑。下载时可以继续浏览，底栏和右侧队列会同步显示进度。

**[下载最新版](https://github.com/WenqiOfficial/qobuz-dl-go/releases/latest)** · [使用指南](docs/usage.md) · [登录与账户](docs/usage.md#账户中心) · [反馈问题](https://github.com/WenqiOfficial/qobuz-dl-go/issues)

![中文首页，右侧是后台下载队列，底栏显示当前专辑进度](docs/images/home-zh-CN.png)

## 第一次使用

1. 下载适用于 Windows、macOS 或 Linux 的压缩包，按处理器选择 AMD64 或 ARM64。解压到可写目录。
2. 在该目录打开终端。Windows 运行 `.\qobuz-dl-go.exe`，macOS 和 Linux 运行 `./qobuz-dl-go`。
3. 按 `/` 搜索，或选「下载」粘贴链接。首次需要联网时按提示登录，验证成功后会继续刚才的操作。

**语言** 默认跟随系统。中文系统显示简体中文，其余显示英文。在「设置 → 语言 / Language」里切换，立即生效并自动保存。英文界面可按 `4` → `5` → `2` 切回简体中文。

| 操作 | 快捷键 |
| --- | --- |
| 选择和确认 | 方向键、`Enter`，也可按数字或点击 |
| 搜索并切换专辑、单曲、艺人 | `/` 打开，`Tab` 切换 |
| 查看队列、重试或取消任务 | `F2` |
| 返回上一级或首页 | `Esc`、`F1` |
| 重绘界面 | `Ctrl+L` |
| 退出 | `Q` |

## 账户和下载

![账户中心显示本地保存状态、在线验证结果和连接方式](docs/images/account-zh-CN.png)

*两张预览图均从实际终端界面渲染，使用示例账户和任务。*

- **账户** 可用邮箱和密码或 User Token 登录。需要指定应用时，展开「高级选项」填写 App ID 和可选的 App Secret。[浏览器登录](docs/usage.md#浏览器登录oauth) 需要已注册的应用。
- **连接** 首页离线读取本地账户。在「账户 → 检查连接」中验证 Token 和应用凭证。默认使用内置反代，`--noproxy` 可关闭，`--proxy` 独立指定传输代理。
- **音质** 支持 MP3 320 kbps、FLAC 16 位和最高 24 位 / 192 kHz。实际音质取决于音源和账户权限。下载时写入曲目信息和可用封面，专辑可设 1–10 路并发。
- **本地文件** `config.json` 和 `account.json` 位于程序旁。密码、Token 和密钥采用可逆混淆，请妥善保管账户文件。运行 `qobuz-dl-go tui --nosave` 可仅在本次会话中使用新凭证。

## 命令行

```bash
./qobuz-dl-go login
./qobuz-dl-go status
./qobuz-dl-go search "Mili"
./qobuz-dl-go dl https://play.qobuz.com/album/j3wq4jjuhznjb -q 6
./qobuz-dl-go auth doctor
./qobuz-dl-go --help
```

`status` 只读本地记录，`auth doctor` 在线检查连接，`logout` 清除本机登录记录。运行 `serve --help` 可查看流媒体服务选项。

## 从源码构建

需要 [Go 1.25.5 或更高版本](https://go.dev/dl/)。

```bash
git clone https://github.com/WenqiOfficial/qobuz-dl-go.git
cd qobuz-dl-go
go build -o qobuz-dl-go ./cmd/qobuz-dl
```

## 免责声明

本项目仅供技术研究和教育用途。请勿用于侵犯版权或商业用途。使用本项目所产生的任何法律后果由使用者自行承担。请支持正版音乐。

## 感谢项目

本项目使用或参考了以下开源项目和库，感谢：

*   [qobuz-dl (Python)](https://github.com/vitiko98/qobuz-dl) - 使用 Python 语言的 Qobuz 下载器
*   [tcell](https://github.com/gdamore/tcell) - 终端绘制和键鼠输入
*   [Cobra](https://github.com/spf13/cobra) - 用于构建命令行应用的库
*   [Echo](https://github.com/labstack/echo) - 高性能、极简的 Go Web 框架
*   [Req](https://github.com/imroc/req) - 简洁易用的 Go HTTP 客户端
*   [Go-Flac](https://github.com/go-flac/go-flac) - FLAC 音频解码库

## 贡献指南

欢迎任何形式的贡献！无论是报告问题、提出功能请求，还是提交代码改进，都非常感谢。请遵循以下步骤：
1.  Fork 本仓库。

2.  创建新分支：`git checkout -b feature/your-feature-name`

3.  提交更改：`git commit -m 'Add some feature'`

4.  推送到分支：`git push origin feature/your-feature-name`

5.  提交 Pull Request。

请确保在提交代码前运行 `go fmt` 以保持代码风格一致。

## Star

<a href="https://star-history.com/#WenqiOfficial/qobuz-dl-go&Date">
 <picture>
   <source media="(prefers-color-scheme: dark)" srcset="https://api.star-history.com/svg?repos=WenqiOfficial/qobuz-dl-go&type=Date&theme=dark" />
   <source media="(prefers-color-scheme: light)" srcset="https://api.star-history.com/svg?repos=WenqiOfficial/qobuz-dl-go&type=Date" />
   <img alt="Star History Chart" src="https://api.star-history.com/svg?repos=WenqiOfficial/qobuz-dl-go&type=Date" />
 </picture>
</a>

## 许可证

本项目采用 GPL v3 许可证。详情请参阅 [LICENSE](LICENSE) 文件。

## 赞助我

项目中使用了个人自建CDN，如果觉得这个项目对你有帮助，可以考虑用一杯咖啡支持一下CDN的维护：

- [爱发电](https://afdian.com/a/wenqiofficial)

- [投喂窗](https://blog.wenqi.icu/donate)
