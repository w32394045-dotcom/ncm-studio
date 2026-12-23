# NCM Studio 工程日志

> 标注规则：**已实测** = 本机/CI 真跑过并有输出；**待真机 / 待人工** = 机器测不到或本会话没有条件做；**推断** = 没验证的判断。日期均为 2026-12-23（Asia/Shanghai）。

## v1.7.10 · 修复 IP 池启动失败（发布构建缺 `with_utls`）· 2026-12-23 晚

### 反馈与证据

- 用户装上 v1.7.9 后导入订阅（50 个节点），点「测延迟 / 找活节点」得到截图 toast：
  **「測完了：0 個可用、0 個失效」**。
- 随后用户给出错误截图：**`失敗: nodes saved, but sing-box would not start: sing-box:
  initialize outbound[0]: uTLS is not included in this build, rebuild with -tags with_utls`**。
- 只读检查 `<workspace>/ippool.json`（仅打印非敏感字段）：`enabled=true, autoRefetch=true,
  maxRefetch=0, nodes=50, history=0, current=""`，50 个节点 `status=untested`。运行时
  `GET http://127.0.0.1:8458/api/ip/state` 的 `lastError` 就是上面那句。
- 50 个节点特征（不打印 uuid/密码/地址）：**50 × `vless | ws | tls | utls:chrome`**，没有 reality。
- 根因：v1.7.9 发布构建只带 `-tags with_quic`（用本地原始 tag 假节点测过下载流程，无法暴露）；
  sing-box 把 uTLS / reality 放在 `with_utls` 构建标签后面（`common/tls/utls_stub.go` 返回该错）。
  `box.New + Start` 失败 → `m.rts` 为空 → `Test` 的 job 队列为 0 → 结果 0 tested / 0 alive / 0 dead。
  节点其实**已保存**在 `ippool.json`。

### 修复

- `.github/workflows/build.yml`：host 测试 `go test -tags "with_quic with_utls" -count=1 ./...`；
  android/arm64 编译与 10 平台矩阵编译都 `-tags "with_quic with_utls"`。
- 新增 `internal/ippool/utls_test.go`（首行 `//go:build with_utls`）：从一条
  `vless://…security=tls&fp=chrome&type=ws…` 链接解析节点、建 box（不联网、不握手）并断言
  `rebuildLocked()` 成功；不带 tag 时该文件不参与编译。本机已跑：
  `go test -tags "with_quic with_utls" -count=1 -run 'TestVlessWebsocketTLSWithUTLSStartsTheBox|TestParseSubscription|TestRotationMoves|TestAutoRefetch' ./internal/ippool` → **ok 3.708s**。
- UI：新增 `ip.testedZero`（5 语言）。`ipAction` 在 `out.test.tested === 0 && lastError` 时用红色
  toast 显示真实错误（不再只显示「0 可用 0 失效」）。静态检查：UI 引用 602 key、表 654 key、
  5 语言全齐；JS `bun build` OK。
- 文档：README / README.zh 的 Build 命令改为 `-tags "with_quic with_utls"`，说明补全；
  DEVELOPMENT 记录该坑；`packaging/release-notes.sh`「这一版」换成 v1.7.10，原文移到
  「上一版（v1.7.9）里有什么」；`bash -n` OK。
- 用户已保存的 50 个节点**不用重新导入**：`main → ipPool.Start()` 会用新构建按同一份
  `ippool.json` 重新 `rebuildLocked`。
- 另（同一批改动）：`.github/workflows/build.yml` 把原来的单个 `binaries` 串行 job 拆为
  `compile` matrix（10 legs，每平台一台 runner）+ `binaries` 收集/打包 job；下游 `needs` 不变。
  用 Bun YAML 解析、`node tools/check-workflows.cjs` 校验通过；**v1.7.10 的 CI 是首次实跑**。

### 已实测 / 待真机

- 已实测（本机）：带两个 tag 的单测通过（见上）；`check-static.cjs`、workflow 检查、YAML 解析。
- 待真机：用户装上 v1.7.10 后点「测延迟」看 50 个节点是否真的能经 uTLS 节点连到网易云
  （本会话未用真实节点连接）。
### v1.7.10 发版结果（已实测）

