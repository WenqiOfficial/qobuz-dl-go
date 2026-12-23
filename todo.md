# Qobuz-DL Go 功能清单

本页按功能记录实现进度。当前认证与交互分支的合并顺序、下一批工作和验收条件见[分支交付计划](task.md)。

## 🏗️ 基础设施

- [x] 项目初始化 (`go mod init`)
- [x] 目录结构 (`cmd`, `internal/engine`, `internal/api`, `internal/server`)
- [x] 依赖管理 (`cobra`, `echo`, `req/v3`, `mpb`, `go-flac`)

## 🧠 核心引擎

- [x] 认证: 登录及 `AppID/Secret` 自动获取
- [x] API 客户端: 基于 `req/v3` 的客户端，支持 MD5 签名生成
- [x] 下载器: 高性能并发下载 (流式 & 文件)
- [x] 元数据: FLAC Vorbis Comments 标签写入
- [x] 元数据: MP3 ID3v2 标签写入 (github.com/bogem/id3v2/v2)
- [x] 封面: 高质量封面下载与嵌入
- [x] 下载和标签写入完成后生成成品，隔离同名曲目并报告专辑失败
- [x] 代理支持: HTTP/SOCKS5 代理集成
- [x] 配置管理: JSON 配置与账户持久化
- [x] CDN 代理: 支持国内加速访问

## 💻 命令行

- [x] 基于 `cobra` 的命令行界面
- [x] 基于 `mpb` 的进度条
- [x] 交互式认证回退
- [x] 全屏终端、账户菜单、常驻状态栏及后台任务中心
- [x] 中英文界面、系统语言识别和单独保存语言偏好
- [x] Token 登录表单、高级应用凭证、原地纠错、账户中心和在线连接检查
- [ ] 浏览器 OAuth 已接入 CLI 和 TUI，待注册应用实测
- [x] 音质/输出/代理参数
- [x] `--nocdn` 禁用 CDN 代理

## 🌐 Web 服务与界面

- [x] Echo 服务入口和 `/stream/:trackID` 路由
- [ ] 前端实现 (Vue3/React)
- [ ] 搜索和下载队列 API

## 🚀 优化与清理

- [x] 重构 `main.go`
- [x] 修复 FLAC 标签语法错误
- [x] 强制最大质量封面
- [x] 文件名安全字符清理 (sanitize)
- [x] 代码注释整理
- [x] 音质降级回退 (27→7→6→5)
- [x] MIME 类型自动识别文件扩展名
- [x] CJK 字符对齐显示
- [ ] 修复具体缺陷时，为现有用例未覆盖的路径补充验证

---

## 📐 关键实现规范

### 音质 ID 映射

| ID | 格式 | 说明 |
|----|------|------|
| `5` | MP3 320kbps | 有损压缩 |
| `6` | FLAC 16-bit/44.1kHz | CD 品质 (默认) |
| `7` | FLAC 24-bit/96kHz | Hi-Res |
| `27` | FLAC 24-bit/192kHz | 最高音质 |

### CDN 代理域名

| CDN 域名 | 原始域名 | 用途 |
|----------|----------|------|
| `qobuz.wenqi.icu` | `www.qobuz.com` | API 请求 |
| `play-qobuz.wenqi.icu` | `play.qobuz.com` | Web Player / Secrets 获取 |
| `static-qobuz.wenqi.icu` | `static.qobuz.com` | 封面图片 |

### 音质回退逻辑

```
用户请求质量 → 27 → 7 → 6 → 5
             (只向下降级，不向上升级)
```

- 客户端顺序尝试，从请求质量开始向下回退
- 使用服务器返回的 MIME 类型确定实际文件扩展名
- `audio/mpeg` → `.mp3`，`audio/flac` → `.flac`

### 封面下载规范

- 强制使用最大尺寸 (`_max` 后缀)
- CDN 模式下优先使用 `static-qobuz.wenqi.icu`
- CDN 失败自动回退到 `static.qobuz.com`

### Secrets 获取流程

```
1. 请求 play.qobuz.com (或 CDN: play-qobuz.wenqi.icu)
2. 解析 bundle.js URL (正则: (?i)<script[^>]+src=['"]([^'"]*bundle[^'"]*\.js)['"])
3. 下载 bundle.js 并提取 App ID 和 Secrets
4. CDN 失败时自动回退直连
```

### 元数据标签规范

**FLAC (Vorbis Comments)**:
- TITLE, ARTIST, ALBUM, ALBUMARTIST
- TRACKNUMBER, TRACKTOTAL, DISCNUMBER, DISCTOTAL
- DATE, GENRE, DESCRIPTION

**MP3 (ID3v2)**:
- TIT2 (标题), TPE1 (艺术家), TALB (专辑), TPE2 (专辑艺术家)
- TRCK (曲号/总曲数), TPOS (碟号/总碟数)
- TCON (流派), TDRC (日期), TIT3 (描述)
- APIC (封面图片, MIME: image/jpeg)

