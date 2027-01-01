# Foyer 架构

更新于 2027-01-01。每项决定都带状态：

- **已确认**：用户明确说过。
- **方案**：已向用户提出，用户没有反对，还可以改。
- **建议**：待确认。

Meridian 是理解需求的参考，不是复刻目标。Foyer 一步步做，需求与界面见 [product.md](product.md)，功能去向见 [features.md](features.md)。

## 1. 决定一览

| 决定 | 状态 |
| --- | --- |
| 后端 Go，数据库 PostgreSQL，不用 SQLite | 已确认 |
| 前端 shadcn/ui，优先用自带组件 | 已确认 |
| 115 是核心内置功能，网盘暂时只维护 115 | 已确认 |
| 新建 p115client-go，只实现 Foyer 用到的接口，缺什么补什么 | 已确认 |
| 内置媒体库，客户端以 Emby 协议接入，首批 SenPlayer、Hills、AfuseKt | 已确认 |
| 不外挂 Emby 服务端，不生成 STRM，播放时取最新直链 | 已确认 |
| 图片、字幕、元数据等静态资源存本地目录 | 已确认 |
| 其他能力经插件市场接入原生管线 | 已确认 |
| 内置播放器、转码、本地影片第一版不做 | 已确认 |
| 搜索源和资源站只在用户点名后以插件接入 | 已确认 |
| 镜像由 GitHub Actions 构建，只出 amd64 和 arm64 | 已确认 |
| Go 模块化单体，River 任务队列，Foyer + Postgres 两个容器 | 方案 |
| React + Vite + TanStack，产物嵌入 Go 二进制 | 方案 |
| 插件用 Extism 沙箱，主推 TypeScript | 方案 |
| p115client-go 暂时作为本仓库内的独立 Go 模块 | 已确认 |
| 项目完全开源，许可证 AGPL-3.0（用户委托选定） | 已确认 |

## 2. 整体结构

```text
Emby 客户端 ─┐
             ├─ HTTP ─ Foyer（单进程）─ PostgreSQL
浏览器 ──────┘            │
                          ├─ 本地目录：图片、字幕、元数据
                          ├─ 115 接口（p115client-go）
                          └─ 插件沙箱（以后）

视频流：Emby 客户端 ─ 直接连接 ─ 115 CDN，不经过 Foyer
```

单进程内按模块分包，模块之间用普通 Go 函数调用。

| 模块 | 负责 | 状态 |
| --- | --- | --- |
| `cmd/foyer` | 进程入口、`healthcheck` 子命令 | 已有 |
| `internal/app` | 组装、启动和退出顺序 | 已有 |
| `internal/config` | 环境变量 | 已有 |
| `internal/database` | 连接池、表结构迁移 | 已有 |
| `internal/jobs` | River 任务 | 已有 |
| `internal/auth` | 用户、密码、会话、登录限速 | 已有 |
| `internal/server` | HTTP 接口、网页 | 已有 |
| `web` | 前端 | 布局、登录、首页、系统 |
| `p115client-go` | 115 接口和加密，不依赖 Foyer | 已有 |
| `internal/drive` | 115 账号、凭据加密、状态、扫码、直链缓存 | 已有，限速在阶段 2 |
| `internal/emby` | 协议适配，只做格式转换 | 已有 |
| `internal/library` | 条目、播放记录；扫描、识别、刮削 | 条目和播放记录，其余在阶段 2 |
| 整理 | 改名归类、洗版、版本清理 | 阶段 2、4 |
| 插件 | 沙箱、权限、市场 | 阶段 5 |

后面的模块到对应阶段再建，现在不放空目录。

**退出顺序**：停止接收 HTTP 请求（最多 10 秒），等任务结束（最多 20 秒，超时则中断，由 River 重试），最后关闭数据库连接。容器的停止等待时间要大于 30 秒，compose 示例设为 40 秒。

## 3. 数据模型草案

`libraries`、`media_streams`、`images` 还没建，其余已有的表也会随阶段增加字段。