- commit `a358782`（`ip pool: build with uTLS so uTLS nodes start the box (v1.7.10 hotfix)`），tag `v1.7.10`。
- CI run `51342849450` **success**：21:22:59 建 run → 21:25:57 `test`（带 `with_quic with_utls`）通过 → 21:27:20 **10 个 `compile` matrix legs 全部 success**（约 2 分钟，不再串行）→ 21:27:47 `binaries` 收集/打包开始、21:29:09 success → `windows-setup` success、`linux-packages` success → 21:31:30 `release` success。全程约 **8.5 分钟**（v1.7.9 修复后那次约 13 分钟）。
- Release `v1.7.10`：release id `494634501`，17 assets，非草稿、非 prerelease；notes 含 `with_utls` 与 hotfix 说明。
- 产物校验：`ncm-studio-1.7.10-windows-amd64-setup.exe` sha256 `838372a12cc712e013560e2755f95faac95d0a9af7a59e37cb1486482107738d`，与 `checksums.txt` 一致；ProductVersion / FileVersion = **1.7.10**。
- 测试带 tag 后，`internal/ippool/utls_test.go` 的 `TestVlessWebsocketTLSWithUTLSStartsTheBox` 在 CI 的 host test 环节执行并通过（v1.7.9 没有这个标签，所以当时测试也没暴露）。
- 链接：https://github.com/w32394045-dotcom/ncm-studio/releases/tag/v1.7.10
- 备注：v1.7.9 的 release 仍在线且标签不移动（用户装 v1.7.9 已复现该问题）；v1.7.10 为修复版。
## v1.7.9 · IP 池（内嵌 sing-box）+ 发布记录

### 起因

用户原话（2026-12-23）：**"再次增加史诗级功能可以说是再也不用担心限流问题了把sing-box内嵌我们做ip轮换池……一个单独的页面，然后可以将订阅链接导入然后一键测测延迟……遇到限流自动换IP……换完了怎么办重新拉取链接（这个功能手动勾选因为有的他是随机发放有的他是固定）"**。

随后补充的硬要求（原话要点）：

- 只代本软件，**不能给系统代**（不能改系统代理 / TUN）。
- "使用 sing-box 后我意思是**全代**给它"：池启用时本程序**全部**网易云请求都走池。
- 取消登录：池模式不发送 `MUSIC_U`；公告建议退出登录。
- 重拉次数做成选择框，可选**有限**或**无限**；默认**手动勾选**才自动重拉。
- "先不测这是我的个人隐私你先做出来我再测"：**本会话没有用用户的真实订阅测试**。

### 范围 / 交付

新增 `internal/ippool`：

| 文件 | 职责 |
| --- | --- |
| `node.go` | 订阅解析：v2rayN base64/明文链接（`vmess` `vless` `trojan` `ss` `hysteria2`/`hy2` `tuic`）与 sing-box JSON（`outbounds`，另收 `http`/`socks`）；不支持的行计数跳过；**Clash YAML 不解析**，报明确错误 |
| `manager.go` | 状态持久化 `<workspace>/ippool.json`（0600）；嵌入 sing-box 1.14.11 的 `Manager`；每个节点一个 outbound + 自己的 `http.Transport`；`Rotator` 实现 `http.RoundTripper`；`acquire/markLimited/noteSuccess`；导入/清空/设置；`Snapshot()` 只输出 `NodeView`/`IPView`，**不回传 outbound 或订阅 URL** |
| `probe.go` | 经节点自己的 outbound 实测：真正的网易云 HTTPS 量延迟、IP 回显服务取出口 IP；并发 6；`recover()` 自动重拉策略 |
| `ippool_test.go` | 解析用例 + 本地假 CONNECT 代理节点 + 假网易云端到端 |
| `internal/web/ippool.go` | `GET /api/ip/state`、`POST /api/ip/{import,test,refetch,settings,clear}` |
| `internal/web/ippool_test.go` | 路由、设置往返、无池时 503 |

接线（未改其它业务逻辑）：

- `main.go`：`ippool.New(<workspace>/ippool.json)`、`Start()`、`SetIPPool`；`lyricCaches.forWorkspace` 给每个 client 设置同一个 `pool.Transport()`；退出时 `Close()`。
- 封面下载三处（`internal/web/cover.go`、`coverfill.go`、`tags.go`）的 `cover.FetchOfficial(ctx, nil, id)` 改成 `s.ipPoolHTTPClient()`。
- 工作区切换时 `SwitchWorkspace` 载入新工作区的池状态；`SetIPPool` 只由 main 调一次。
- **没有**监听端口、没有系统代理、没有 TUN：`Rotator.roundTrip` 直接拿节点的 `adapter.Outbound.DialContext` 建 `http.Transport`。