---

## 📊 与 Python 版本的功能对照

### 🔴 高优先级 (核心功能缺失)

| 功能 | Python 实现 | Go 状态 | 说明 |
|------|------------|---------|------|
| 搜索功能 | `search_by_type()` | ⚠️ 部分实现 | 已支持专辑、曲目和艺术家搜索，剩余播放列表搜索 |
| 播放列表下载 | `get_plist_meta()` | ❌ 未实现 | 下载整个播放列表 |
| 艺术家下载 | `get_artist_meta()` | ❌ 未实现 | 下载艺术家所有专辑 |
| 厂牌下载 | `get_label_meta()` | ❌ 未实现 | 下载厂牌下所有专辑 |
| MP3 标签 | `tag_mp3()` | ✅ 已实现 (ID3v2) | MP3 格式的 ID3 标签写入 |

### 🟡 中优先级 (体验优化)

| 功能 | Python 实现 | Go 状态 | 说明 |
|------|------------|---------|------|
| 交互式选择 | `interactive()` | ✅ 已实现 | 全屏键鼠导航、账户切换、搜索选曲和后台队列 |
| Lucky 模式 | `lucky_mode()` | ❌ 未实现 | 搜索并自动下载第一个结果 |
| 下载数据库 | `db.py` | ❌ 未实现 | SQLite 数据库避免重复下载 |
| 批量文本下载 | `download_from_txt_file()` | ❌ 未实现 | 从文本文件读取 URL 批量下载 |
| 自定义文件名 | `folder_format`/`track_format` | ❌ 未实现 | 可配置的文件夹/文件命名模板 |
| M3U 生成 | `make_m3u()` | ❌ 未实现 | 为播放列表生成 M3U 文件 |

### 🟢 低优先级 (高级功能)

| 功能 | Python 实现 | Go 状态 | 说明 |
|------|------------|---------|------|
| 智能专辑过滤 | `smart_discography_filter()` | ❌ 未实现 | 过滤重复/精选集/现场专辑 |
| 质量降级回退 | `quality_fallback` | ✅ 已实现（客户端顺序回退 + MIME 确定扩展名） | 当请求质量不可用时自动降级并使用实际格式 |
| Last.fm 歌单 | `download_lastfm_pl()` | ❌ 未实现 | 支持 Last.fm 歌单导入 |
| 仅专辑过滤 | `albums_only` | ❌ 未实现 | 忽略单曲和 EP |
| 配置文件重置 | `-r` / `--reset` | ❌ 未实现 | 重新配置账户信息 |
| 多碟专辑 | `Disc N` 子目录 | ⚠️ 部分 | 多碟专辑分目录 (已有 MediaNumber 字段) |
| 配置显示 | `--show-config` | ❌ 未实现 | 显示当前配置 |

### 📝 API 模型

曲目的作曲者、作品名、ISRC、版权，以及专辑的厂牌、曲目数、流派、版权、可播放状态和发行类型均已有字段。专辑附赠资料 `goodies` 仍待实现。[元数据模型](internal/api/models.go)

---

## 🐛 已知问题 & 鲁棒性改进

### ✅ 已修复

- [x] 文件名包含非法字符 → 添加 `sanitizeFilename()` 函数
- [x] MP3 标签写入 → 新增 ID3v2 支持
- [x] 文件扩展名使用 MIME 类型判断 → 质量为 MP3 不再写成 .flac
- [x] 专辑下载并发限制为 1–10 个工作线程
- [x] Token 登录成功后保存会话及其签发绑定，`--nosave` 仅在当前进程使用凭证
- [x] 专辑选曲、任务逐曲详情和独立的试听确认
- [x] 音频中断时刷新地址并在同一任务内续传，失败和取消时清理临时文件
- [x] 高解析度持续中断时，分别确认同录音换版及降级

### ⚠️ 待修复

- [ ] **跨进程续传** 评估临时文件、身份绑定与启动恢复策略
- [ ] **输入验证**: 对用户输入的 URL/ID 进行更严格验证
- [ ] **日志系统**: 使用结构化日志替代 fmt.Printf
- [ ] **Context 取消**: 确保所有长时间操作都响应 context 取消
- [ ] **权限检查**: 写入目录前检查写权限
---

## 🎯 长期功能的建议顺序

1. 扩展资源类型。先接入播放列表搜索和下载，再处理艺术家、厂牌和文本批量任务。
2. 完善下载恢复。先统一任务标识、已完成文件和部分文件的判定，再接入下载记录与跨进程断点续传。
3. 服务端访问策略确定后，再排搜索和下载队列 API 以及对应的 Web 页面。

其余检索、过滤、命名和歌单导出需求见上方功能对照。版本号、标签和发布时间由维护者决定。
