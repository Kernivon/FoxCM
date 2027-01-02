# FoxCM 3.2.2

FoxCM 是一个使用 Go + Gin 构建的轻量视频分享站：支持投稿与播放、搜索、点赞、收藏、分享、弹幕、狐币签到与投币、个人主页，以及带统计、编辑和存储管理能力的后台。上传者可以编辑或删除自己的作品，管理员保留全站管理权限。账号认证统一交给 [Cdifit](https://docs.cdifit.com)（密码登录、两步验证、OAuth），站点本身不保存用户密码。

## 主要能力

- **Cdifit 登录**：邮箱密码登录；`code=203` 时进入两步验证；配置 OAuth 应用后可使用带 PKCE 的授权码登录。Cdifit 的 access/refresh token 随会话保存在服务端 SQLite 的 `sessions` 表中，不写入浏览器 Cookie；会话默认 7 天过期，登录成功后轮换会话 ID。用户头像直接使用 Cdifit 头像接口 `GET {CDIFIT_BASE_URL}/api/v4/user/avatar/{user_id}`，浏览器直连 Cdifit 加载，FoxCM 不代理、不缓存头像图片，也不依赖登录响应中的 `avatar` 或用户信息中的 `picture` 字段。密码登录与用户信息请求遇到瞬时连接中断（如 `EOF`、连接重置）会自动重试，一次性验证码和 OAuth 授权码不会重放。
- **统一媒体存储**：视频与封面共用一套 WebDAV 配置（一个地址、账号、根目录），分别存放在 `视频根目录/videos/` 与 `视频根目录/covers/` 下。上传采用流式转发；视频播放优先使用 WebDAV 公开下载直链，直链不可用或未配置时自动回退到站点代理（完整透传 Range 断点续播）；封面通过站点代理读取。删除视频时同步清理远端或本地文件。
- **本地回退**：WebDAV 未启用时，媒体保存在 `静态目录/uploads/`；启用后新上传写入 WebDAV。历史视频按自身的存储类型读取。
- **互动与收藏**：登录用户可以点赞视频、收藏或取消收藏；个人主页提供“我的收藏”入口，`/favorites` 集中展示已收藏作品，视频列表支持按收藏数排序。
- **创作者管理**：上传者可在播放页或个人主页进入编辑页，修改标题、分类和简介，或经确认后删除自己的视频；删除会同步清理视频与封面文件。其他普通用户无权编辑或删除，管理员保留管理权限。
- **分享**：播放页提供分享弹窗，可复制视频链接、复制标题和链接、调用系统分享，或打开 QQ、微博分享页。
- **弹幕**：登录用户可在播放页实时发送彩色弹幕（滚动或顶部停留），可切换显示、查看弹幕列表并删除自己发送的弹幕；视频上传者与管理员可删除该视频下的任意弹幕。弹幕随视频按时间轴展示，并适配 ArtPlayer 网页全屏。新弹幕与删除通过 SSE（`GET /api/videos/:filename/events`）实时推送，浏览器不支持 EventSource 时自动退回 15 秒轮询。
- **搜索**：按标题、简介、上传者与分类检索；优先使用 SQLite FTS5 全文索引，运行环境缺少 FTS5 时自动回退到 LIKE 子串匹配，结果每页 24 条。
- **播放体验**：自动记录观看进度并在 `/history` 续播；播放页提供相关推荐、播放列表（`/playlists`，可公开或私密）、评论回复与消息中心（`/notifications`，通过 SSE 实时刷新未读徽章）。
- **内容审核**：用户可举报视频、评论与弹幕；播放页与评论、弹幕输入会经过后台可配置的敏感词过滤；上传视频时若系统有 `ffprobe`，会按后台配置检查时长、最大宽度与最大高度。
- **SEO 与 PWA**：播放页输出 canonical、Open Graph、Twitter Card 与 `og:image`，并提供 `/oembed`、`/sitemap.xml`、`/rss.xml`、`/robots.txt`、PWA manifest 与 Service Worker（离线缓存静态外壳）。
- **狐币**：每位用户拥有狐币余额，每日签到领取随机奖励并记录连续签到；观看者可为他人视频投币，每个视频限投一次，费用由后台配置并计入创作者余额；后台支持金币配置与流水的查看、搜索和筛选。
- **后台管理**：概览统计；用户搜索、角色调整、狐币调整、受保护的删除；视频搜索、分类/标题/简介编辑、存储位置展示与删除；评论列表与删除；站点标题；WebDAV 配置、公开下载前缀与连接测试；金币发放配置与余额流水；“内容审核”标签页处理视频/评论/弹幕举报（已处理/驳回）、搜索并删除弹幕、配置敏感词与上传媒体限制（最长时长秒数、最大宽度、最大高度）。
- **统一前端**：`static/css/app.css` 提供统一的平面化样式、亮/暗色主题与组件样式；移动端使用 2 列视频网格与后台卡片式数据列表；`static/js/app.js` 通过全局 `window.FoxCM` 客户端统一封装 Ajax、CSRF、错误提示和加载态，编辑、删除、退出等表单异步提交；`static/js/features.js` 提供历史续播进度、播放列表、通知中心、相关推荐、举报弹窗与后台内容审核；视频封面启用原生懒加载；CSS/JS 与播放器资源按版本号缓存，升级后立即失效旧资源。
- **配置文件**：程序自动读取 `config.env`，支持环境变量覆盖，也可通过 `FOXCM_CONFIG` 指定任意路径。
- **安全与稳定性**：会话持久化在 SQLite（Signed Cookie、登录后轮换、重启后仍有效）、CSRF 校验、登录/2FA 限流、全站令牌桶限流（读接口、SSE 重连与写接口均受保护，登录用户按账号、匿名按 IP；静态资源、媒体流与健康检查豁免）、管理员权限校验、上传大小/类型/FFprobe 时长分辨率检查、CSP 等安全响应头；提供 `/healthz` 健康探针与 SQLite `VACUUM INTO` 在线备份。

## 快速开始

要求 Go 1.27+（以 `go.mod` 为准）。

```bash
go mod download
go run ./cmd/foxcm -version
go test ./...
go run ./cmd/foxcm
```

程序会自动读取当前目录下的 `config.env`，默认监听 `http://localhost:6544`，结构化数据保存在 `./data/foxcm.db`（SQLite），上传文件回退保存在 `./static/uploads`。静态资源与模板随仓库和发行包提供，无需额外构建前端。源码目录中若不存在 `./templates`，页面会改用编译进程序的内嵌模板；发行包仍会把模板放到根目录 `templates/`，便于部署后直接修改。

> 环境变量优先级高于 `config.env`，例如 PowerShell 中可临时覆盖：`$env:FOXCM_ADDR='127.0.0.1:6544'; go run ./cmd/foxcm`。配置项名称和说明见仓库中的 [`config.env`](./config.env)。

首次通过 Cdifit 登录且系统里没有管理员时，该账号会自动成为管理员。也可以在登录前设置 `FOXCM_ADMIN_EMAILS`（逗号分隔）指定管理员邮箱；已存在的账号不会被重复创建。Cdifit 账号使用对方返回的不可变用户标识关联本地资料：密码登录响应为 `data.user.id`，用户信息响应为 `sub`；如果部署额外返回了 `cdifit_id`，则优先使用该字段。不会使用用户名、邮箱、数字行号或本地自行解码的 JWT claim 作为用户身份。缺少这些标识字段的登录会被拒绝。

## 配置

进程级配置来自 `config.env` 或环境变量，优先级为：**进程环境变量 → `FOXCM_CONFIG` 指定的文件 → 当前目录 `config.env` → 可执行文件同目录 `config.env`**。加载配置文件后，配置中以相对路径书写的目录会相对于该配置文件所在目录解析，因此可在任意工作目录启动发行包。

| 变量 | 默认值 | 说明 |
| --- | --- | --- |
| `FOXCM_CONFIG` | 自动查找 | 显式指定配置文件路径；找不到时启动失败 |
| `FOXCM_ADDR` | `:6544` | 监听地址 |
| `FOXCM_DATA_DIR` | `./data` | 数据目录（SQLite 数据库 `foxcm.db`） |
| `FOXCM_STATIC_DIR` | `./static` | 静态资源与本地上传目录 |
| `FOXCM_TEMPLATE_DIR` | `./templates` | HTML 模板目录 |
| `FOXCM_SESSION_SECRET` | 自动生成并保存到 `$FOXCM_DATA_DIR/session.secret` | Cookie 签名密钥；设置固定值可覆盖自动生成的密钥 |
| `FOXCM_COOKIE_SECURE` | `false` | HTTPS 部署时设为 `true` |
| `FOXCM_TRUSTED_PROXIES` | 空（不信任任何代理） | 逗号分隔的反代地址或网段，填写后按 `X-Forwarded-For` 识别客户端 IP |
| `FOXCM_BACKUP_DIR` | `$FOXCM_DATA_DIR/backups` | 在线备份目录（SQLite 快照与 `config.env` 副本） |
| `FOXCM_BACKUP_INTERVAL` | `6h` | 自动备份间隔（Go duration，如 `30m`、`6h`；设为 `0` 关闭） |
| `FOXCM_BACKUP_KEEP` | `7` | 备份目录中各自保留的最新数据库快照数与配置文件副本数 |
| `FOXCM_ADMIN_EMAILS` | 空 | 逗号分隔，登录时自动授予管理员 |
| `CDIFIT_BASE_URL` | `https://www.cdifit.cn` | Cdifit 服务地址；同时用于生成浏览器直连的头像接口地址，必须可被用户浏览器访问 |
| `CDIFIT_CLIENT_ID` | 空 | OAuth 客户端 ID；与 secret 同时提供才显示 OAuth 按钮 |
| `CDIFIT_CLIENT_SECRET` | 空 | OAuth 客户端密钥 |
| `CDIFIT_REDIRECT_URI` | 自动推导 | 需与 Cdifit 应用登记的回调一致，通常为 `https://你的域名/auth/oauth/callback` |

配置文件为简单的 `KEY=VALUE` 文本，支持整行 `#` 注释、可选 `export` 前缀和成对引号；不解析行尾注释，因此包含 `#` 的密码不会被截断。

Cdifit 接口依据官方文档实现：密码 `POST /api/v4/session/token`，2FA `POST /api/v4/session/token/2fa`，退出 `DELETE /api/v4/session/token`，用户信息 `POST /api/v4/session/oauth/userinfo`，OAuth 授权 `GET /session/authorize`、换取令牌 `POST /api/v4/session/oauth/token`。头像直接使用 `GET /api/v4/user/avatar/{user_id}` 返回的图片，由浏览器向 Cdifit 发起请求；头像 URL 由账号标识生成，旧数据中保存的头像地址会在展示时被该直连接口替换。图形验证码（错误码 40026）当前不支持，遇到时请使用 OAuth 登录。

### 数据存储与升级

`FOXCM_DATA_DIR` 下使用单个 SQLite 数据库 `foxcm.db`（WAL 模式），保存用户、视频、评论、站点与 WebDAV 配置、弹幕、金币流水、会话（`sessions`）、观看历史、播放列表、通知、举报与审核配置等结构化数据；站点标题和统一 WebDAV 配置也在该数据库中，WebDAV 密码仅由后台读取，不会通过管理接口返回。媒体文件仍存放在 WebDAV 或 `static/uploads`，不在数据库中。

**健康检查**：`GET /healthz` 无需登录，检查 SQLite 连接与数据目录可写性，正常返回 200，异常返回 503，可直接接入负载均衡或进程守护的存活/就绪探针。

**自动备份**：程序启动后立即执行一次在线备份，之后按 `FOXCM_BACKUP_INTERVAL`（默认 6 小时）执行。每次备份通过 SQLite `VACUUM INTO` 生成一致性快照 `foxcm-<时间戳>.db`，同时把当前 `config.env` 复制为 `config-<时间戳>.env`，并按 `FOXCM_BACKUP_KEEP`（默认 7）清理较旧快照。备份文件位于 `FOXCM_BACKUP_DIR`（默认 `data/backups/`），权限为 0600/0700。恢复时请停服后用最新快照替换 `foxcm.db`（并删除旧 `-wal`/`-shm` 文件）再启动。

从 3.1.x 升级时首次启动会自动导入旧 JSON 数据（`users.json` / `user.json`、`videos.json`、`comments.json`、`system.json`）：程序会先规范化用户身份，再把完整快照写入 SQLite；**旧 JSON 文件会保留在数据目录中作为回退备份，不会被删除**。迁移是幂等的，已有数据库不会重复导入。旧版 `/user/<用户名>` 链接会以 301 跳转到 `/user/<cdifit_id>`。

升级或迁移前请停止 FoxCM 并完整备份 `FOXCM_DATA_DIR`（包括 `foxcm.db` 及运行期间可能存在的 `foxcm.db-wal`、`foxcm.db-shm`，以及旧 JSON 文件）。不要只备份主数据库文件而遗漏 WAL。若需回退到旧版本，请恢复数据库与 JSON 备份后再启动旧程序。

## WebDAV 存储

在后台 **系统设置 → 统一存储** 填写 WebDAV 地址、用户名、密码与根目录（默认 `FoxCM`），保存后点击“测试连接”。连接测试会检查根目录可访问，并尝试创建/检查 `videos`、`covers` 子目录。

如果 WebDAV 服务提供公开下载地址，可同时填写 **公开下载前缀（可选）**，例如 `https://pan.example.com/dav`。FoxCM 会用“公开下载前缀 + 存储根目录 + `/videos/文件名`”生成视频直链；播放时浏览器首先直接访问该链接，不消耗站点中转带宽。直链 404/403/网络失败或未配置公开下载前缀时，播放器自动回退到 `/media/videos/:filename` 服务端代理。直链必须允许浏览器匿名访问；可选项只作用于播放，不会改变上传或删除地址。

### 上传与播放

登录后进入 `/upload`，填写标题、分类和简介并选择封面与视频。手动选择的封面会先上传到 `covers/<UUID>.<扩展名>`，视频随后上传到 `videos/<UUID>.<扩展名>`，页面实时显示各阶段进度，完成前可取消并清理临时文件。作品记录额外生成形如 `FCV-<12 位十六进制>` 的公开视频 ID，播放页地址为 `/play/FCV-...`；实际媒体文件仍使用 UUID 命名，避免泄露原始文件名。

封面支持两种方式：如果服务器 `PATH` 中可以找到 `ffmpeg`，上传页的封面为可选项；未选择封面时，FoxCM 会在视频上传完成后用 FFmpeg 截取视频首帧，保存为 `covers/<UUID>_cover.jpg` 再发布作品，用户手动选择的封面始终优先。如果服务器未安装 FFmpeg 或 `PATH` 中找不到它，上传页会明确提示并强制要求选择封面，创建上传任务和提交发布的后端接口也会拒绝缺少封面的请求。FFmpeg 自动提取失败时不会发布半成品，页面会提示用户手动选择封面后重试。FFmpeg 需由部署环境自行安装并确保运行 FoxCM 的用户可以执行 `ffmpeg`（Windows 下查找 `ffmpeg.exe`）。

播放页使用 ArtPlayer，并优先请求 WebDAV 公开下载直链；移动端会自动收起画中画、截图、翻转、宽高比和网页全屏等次要菜单，保留播放、音量、设置与全屏，避免控件在窄屏上溢出。Cdifit 头像由浏览器直接加载 Cdifit 的 `/api/v4/user/avatar/{user_id}` 接口；如果头像加载失败，会显示用户名首字母占位。

上传时 FoxCM 会：

1. 将视频/封面先落到临时文件并完成扩展名、内容类型与大小校验；未提供封面且系统有 FFmpeg 时自动提取 JPEG 封面并校验；若系统有 `ffprobe`，还会读取实际时长与分辨率，超过后台配置的时长/宽高上限时拒绝发布（`ffprobe` 不可用时记录日志并跳过该检查）；
2. 流式 `PUT` 到 `<根目录>/videos/<文件名>` 与 `<根目录>/covers/<文件名>`，不把完整视频读入内存；
3. 将元数据写入 SQLite，并在记录中保存各自的存储类型与最终远端 URL；
4. 任一步失败时清理已上传的对象/临时文件，不留下半条记录。

读取 `/media/videos/:filename`、`/media/covers/:filename` 时，WebDAV 媒体由服务端代理并透传 `Range`、`If-Range`、`If-None-Match`、`If-Modified-Since`；代理支持 WebDAV 常见的 301/302/303/307/308 重定向与长时读取，不会把下载请求误当成普通短请求。删除视频或（勾选后）删除用户时，会按记录的存储类型清理视频和封面。修改 WebDAV 地址、公开下载前缀或根目录不会迁移旧对象；请在确认旧对象可访问前保留旧配置，或先完成数据迁移。

## 后台入口

- `/admin`：仅管理员可访问。支持用户、视频、评论、站点设置、WebDAV 配置、金币管理与内容审核，所有写操作需携带当前会话的 CSRF Token（前端脚本自动附带 `X-CSRF-Token`）。
- 用户删除：仍有内容时必须显式选择“同时删除其视频”，不能删除自己，且至少保留一名管理员。
- 视频管理：可编辑标题、简介和分类；可查看存储方式与大小；删除时同步清理媒体文件。
- 评论管理：可按关键词或视频文件名筛选并删除违规评论。
- 金币管理：可配置每日签到奖励区间与单次投币费用，按用户调整狐币余额并填写原因，查询全部金币流水并按类型筛选。
- 内容审核：处理视频、评论、弹幕举报（标记已处理或驳回）；搜索弹幕并按编号删除（删除会实时推送到视频的 SSE 订阅者）；配置敏感词列表（每行一个，命中评论、弹幕、标题/简介或举报理由时拒绝）与上传限制（最长时长、最大宽度、最大高度，0 表示不限制）。

## 目录结构

```text
FoxCM/
├── cmd/foxcm/main.go                    # 进程入口、HTTP 服务启动与优雅退出
├── internal/foxcm/app.go                # 应用装配、路由与中间件
├── internal/foxcm/config.go             # 配置文件与环境变量解析
├── internal/foxcm/auth.go               # Cdifit 与会话
├── internal/foxcm/store.go / sqlite.go  # SQLite 存储、旧 JSON 迁移与业务操作
├── internal/foxcm/models.go             # 数据结构与配置模型
├── internal/foxcm/handlers_*.go         # 页面、认证、媒体、互动、创作者管理与后台
├── internal/foxcm/uploads.go / ffmpeg.go # 分阶段上传与封面生成
├── internal/foxcm/coins.go              # 金币、签到与投币业务
├── internal/foxcm/danmaku.go            # 弹幕模型与安全校验
├── internal/foxcm/events.go             # SSE 事件中心（视频弹幕与用户通知）
├── internal/foxcm/ratelimit.go          # 全站与按操作令牌桶限流
├── internal/foxcm/backup.go             # 健康探针与 SQLite 在线备份
├── internal/foxcm/moderation.go         # 敏感词、举报与审核配置
├── internal/foxcm/mediaprobe.go         # FFprobe 时长/分辨率探测与限制
├── internal/foxcm/seo.go                # sitemap、RSS、oEmbed、manifest 与 Service Worker
├── internal/foxcm/handlers_features.go  # 观看历史、播放列表、通知、回复与相关推荐接口
├── internal/foxcm/store_features.go     # 历史、播放列表、通知、举报等存储操作
├── internal/foxcm/templates/            # 内嵌页面模板（发行时复制到包根目录 templates/）
├── config.env / VERSION                 # 默认配置与发行版本
├── static/css/app.css, static/js/app.js # 统一前端样式与交互
├── static/js/player.js, danmaku.js      # ArtPlayer 与弹幕交互（SSE 实时同步）
├── static/js/features.js                # 历史续播、播放列表、通知、相关推荐、举报与审核
├── .github/workflows/ci.yml             # CI：go vet / go build / go test / JS 语法检查
├── static/uploads/{videos,covers}
├── tools/release/main.go                # 跨平台发行打包工具
├── build-release.ps1 / build-release.sh # 发行构建入口
├── internal/foxcm/*_test.go             # 集成、交互、社交、金币、弹幕、登录与配置测试
└── data/                                # 运行数据（按需创建）
```

## 接口概览

- 页面：`/`、`/search`、`/play/:filename`、`/user/:cdifit_id`（旧用户名链接自动跳转）、`/favorites`、`/video/:filename/edit`、`/login`、`/login/2fa`、`/upload`、`/admin`。
- 新页面与站点资源：`/history`、`/notifications`、`/playlists`、`/playlists/:id`、`/healthz`、`/sitemap.xml`、`/rss.xml`、`/robots.txt`、`/oembed`、`/manifest.webmanifest`、`/sw.js`。
- 创作者操作：`POST /video/:filename/edit`（提交标题、分类、简介修改）、`POST /video/:filename/delete`（删除自己的作品，管理员同样可用）。
- 认证：`POST /login`、`POST /login/2fa`、`POST /logout`、`GET /auth/oauth/start`、`GET /auth/oauth/callback`（`/register` 仅跳转到登录页）。
- 分阶段上传：`POST /api/uploads`（创建上传任务并保存可选封面；无 FFmpeg 时封面必填）、`POST /api/uploads/:id/video`（上传视频文件并在需要时用 FFmpeg 生成封面）、`POST /upload`（发布作品）、`DELETE /api/uploads/:id`（取消并清理临时目录）。
- 媒体：`GET/HEAD /media/videos/:filename`、`GET/HEAD /media/covers/:filename`、`GET/HEAD /media/avatars/:filename`（头像上传已停用，该路由仅兼容旧版本地头像）。
- 互动 API：`POST /api/videos/:filename/play`、`/like`、`/favorite`、`/tip`、`/comments`、`DELETE /api/videos/:filename/comments/:id`、`POST /api/videos/:filename/comments/:id/like`。
- 弹幕 API：`GET/POST /api/videos/:filename/danmaku`、`DELETE /api/videos/:filename/danmaku/:id`、`GET /api/videos/:filename/events`（SSE 实时推送与初始快照）；发送和删除需要登录，发送时前端自动附带 CSRF Token。
- 狐币 API：`GET /api/coins/me`、`POST /api/coins/checkin`、`POST /api/videos/:filename/tip`。
- 观看与社交 API：`GET/POST /api/videos/:filename/history`、`GET /api/history`、`GET /api/videos/:filename/related`、回复评论（`POST /api/videos/:filename/comments` 携带 `parent_id`）、`/api/notifications`（含 `POST /read` 与 `/events` SSE）、`/api/playlists` 及 `/api/playlists/:id/videos` 的增删改查。
- 举报与审核 API：`POST /api/videos/:filename/report`、`POST /api/comments/:id/report`、`POST /api/danmaku/:id/report`。
- 后台 API：`/api/admin/overview|users|videos|comments|settings|webdav/test|coins/transactions|reports|danmaku`，以及 `/api/admin/users/:id/coins`、`/api/admin/coins/settings`、`/api/admin/reports/:id/status`、`/api/admin/moderation` 等写操作。
- 限流：全站动态请求 600 次/分钟（突发 240，登录用户按账号、匿名按 IP，静态资源/媒体流/`/healthz` 豁免）；写操作另有独立限额（上传初始化 6 次/分钟、点赞与收藏 60 次/分钟、投币与评论 10 次/分钟、弹幕 60 次/分钟、举报 10 次/分钟、播放列表 30 次/分钟、签到 10 次/分钟等），超限返回 `429` 与 `Retry-After`。

## 开发与验证

```bash
go test ./...
go vet ./...
go build ./...
for f in static/js/*.js; do node --check "$f"; done
go run ./cmd/foxcm -version
```

仓库内置 GitHub Actions CI（`.github/workflows/ci.yml`），在 push 与 pull request 时自动执行 `go vet ./...`、`go build ./...`、`go test ./...`，并用 Node 20 对 `static/js/*.js` 做语法检查。

测试覆盖配置文件解析与优先级、密码登录与 2FA、OAuth PKCE、Cdifit 瞬时连接中断重试、权限与 CSRF、SQLite 持久化与旧 JSON 迁移、统一 WebDAV 上传/读取 Range/删除、本地回退、分阶段上传进度与取消、FFmpeg PATH 检测与自动/必填封面流程、UUID 文件命名、公开视频 ID、播放器直链回退、收藏与点赞持久化、上传者编辑/删除权限及分享元数据、金币签到/投币与余额一致性、弹幕权限/校验/持久化，以及后台管理操作。仓库内置的 `data/` 只是占位种子，正式部署请使用独立的 `FOXCM_DATA_DIR`。

## 版本与发行包

当前版本为 **3.2.2**，版本号统一维护在 [`VERSION`](./VERSION)，并写入二进制（`-version` 可查看）、页脚和启动日志。各版本的详细变更记录见 [`CHANGELOG.md`](./CHANGELOG.md)。

生成包含配置文件和运行资源的发行包：

```powershell
# Windows PowerShell
.\build-release.ps1
# 或手动指定版本
.\build-release.ps1 -Version 3.2.2
```

```sh
# Linux / macOS
sh ./build-release.sh
# 或手动指定版本
sh ./build-release.sh 3.2.2
```

构建脚本会交叉编译以下平台，输出到 `build/release/`：

| 平台 | 架构 | 产物 |
| --- | --- | --- |
| Windows | amd64（64 位） | `foxcm-3.2.2-windows-amd64.zip` |
| Linux | amd64（x86_64） | `foxcm-3.2.2-linux-amd64.tar.gz` |
| Linux | arm64（aarch64） | `foxcm-3.2.2-linux-arm64.tar.gz` |

每个压缩包都包含可执行文件、**`config.env`**、`static/`（不含本地上传数据）、`templates/`、`VERSION`、`README.md` 与 `LICENSE`。同时生成 `SHA256SUMS.txt` 便于校验。解压后进入发行目录，按需编辑 `config.env` 再启动：

```powershell
.\foxcm.exe
```

```sh
./foxcm
```

本地单平台构建可使用 `build.bat`（Windows）或 `sh ./build.sh`，产物同样位于 `build/` 并附带 `config.env` 与运行资源。

## 部署提示

- 发行包已包含可执行文件、`config.env`、`static/` 和 `templates/`；请直接编辑发行目录中的 `config.env`，不要把本地上传目录或运行数据打回发行包。
- 反代后请设置 `FOXCM_COOKIE_SECURE=true` 与固定的 `FOXCM_SESSION_SECRET`，并把 `CDIFIT_REDIRECT_URI` 设为外部可访问的 HTTPS 地址。
- SSE 端点（`/api/videos/:filename/events`、`/api/notifications/events`）经反向代理时请关闭响应缓冲（Nginx：`proxy_buffering off; proxy_read_timeout 3600s;`），并将 `/healthz` 配置为健康检查地址。
- 自动备份默认写入 `data/backups/`，请确保磁盘空间充足并将备份目录纳入异地备份或监控；恢复步骤见上文“数据存储与升级”。
- 上传大小限制：视频 500 MiB、封面 10 MiB；用户头像直接使用 Cdifit 头像地址，不占用本站上传体积。安装 FFmpeg 并加入 `PATH` 后，未选择封面的上传会自动截取视频首帧；否则上传页和接口会强制要求封面。安装 `ffprobe`（通常随 FFmpeg 安装包提供）后可启用时长与分辨率上限检查。Nginx 的 `client_max_body_size` 需不低于上传限制，并为 `/media/` 关闭代理缓冲以改善视频拖动体验。
- WebDAV 凭据保存在 SQLite 数据库 `foxcm.db` 中（接口不返回），请限制 `data/` 目录权限并做好备份。

## 许可

Apache License 2.0。