行为（固定下来，改动前先读 `DEVELOPMENT.md` 对应条目）：

- 池启用（`Enabled && len(Nodes)>0`）时**任何请求都不直连**；请求进节点前删 `Cookie` 与 `X-Csrf-Token`。
- 响应判断：HTTP 429，或 HTTP 200 的 JSON `code` 为 `405`/`406` → 限流。判断时读完响应体再换回新 reader；`image/*` 跳过。
- 限流 → 该节点与**同出口 IP** 的其它节点 `CooldownUntil = now + 5m`，`History[ip].LimitedUntil` 同步；同一请求按（当前节点若可用 → 否则 alive、未冷却、未试过里延迟最低）换下一个；全部用完则把最后一次 405 原样返回给调用方（`lyric.Client` 原有搜索冷却仍生效）；没有已保存的限流响应则返回 `ErrNoAvailableNode`。
- 节点存活 = 经**自己的 outbound** 的网易云 HTTPS 状态 200；出口 IP 来自 `api.ipify.org` → `ifconfig.me` → `icanhazip.com`（都走同节点）。取不到 IP 仍算 alive，但节点只能按自身冷却、不进 IP 历史。
- 重拉只在 `AutoRefetch` 勾上时由 `recover()` 触发：`MaxRefetch` 3/5/10 或 0=无限；每轮耗尽的计数 `refetchCount` 只在 `acquire` 真正挑到可用节点时清零。一次重拉**用新列表替换节点集**（同 ID 保留测量值和冷却），只探测新节点。连续 3 次拉完没有新的出口 IP → `stallUntil = now + 1m` 并暂停。
- 状态文件含凭据（订阅 URL、节点 outbound）；测试断言 `Snapshot` 不含 `server_port`/`password`，且非 Windows 下状态文件权限为 0600。

### 验证（已实测）

| 项 | 命令 / 位置 | 结果 |
| --- | --- | --- |
| ippool 包测试（本机，修复后） | `go test -count=1 ./internal/ippool` | ok（约 4.3s）|
| 全量测试（本机） | `go test -count=1 -timeout 900s ./...` | 全部 ok（含 ippool、web；21:1x 前一次） |
| web 池路由测试 | `go test -count=1 -run IPPool ./internal/web` | 2 个用例通过 |
| 静态检查 | `bun tools/check-static.cjs` | UI 引用 601 key、5 语言、表 653 key 全齐；路径帮助 15/15 |
| JS 语法 | 抽出 `<script>` 后 `bun build` | Bundled，无错 |
| 文档脚本语法 | `bash -n packaging/release-notes.sh` | OK |
| 本地带 tag 构建 | `go build -tags with_quic -trimpath -o %TEMP%\ncm-ip.exe .` | 53.9 MB（Windows amd64）；直接启动 smoke：`/api/ip/state` 200、首页含 `tab-ip` |
| 本地交叉编译（已完成的） | `CGO_ENABLED=0 GOOS=… GOARCH=… go build -tags with_quic .` | android/arm64 56.7 MB；freebsd/arm64 48.6 MB (269s)；darwin/arm64 51.3 MB (334s)；linux/arm 51.4 MB (407s)；windows/arm64 49.6 MB (28s) |
| 其余平台 | 交给 CI `binaries`（实际全部 success） | linux/amd64、linux/arm64、darwin/amd64、freebsd/amd64 通过（没有本地耗时记录） |
| 真实测试文件回读 | 见 v1.7.8 节（专辑修复） | — |

ippool 用例覆盖（`internal/ippool/ippool_test.go`）：