| 表 | 关键字段 | 说明 |
| --- | --- | --- |
| `users` | 名称、密码哈希、角色 | |
| `sessions` | 用户、种类、设备、令牌哈希 | 网页和 Emby 客户端共用，但令牌不能互用 |
| `drive_accounts` | 115 用户 ID、登录端、加密凭据、状态 | |
| `drive_files` | 账号、文件 ID、父目录 ID、提取码、SHA1、大小、名称 | 唯一键：账号 + 文件 ID |
| `libraries` | 名称、类型、账号、目录 ID | |
| `items` | 类型（影片、剧、季、集）、父条目、TMDb ID、标题、年份 | 剧集用父子关系 |
| `item_files` | 条目、文件 | 一个条目可有多个版本 |
| `media_streams` | SHA1、轨道信息 | 相同文件只探测一次 |
| `play_states` | 用户、条目、进度、已看、收藏 | |
| `images` | 条目、类型、本地路径 | 文件在磁盘，库里只存相对路径 |

- 稳定标识是账号、文件 ID 和 SHA1。**直链不写数据库。**
- 115 凭据加密后存库，密钥不和数据库放在一起。密钥在第一次启动时自动生成，放在数据目录的 `secret.key`。加密用 AES-256-GCM，115 用户 ID 一起认证。密钥丢失时账号变为“需要登录”，重新扫码即可；密钥损坏时拒绝启动，不会悄悄换新。
- 播放器认服务器用的 `ServerId` 也由这个密钥派生。

### 登录与会话

- 接口默认都要登录，不用登录的在 `internal/server/server.go` 里单独列出。没有会话时返回 401，`setup_required` 表示还没有管理员，`login_required` 表示要登录。
- 密码用 Argon2id，参数随哈希保存。会话令牌随机生成，数据库只存 SHA-256。会话 30 天不用就过期。
- Cookie 为 HttpOnly、SameSite=Strict，浏览器经 HTTPS 访问时加 Secure。反向代理要传 `X-Forwarded-Proto`。
- 限速：连续输错 10 次后，每 30 秒恢复一次机会。登录过的浏览器带设备 Cookie，单独计数；其余按来源地址计数。这样反向代理后面共用一个地址时，别人输错不会挡住管理员常用的浏览器。计数只在内存里，重启清零。

## 4. 播放链路

1. 客户端用 Emby 协议请求播放信息，Foyer 返回条目的版本和轨道。
2. 客户端请求视频地址，Foyer 校验令牌和权限。
3. 按“账号 + 文件 + User-Agent”查内存缓存，没有就向 115 换取直链。并发的相同请求合并成一次。
4. 返回 302，客户端直接连 115 CDN。
5. 客户端回传开始、进度、停止，Foyer 写入 `play_states`。

**User-Agent 是关键约束。** 按 p115client 的注释，直链分几种：

- `f=1`：下载时的 User-Agent 必须和换取时一致。
- `f=3`：除 User-Agent 外，还要带换取时返回的 Cookie。302 无法替客户端设置 115 域名的 Cookie，所以这种链接不能用。

因此换取直链时必须透传播放器的 User-Agent，并选用只绑定 User-Agent 的接口。115driver 的注释提到分享直链不绑定 User-Agent，与自有文件不同。

2027-01-02 用真实账号验证了 `proapi` 的 `downurl`：返回 `f=1` 的地址，不带 Cookie 可以访问，也能从文件中间读，有效期约 44 小时；换一个 User-Agent 返回 403；换取和访问都不带 User-Agent 时正常。如果某个播放器请求 Foyer 和请求 CDN 时用不同的 User-Agent，302 会失败，要逐个实测。

## 5. 115 接入：p115client-go

独立 Go 模块，不依赖 Foyer 的任何代码。

**第一批接口**

| 用途 | 参考接口 |
| --- | --- |
| 取二维码 | `GET qrcodeapi.115.com/api/1.0/web/1.0/token` |
| 查扫码状态 | `GET qrcodeapi.115.com/get/status/` |
| 换取登录凭据 | `POST passportapi.115.com/app/1.0/{app}/1.0/login/qrcode` |
| 检查登录状态 | `GET my.115.com/?ct=guide&ac=status` |
| 列目录 | `GET webapi.115.com/files` |
| 换取直链 | `POST proapi.115.com/app/chrome/downurl`（m115 加密） |

改名、移动、删除、上传、离线、分享等到用得上时再补。

**写法要求**

