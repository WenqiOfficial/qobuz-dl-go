# 📖 使用指南

[English](usage_en.md) | **中文**

## 全屏终端

在交互式终端运行 `qobuz-dl-go` 或 `qobuz-dl-go tui`。方向键和 Enter、数字键、鼠标均可选取菜单。按 `Esc` 返回，`F1` 回到首页，`Q` 退出。

界面默认跟随系统语言。中文环境使用简体中文，其他环境和无法识别的语言使用英文。在「设置 → 语言 / Language」选择「跟随系统」、简体中文或 English。选择后会立即切换，并单独写入程序旁的 `config.json`，无需再保存默认设置。按 `Ctrl+L` 可重绘当前界面。

按 `/` 搜索，用 Tab 切换专辑、单曲和艺人。选中曲目或专辑后按 Enter 确认下载。宽屏右侧显示队列，窄屏可从底栏进入任务中心。按 `F2` 查看任务、取消或重试，遇到待确认的试听片段时按 `F2` 决定下载或跳过。下载在当前进程内运行，退出时会提示取消未完成的任务。

首页离线读取本地账户。首次搜索或下载时会验证登录状态。登录成功后选择「记住此账户」或「仅本次使用」，程序会继续刚才的操作。`tui --nosave` 只在当前窗口使用新凭证。

### 邮箱和密码

在「账户 → 登录 → 邮箱和密码」输入邮箱，按 Enter 切到密码。默认使用自动选择的应用凭证，输入密码后按 Enter 即可登录。要指定应用，从密码框按 Tab 再按 Enter 展开「高级选项」，填写 App ID 和可选的 App Secret，选择「验证并登录」。密码和密钥始终遮挡。

应用凭证出错时可原地修改，已填的邮箱和密码会保留。邮箱或密码被拒绝时需重新输入密码。切换邮箱不会自动沿用另一个账户的已保存密码。

### Token 登录

1. 在「账户 → 登录 → Token 登录」粘贴 User Token，按 Enter 验证。默认优先使用本机已有的应用凭证，缺失时自动获取。
2. Token 需要指定应用时，点「高级选项」或按 Tab 再按 Enter。可单填 App ID，也可填完整的 App ID 和 App Secret。留空密钥会优先使用匹配的本地密钥。Token 和密钥始终遮挡。
3. 用 Tab 或 Shift+Tab 切换字段，Ctrl+U 清空当前输入。验证失败会保留输入并选中出错字段。限流时显示服务端给出的等待时间。验证中按 Esc 回到表单。

### 账户中心

「已保存」表示存在本地登录记录。选择「检查连接」可在线查看 Token 和应用凭证的验证结果、脱敏的 App ID 和连接方式。检查不会提交密码或写入账户文件。

- 「管理应用凭证」先验证新凭证和当前 Token，通过后才可应用。未登录时也能单独配置应用凭证。临时会话中的修改仅在当前窗口有效。
- 「重新登录」可沿用本账户的已保存密码，也可修改应用凭证后再确认，只有 Token 时打开可替换的 Token 表单。「切换账户」重新选择登录方式。
- 自定义凭证验证失败时，选择「返回修改」或按 Esc 保留原表单。选择「仍然保存」会单独保存待验证的凭证，不影响当前会话。下次在终端界面用邮箱或 Token 登录时会自动填入。若使用保存的完整组合，程序会先登录，再用新会话检查应用凭证。两步都成功后才能应用。使用 `--nosave` 时可选择「仅本次保留」。
- 有待处理的下载时，切换账户、修改应用凭证和退出登录会暂时锁定。任务因登录过期暂停时，可从账户中心或任务中心登录并继续。

## 1. 基础下载

传入单曲或专辑链接，也可以直接输入单曲 ID。

```bash
# 下载专辑
./qobuz-dl-go dl https://play.qobuz.com/album/j3wq4jjuhznjb

# 下载单曲
./qobuz-dl-go dl https://play.qobuz.com/track/123456
```

## 2. 登录与账户状态

`login` 读取可执行文件同目录的 `account.json`。首次登录时按提示输入邮箱和密码。已有 Token 时，程序会先在线验证，过期后可用已保存的密码重新登录。`dl` 和 `search` 也可以在需要时登录。

```bash
./qobuz-dl-go login
./qobuz-dl-go login --email user@example.com
./qobuz-dl-go login --token "<user-auth-token>" --nosave
```

显式传入 `--email` 总会触发密码登录，包括同一邮箱。可以用 `--password` 提供密码。`--email` 与 `--token` 互斥。新传入的 Token 被拒绝时，命令返回错误。`login --nosave` 仅在当前进程验证凭证，后续命令仍读取原有账户文件。

```bash
./qobuz-dl-go status
./qobuz-dl-go auth doctor
./qobuz-dl-go logout
```

`status` 离线读取账户文件，显示本机已保存 Token、已保存可用于登录的邮箱和密码，或已退出。要确认 Qobuz 是否仍接受 Token，运行 `auth doctor`。

`logout` 在本机清除邮箱、密码、用户 ID、Token 及其签发绑定，保留应用的 App ID、App Secret 和播放器脚本指纹。重复退出会直接成功并跳过写入。`logout --nosave` 会报错，因为退出需要写入账户文件。`status` 和 `logout` 都跳过更新检查。

### 浏览器登录（OAuth）

需要已注册的 Qobuz 应用，且应用允许本机回调。在「账户 → 登录 → 浏览器登录」中输入 App ID 和 App Secret。已有匹配的密钥时只需输入 App ID。授权结束后会继续刚才的搜索或下载。