- `TestParseSubscriptionReadsTheCommonLinkTypes`：6 种链接的字段、TLS/reality/ws/grpc/obfs、未知 `ssr://` 被跳过并计数。
- `TestParseSubscriptionAcceptsPlainTextAndDedupes`、`…RefusesClashYAML…`、`…ReadsSingboxJSON`。
- 假 CONNECT 代理（`127.0.0.2`/`127.0.0.3` 作为源地址区分节点）+ 假网易云：`TestRotationMovesToTheNextIPWithinOneRequest`（**同一次请求内**换 IP、cookie 被剥掉、旧 IP 冷却、新 IP 记录 Uses=1、之后继续沿用新 IP）、`TestRotationExhaustedReturnsRefusalAndMarksEveryIPS`（全限 → 返回最后的 405；再请求得 `ErrNoAvailableNode`）、`TestProbesNodesRecordLatencyAndEgressIP`、`TestAutoRefetchFindsNewIPAndContinuesTheRequest`（订阅第 2 页的新节点自动接上同一请求）、`TestAutoRefetchIsBoundedWhenTheSubscriptionIsFixed`（固定订阅：初始 1 次 + 恰好 3 次重拉，随后返回 405）、`TestPoolStatePersistsAcrossRestart`、`TestImportSwitchesProviderAndKeepsStateOnSameURL`。

### CI 与发布

| 项 | 结果 |
| --- | --- |
| 第一次 CI（run `51337300845`，commit `185867b`） | **失败** 在 `test`：`TestProbesNodesRecordLatencyAndEgressIP` 断言 `latency > 0`，Linux 回环下实测 0 ms。失败日志：`ippool_test.go:438: node-a latency = 0, want > 0` |
| 修复 | commit `aa06698`："tests: a loopback probe may measure 0 ms"：断言改为非负；本地 `go test ./internal/ippool` ok。删除并重推 tag `v1.7.9` |
| 第二次 CI（run `51338553464`，commit `aa06698`） | **success**（21:14 CST）：version / test（gofmt、vet、全量测试、android/arm64 编译、静态与 workflow 检查）/ binaries（10 目标编译 + 架构自检 + zip/安装包 + checksums）/ windows-setup / linux-packages / release 全绿 |
| Release | `v1.7.9`，release id `494610842`，非草稿；**17 assets**；notes 含「IP 池」「遇到限流自动换 IP」「用完自动重拉订阅」 |
| 产物校验 | `ncm-studio-1.7.9-windows-amd64-setup.exe` = 10.3 MB，sha256 `ba2ba57e1a16965a86011aadecf50e288a6644e13b363fe1bcc2e921046dd0d3`，与 `checksums.txt` 一致；`VersionInfo` ProductVersion/FileVersion = **1.7.9**；zip 13.7 MB；`ncm-studio-windows-amd64.exe` 38.4 MB，`ncm-studio-linux-amd64` 38.7 MB |
| 版本链接 | https://github.com/w32394045-dotcom/ncm-studio/releases/tag/v1.7.9 |
| CI 耗时 | 第一次失败 run 20:54:44 建 run、约 2 分钟后在 test 失败；修复后 run 21:01:16 → 21:14:15（约 13 分钟，含 test、binaries、windows-setup、linux-packages、release）。本机此前的慢主要是冷编译 + 与其它工作抢 CPU，CI runner 的 `binaries` 没逐秒记录起止。**待改进**：拆 matrix 并行（见下） |

### 坑 / 订正（已发生）

| # | 症状 | 根因 | 修法 | 防复发 |
| --- | --- | --- | --- | --- |
| 1 | 自动重拉在固定订阅上无限循环，测试 30 秒超时、订阅被拉 30 次 | `importLocked()` 每次重拉都把 `refetchCount` 清零，`recover()` 的上限判断永远 0 | 把清零挪到**手动** `Import()` / 手动 `markRefetch`；自动路径只在 `acquire` 选到可用节点时清零 | 固定订阅测试断言拉取次数恰为 `1 + MaxRefetch` |
| 2 | 预期重拉后节点数 2，实际 1 | 设计上重拉是"用新列表替换节点集"，不是累加；旧节点不在新列表时被移除 | 调整测试断言：节点=1（新节点）、IP 历史=2；同 ID 节点保留状态 | 文档写清「重拉替换节点集」 |
| 3 | Linux CI 失败 `latency = 0, want > 0` | 回环探测在 1 毫秒分辨率内完成，0 ms 是合法值 | 断言改为 `< 0` 才报错（commit `aa06698`）；删 tag 重推 | 本地 Windows 上是 1–2 ms，无法暴露；此类断言必须在 CI 跑过 |
| 4 | `go run -tags with_quic ./tools/sbspike` 报一堆 missing go.sum entry | 引入 sing-box 后需要 `go mod tidy` 拉齐间接依赖 | `go get github.com/sagernet/sing-box@v1.14.11` → `go mod tidy`（go.sum 54,580 B） | 后续改 import 后先 tidy |
| 5 | CI 构建必须带 `-tags with_quic` | sing-box 的 hysteria2/tuic 注册在 `with_quic` 构建标签后面；不带 tag 时这些 outbound 类型未知，建 box 失败 | 改 `.github/workflows/build.yml`：android 编译与 matrix 构建都加 `-tags with_quic`；README 的 Build 命令也加 | `go build ./...`（无 tag）仍能过，但**发布必须检查 tag** |
| 6 | 手改文件偶发 `ReplaceFileW EIO (Win32 1175)` | 本机杀毒/索引瞬时占用，非代码问题 | 重试即可（多次发生） | 无 |