- 每个方法都接收 `context.Context`，共用一个 `http.Client` 复用连接。
- 列目录逐页处理，不把整个目录树读进内存。
- 响应只解析用到的字段。115 的数字字段有时是字符串，由统一类型兼容。
- 错误分三类供 Foyer 判断：需要重新登录、触发风控、其他。
- 限速由 Foyer 的账号模块统一管，库本身不在内部偷偷重试。
- 性能以基准测试为准，没测过不声称快。

**风控**：p115client 注明 `webapi` 域名下的接口容易被风控，`proapi` 有替代接口；对已删除的文件换直链也容易触发。遇到风控立即停止该账号的后台任务，不换接口硬闯。

**参考与许可证**

- p115client（提交 `2515348d`）：根目录 MIT，但 p115cipher 等子模块的 LICENSE 是 GPLv3，与 pyproject 里的 MIT 矛盾。只参考接口行为，不照搬这些子模块。
- 115driver（提交 `9eb1a984`，MIT）：m115 加密可以参考其 Go 实现，采用其代码时保留版权声明。
- OpenList 本体是 AGPL-3.0，不复制。

## 6. 插件协议草案（方案，阶段 5）

- 插件跑在 Extism（底层 wazero）沙箱里。主推 TypeScript，也允许 Go 和 Rust。
- 协议由 Foyer 自己定义并带版本号，Extism 只是内部实现，以后能换。
- 插件只返回数据。凭据、限速和网络请求由 Foyer 掌管，插件只能请求清单中声明的域名。
- 设置界面由插件声明字段，Foyer 用 shadcn 渲染，不能注入脚本。
- 视频流不经过插件。

```json
{
  "id": "example.subtitle",
  "version": "1.0.0",
  "protocol": 1,
  "capabilities": ["subtitle.search"],
  "permissions": { "hosts": ["api.example.com"], "secrets": ["api_key"] },
  "settings": [{ "key": "api_key", "type": "secret", "label": "密钥" }]
}
```

市场是一个 Git 仓库索引，安装时校验 SHA-256 和发布者签名。新版本增加权限时必须重新确认。

选 Extism 的依据（2027-01-01 查）：wazero 的组件模型议题 #2200 以 not planned 关闭；wasmtime-go 的组件宿主函数 PR #291 未合并且依赖 CGO。风险是 Extism Go SDK 上次正式发版在 2025-03（v1.7.1），而且插件性能还没有实测。

## 7. 前端

React 19、Vite、TanStack Router 和 Query，shadcn/ui 用 Base UI 版本。按页面拆包。长列表出现时再加 TanStack Virtual，工作流画布出现时再加 React Flow。

页面靠布局表达，不加说明性文字。界面布局先出草图，确认后再写代码。整体布局已于 2027-01-01 确认。

## 8. 构建与发布

- PR：格式、vet、测试、前端检查与构建，两个架构各构建一次镜像并启动检查。
- 合并到 `main`：发布 `edge`。
- 标签 `vX.Y.Z`：发布 `X.Y.Z` 和 `latest`，生成 Release。
- 镜像发布到 GHCR。

## 9. 分阶段计划

每个阶段结束都有能用的东西，验收后再开始下一个。具体步骤和进度见 [roadmap.md](roadmap.md)。

| 阶段 | 内容 | 完成标志 |
| --- | --- | --- |
| 0 骨架 | 服务、数据库、队列、前端外壳、构建 | 一条命令启动，健康检查通过 |
| 1 打通播放 | p115client-go 第一批接口、扫码登录、最小 Emby 协议 | 三个客户端登录后能 302 播放，进度能回传 |
| 2 媒体库 | 依次为扫描、识别（规则加 AI）、整理、刮削、网页与客户端浏览，最后是首次部署引导 | 指定一个 115 目录，客户端里看到带海报的库 |
| 3 日常使用 | 多用户与权限、多个 115 账号、收藏、求片、增量更新、备份 | 家里人能用 |
| 4 洗版与清理 | 洗版、版本与重复、删除与回收站 | 换版本可控 |
| 5 插件 | 沙箱、市场、第一个由用户点名的插件 | 插件能装、能用、能卸载 |

先识别再整理，整理完才刮削。识别以规则为主，规则认不出或可信度低时才交给 AI；AI 只收到文件名和目录名，返回固定结构的数据，仍要在 TMDb 里核对到才采用。没有配置 AI 也能用。

阶段 1 用手动指定的少量文件做条目，不等媒体库完成。这一步风险最大，所以排最前。