命令行可设置 `QOBUZ_OAUTH_APP_ID` 和 `QOBUZ_OAUTH_APP_SECRET`，再运行 `qobuz-dl-go login --oauth`。显式的 `--app-id` 和 `--app-secret` 优先。与 `--email`、`--password`、`--token` 互斥。可用 `--nosave` 临时验证。

- 默认回调使用 `http://127.0.0.1:<临时端口>/oauth/callback/<随机值>`。如应用登记了固定地址，设置 `QOBUZ_OAUTH_REDIRECT_URL`，例如 `http://127.0.0.1:8765/oauth/callback`。固定回调要求授权方原样返回 `state`。
- 应用另有兑换密钥时，通过 `QOBUZ_OAUTH_PRIVATE_KEY` 提供。程序只向 Qobuz 直接提交一次授权码和兑换密钥，支持 `--proxy`。后续 Token 验证和普通 API 请求默认走内置反代，添加 `--noproxy` 可关闭。
- 请在同一台电脑的默认浏览器内完成授权。等待上限为 5 分钟。按 Esc 返回，命令行按 Ctrl+C 取消。取消或授权失败会保留原账户。

该流程已通过本地模拟验证。实际可用性仍取决于应用登记的回调和 Qobuz 授权接口。

## 3. 下载质量

使用 `-q` 或 `--quality` 参数指定音质：

*   `5`: MP3 320kbps
*   `6`: FLAC Lossless (16-bit / 44.1kHz) **(默认)**
*   `7`: FLAC 24-bit / 96kHz
*   `27`: FLAC 24-bit / 192kHz (最高音质)

```bash
# 下载最高音质
./qobuz-dl-go dl <url> -q 27
```

## 4. 代理设置

程序会自动使用系统环境变量中的代理设置（`HTTP_PROXY`、`HTTPS_PROXY`、`ALL_PROXY`）。

也可以通过 `--proxy` 参数手动指定代理：

```bash
# HTTP 代理
./qobuz-dl-go dl <url> --proxy http://127.0.0.1:7890

# SOCKS5 代理
./qobuz-dl-go dl <url> --proxy socks5://127.0.0.1:1080
```

## 5. CDN 加速

默认启用 CDN 加速，优化国内访问速度。如需禁用：

```bash
./qobuz-dl-go dl <url> --nocdn
```

## 6. 搜索功能

使用 `search` 命令进行搜索并下载：

```bash
# 搜索专辑（默认）
./qobuz-dl-go search "Mili"

# 搜索单曲
./qobuz-dl-go search "world.execute(me)" -T track

# 搜索艺术家
./qobuz-dl-go search "Mili" -T artist
```

搜索结果会以交互式列表呈现，选择后自动下载。可提前通过下载质量和代理参数设置下载偏好。

### 试听确认

单曲、专辑和搜索下载会比较曲目时长和音频响应时长。完整短曲通常无需确认。如果一首 3 分钟的歌只返回 30 秒，程序会在写入音频前询问一次。命令行输入 `y` 或 `yes` 继续，按回车或输入结束会跳过该曲，专辑中的其他曲目继续下载。全屏界面按 `F2` 处理。

## 7. 并发下载

使用 `--threads` 或 `-n` 参数设置并发下载线程数（默认 3，最大 10）：

```bash
./qobuz-dl-go dl <url> -n 5
```

## 8. 其他选项

*   `--output`, `-o`: 指定输出目录（默认为当前目录）。
*   `--threads`, `-n`: 并发下载线程数（1-10，默认 3）。
*   `--nosave`: 不将本次登录的凭证保存到本地 `account.json`。
*   `--nocdn`: 禁用 CDN 加速，直连 Qobuz 服务器。
*   `--noproxy`: 禁用内置反向代理，等价于 `--nocdn`；`--proxy` 仍用于指定用户自己的传输代理。
*   `--app-id`, `--app-secret`: 手动指定 App 已知的 ID 和密钥（通常不需要，程序会自动获取）。

脚本可以读取在线诊断结果。

```bash
./qobuz-dl-go auth doctor --json
```

`auth doctor` 只读检查 App ID/Secret 与 Token，不会提交密码或改写 `account.json`。
诊断结果中的 `bundle` 项会标明播放器脚本的 SHA-256 来自本次请求还是上次保存的记录。
`--json` 的标准输出是单个 JSON 数组，诊断成功或失败时都可直接交给脚本解析。
遇到 HTTP 429 时，如果服务端提供了等待时间，错误详情会显示需要等待多久。

## 9. 自动更新

检查并更新到最新版本：

```bash
./qobuz-dl-go update
```

## 10. Shell 补全

选择对应的命令。程序直接将脚本写入当前目录，文件名见右侧注释。

```bash
./qobuz-dl-go completion bash        # qobuz-dl-go.bash
./qobuz-dl-go completion zsh         # _qobuz-dl-go
./qobuz-dl-go completion fish        # qobuz-dl-go.fish
./qobuz-dl-go completion powershell  # qobuz-dl-go.ps1
```

## 📂 配置文件

配置和账户文件保存在可执行文件所在的目录。

*   `account.json` 保存账户信息，其中的密码、Token 和 App Secret 会在本地混淆。旧版明文账户文件可以继续使用。
*   `config.json` 的 `language` 可为 `auto`、`zh-CN` 或 `en`。在设置页选择「保存为默认设置」后，记录终端界面的下载目录、音质、专辑并发数和连接方式。