### 待真机 / 遗留（写清楚，不冒充已验证）

- **真实订阅从未测试**（用户未提供，明确说隐私）。因此以下均**未验证**：真实节点握手/协议字段是否被 sing-box 接受、真实出口 IP 是否去重、网易云对真实代理 IP 是否仍限流、冷却 5 分钟是否够、跨地区是否可用。只验证了：本地假代理与假 https 响应下的逻辑；以及对真实网易云 API 的未代理直连探测（sing-box 启动 smoke 中曾直连 `music.163.com` 得到 200，记录在工具输出里，不是在池模式下）。
- Clash YAML 订阅不支持；遇到时页面报错并提示向订阅方要 v2rayN 链接列表或 sing-box JSON。
- 不带 `with_quic` tag 的本地构建：解析器仍会收 hysteria2/tuic 节点，但 box 起不来 → 池不可用。README 已把 `-tags with_quic` 写进 Build 命令。
- 没有做 UI 人工点击验证（无真实订阅）；只做了 JS 语法 / 静态检查。等用户导入后才知道实际体验。
- CI 的 `binaries` 仍是顺序编 10 个目标（本次 run 总耗时约 13 分钟，未逐 job 记录）。改进方向见下一节。
- 订阅 URL 与节点凭据保存在 `<workspace>/ippool.json`（0600），不加密；用户需自行保管。
- `Snapshot` 里的 `lastError` 等是服务端英文/中文混合文本，页面直接显示；没有做本地化。

### 收尾（2026-12-23 晚）

- 用户指出 GitHub 仓库顶部简介仍是旧文案；已把 GitHub repo `description` 更新为：*"NetEase .ncm to tagged FLAC/MP3 in one Go binary: lyrics backfill and AI translation, cover editor and batch writes, album-artist repair, every-tag manual editing, and an app-local IP pool (embedded sing-box) that rotates egress IPs on rate limits. Built-in web UI in five languages."*（API PATCH 已实测返回新值；`README.md` 默认页经 GitHub API 读回与本地一致、含 IP 池节）。
- `README.md` / `README.zh.md`：重写开头「它能做什么」概览（解密、补信息、歌词翻译、封面批量、专辑、高级编辑、IP 池、慢盘、平台/语言）；Build 命令加 `-tags with_quic`；修正「打开 8080」为打印地址/`-port`。
- 本地工程日志即本文件 `docs/DEVLOG.md`。

## v1.7.8 · 专辑艺人统一 + 高级编辑独立标签页（2026-12-23 下午）

### 起因

用户发来 Salt Player 三张卡截图：「再次出现问题还是专辑上问题出现了虽然专辑号id都一样但是音乐人不一样有的多有的少」。读 `D:\ncm-music` 的 Vorbis comment（**只读**，临时 Go 程序 `tools/dumpcom`，已删）：专辑 172240 的 19 首个个 `ALBUM`=Yo-Yo Ma Plays Ennio Morricone、日期 2010、碟 1、曲目 1–19 齐全，但 `ALBUMARTIST` 三种：`马友友,Ennio Morricone,Roma Sinfonietta`×16、`马友友,Ennio Morricone`×2、`马友友,Roma Sinfonietta,Ennio Morricone`×1。`ARTIST` 也各不相同。播放器按 (专辑, 专辑艺人) 归并 → 三张卡。整库扫描共 **6 张**专辑的 ALBUMARTIST 不一致或缺失：172240、2301092、2627983、80012253、158330259（62 首全空）、70290（2 首全空）；3 首没有专辑编号（Bob Acri - Sleep Away、Fasetya - Oceans、Various Artists - Sound library…）；1 个 `.flac` 前 16 字节全 0 读不了标签（Martynas - Traditional Hava Nagila.flac）。

随后用户补充：「oh对还有把高级编辑独立出来」。

### 改动

- `internal/lyric/album.go`：`Album.Artists []string` 读 `album.artists`（fallback `album.artist`），`ArtistText()` 用 `", "` 连接；测试 `TestAlbumReadsTheReleaseArtistCredit`。
- `internal/pipeline/pipeline.go` `fillReleaseTags`：空 `tags.AlbumArtist` 时写 `album.ArtistText()`（新转出的文件不再取第一个 ARTIST）。
- `internal/tag/album.go`（新）：`SetAlbumCredit` —— ALBUMARTIST/TPE2 总是替换成专辑级艺人（删重复行）；`ALBUM`/`DATE`/`DISCNUMBER`（MP3 TYER/TPOS）只在文件无可读值时补；`ARTIST` 与其它字段、音频都不动；借 `Entries/SetEntries` 重写标签块。`AudioInfo.AlbumArtist` 读回。
- `internal/web/albums.go`（新）+ 路由 `GET /api/albums`、`POST /api/albums/unify`：按 `NETEASE_ALBUM_ID` 分组统计不同 `ALBUMARTIST`；`NeedsFix` = ≥2 个文件且（值不唯一或为空）；`POST` 按需拉专辑接口取 `album.artists`/`album.Name`/`album.Year`/`disc`，用 `SetAlbumCredit` 逐首顺序写；返回每张专辑 `changed/already/failed/error`；无专辑号的不进分组；API 失败或 `album.artists` 为空整张不动并写明原因。
- UI：新增「专辑」标签页（缩略：按专辑分组列出各写法、每张「统一这张专辑」/「全部统一」、确认框、结果显示/重扫）；「高级编辑」从封面对话框独立成顶级标签页（`panel-tags`，`/api/audio` 列表，`writable` 才给按钮；封面编辑器入口保留）。顺手修 v1.7.7 的 `#i-edit` 图标不存在 → 换成已有 `#i-pencil`。
- 文档：README/README.zh 两节 + DEVELOPMENT 条目；release-notes 更新到 v1.7.8。

### 验证（已实测）

- `go test -count=1 ./internal/tag ./internal/lyric ./internal/web ./internal/pipeline` 等通过；全量 `go test ./...` 通过（v1.7.8 发布前）。
- `internal/tag/album_test.go`：FLAC/MP3 fixture 上 ALBUMARTIST 被替换、ARTIST/Title/Album/Year/Disc/Cover 保留、音频指纹不变；第二次调用 `changed=false`；缺的专辑/年份/碟号补齐；空艺人返回 `ErrNoAlbumArtist` 且文件不变。
- `internal/web/albums_test.go`：扫描分组、单专辑统一、全部统一只处理不一致的专辑、未知专辑不动；真实文件副本（72,833,446 B 的 FLAC）上 `SetAlbumCredit`：`AA 马友友,Ennio Morricone` → `马友友`，音频指纹一致，二次 changed=false。
- 静态：5 语言 596 key 全齐、JS `bun build` OK。
- 发布：v1.7.8，release id `494495601`，17 assets，sha256 与 checksums 一致（setup `33bbb41f…`），ProductVersion 1.7.8；CI run `51323418094` success（19:41→19:46，约 4.5 分钟，sing-box 之前）。

### 待真机 / 遗留

- 用户未在 Salt Player 里实际验证；改完需要 **在 Salt Player 重新扫描媒体库**（它缓存了旧的专辑分组）。
- 158330259 的 7 个 MP3 标签 Title/Artist 仍为空；专辑修复只补 ALBUM/DATE/DISCNUMBER/ALBUMARTIST，不补标题和歌手（属补信息页）。
- `SetAlbumCredit` 不处理 FLAC 的 `ALBUM ARTIST`（带空格）旧拼写变体。

## 待办 / 下一轮候选

1. ~~把 CI 的 10 个平台拆成 matrix 并行跑~~ —— 已在 v1.7.10 完成并在 run `51342849450` 实跑成功（10 legs 约 2 分钟）。
2. 用用户的真实订阅实测 IP 池（节点协议兼容、出口 IP 去重、405→换 IP 是否成功、冷却时长）。
3. 视需要加 Clash YAML 解析。
4. 用 `with_quic` 之外的无 tag 本地构建：可考虑在解析阶段识别 qUIc 节点不可用时明确跳过而不是让 box 起不来。
