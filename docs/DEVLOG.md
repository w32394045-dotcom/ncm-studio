# NCM Studio 工程日志

> 标注规则：**已实测** = 本机/CI 真跑过并有输出；**待真机 / 待人工** = 机器测不到或本会话没有条件做；**推断** = 没验证的判断。旧节日期为 2026-12-23，以下新节标题各自写日期（Asia/Shanghai）。

## v1.7.12 · 折叠同名 + 跨 ID 曲序匹配 + 可选歌曲身份对齐；转换无歌词不再算失败（2026-12-26 下午）

### 用户反馈 / 现场（已实测，只读）

用户在 v1.7.11 后发两张播放器截图：同一张 Kleiber 贝多芬《第五交响曲》仍显示成两张卡——
「光盘 1 · 3 首 / 23:21」（音轨 5、7、8）和「光盘 1 · 1 首 / 10:00」（音轨 2）。原话：
「好像还是音乐人未对齐加乱写你先调查是什么原因这是一个专辑的」。

只读 `tag.Entries` + `tag.Inspect` 检查 `D:\ncm-music` 里的 4 个 `*Carlos Kleiber*.flac`：

| 文件 | NETEASE_ALBUM_ID | ALBUM | ALBUMARTIST | Track | 最近改写 |
| --- | --- | --- | --- | --- | --- |
| I. Allegro con brio | 152843763 | Beethoven: Symphonies Nos. **5** & 7 | Wiener Philharmoniker, **Ludwig van Beethoven**, Carlos Kleiber | 5 | 11:46:32 |
| II. Andante con moto | **447178** | Beethoven: Symphonies Nos.**5** & 7 | Wiener Philharmoniker, Carlos Kleiber | **2** | 11:46:54 |
| III. Allegro | 152843763 | 同 I | 同 I | 7 | 11:47:08 |
| IV. Allegro | 152843763 | 同 I | 同 I | 8 | 11:47:14 |

公开接口 `GET /api/v1/album/152843763` 与 `/447178` 对查（已实测）：

- 两条都称 1995 年、8 首、同样的录音。152843763：`album.artists = Wiener Philharmoniker | Ludwig van Beethoven | Carlos Kleiber`，company `Deutsche Grammophon (DG)`，曲序**第七在前**（第五的四个乐章是 5–8）；447178：`album.artists = Wiener Philharmoniker | Carlos Kleiber`，company `环球唱片`，曲序**第五在前**（第五的四个乐章是 1–4）。
- 四条文件的**当前封面**都是同一张 672744 字节（digest `e0289f1b57dc`）；封面库里这 4 个音频指纹**没有任何 original 记录**（`covers/` 没有对应 meta）。
- 所以根因不是“写乱”：是网易云把同一套录音收录成两条元数据不一致的目录条目。v1.7.11 之前的
  「统一」按各自编号写各自的 `album.artists` → 专辑艺人不同；标题差一个空格 → 专辑名不同；
  曲序来自两套 1–4 / 5–8 的编号 → 音轨 2 与 5/7/8 混在一起。
- v1.7.11 没处理它：`albumNameKey` 当时只 `TrimSpace+ToLower`，`Nos. 5 & 7` 与 `Nos.5 & 7`
  不是同名候选；这 4 个文件没有 original，本来也不会自动配色；合并时目标曲目表没有源
  `musicID=4430599`，只走 `album.Tracks[musicID]` 会保留旧音轨 2。**三个缺口都对上了。**

### 用户确认后的方案

- 用户：「那你继续，就是建议就是增加一个选项就是根据对齐这个专辑号同时对齐这个id等信息你觉得怎么样」→ 讨论后确认：在封面合并下加一个**默认关闭**的选项，勾上后同时按目标专辑曲目对齐 **歌曲 ID + 歌名 + 歌手**；只想要歌曲 ID 就不要，但最终按四项做。
- 用户同时报历史遗留：「转换在一首音乐无歌词时会报错限流/失败这点补资讯那一块已经修复这一块还没有」。

### 改动（已落盘）

| 文件 | 改动 |
| --- | --- |
| `internal/web/albums.go` | `albumNameKey` 改为 `foldTextKey`：只保留字母/数字、lower、全角 ASCII 折半角（标点/空格/全角差异不再是不同名）；`albumFile.title`；`targetTrackFor` 先 `album.Tracks[musicID]`（`No!=0`），没有时按 `foldTextKey(title)` 对 `AlbumTrack.Title` 做唯一匹配；歧义/未命中返回 !ok |
| `internal/web/albums.go` | `POST /api/albums/cover-align` 新增 `alignTrack` 请求字段、`TrackAligned/TrackUnmatched` 结果与汇总；`albumCoverMergeResult` 增加计数；命中时给 `AlbumMembership` 传 `MusicID/Title/Artists/ArtistIDs` |
| `internal/lyric/album.go` | `AlbumTrack` 增加 `Title/Artists/ArtistIDs`；`albumSong` 读 `name`/`ar`（`albumArtist` 加 `ID`） |
| `internal/tag/album.go` | `AlbumMembership` 增加可选 `MusicID/Title/Artists/ArtistIDs`；`SetAlbumMembership` 的 `fieldGroup` 支持多值（FLAC `ARTIST` 每名一条，MP3 一条 `TPE1` 以 `", "` 连接），并一次重写 `NETEASE_MUSIC_ID`/`TITLE`/`ARTIST`/`NETEASE_ARTIST_IDS`；零/空保持原值 |
| `internal/web/static/index.html` | 封面工具区新增 `#albumCoverAlignTrack`（localStorage `albumCoverAlignTrack`，默认关）；确认框追加选项说明；结果行追加对齐/未匹配计数；`albumNormName` 改 `NFKC + lower + 去除 [^\p{L}\p{N}]` 与 Go 对齐 |
| `internal/web/static/i18n.json` | v1.7.12 新增 5 个 key × 5 语言 = 25；总 684 key/语言；UI 引用 630 |
| `internal/pipeline/pipeline.go` | `Result` 新增 `LyricsNone`、`LyricsFailed`；ErrNotFound → `LyricsNone=true` 且不再加 warning；其他 Fetch 错误 → `LyricsFailed=true` + warning |
| `main.go` + `main_test.go` | `lyricResultState(res) (state, confirmedNone)`：Lyrics!=nil→ok；LyricsNone→none+confirmed；LyricsFailed 或其它 warning→failed；否则 none 不确认。只有 confirmedNone 才 `MarkNoLyrics`，ok 才 `ClearNoLyrics`；不再用 `len(Warnings)>0` 一刀切 |
| README / README.zh / DEVELOPMENT / release-notes | 折叠同名、曲序匹配、可选歌曲身份对齐、转换无歌词规则；v1.7.12 发布说明 |

**规则**：

- 折叠同名：`Beethoven: Symphonies Nos. 5 & 7` 与 `Nos.5 & 7` 现在 `albumNameKey` 都为
  `beethovensymphoniesnos57`；用户库只读重算：**同名多 ID 组从 3 组变 4 组**（新增 Kleiber 3:1；
  原三组 62:1、7:2、5:1 不变），`foldTextKey("…Op. 67II. Andante con moto") == foldTextKey("…Op. 67:II. Andante con moto") == "symphonyno5incminorop67iiandanteconmoto"`。
- 无 original 的组仍**不配色**、不自动判定；选中第一张时提示「这张没有可用的原始封面记录」，
  没有红框；勾另一张时弹「原始封面不同」（正文说明没有可用记录无法确认）→ 确认「仍要合并」
  → 合并。服务端无 `force` 仍 409 不写。
- 曲序：目标没有相同 `musicID` 时，唯一折叠标题匹配。用户那首源 `musicID=4430599`、目标对应
  `1987499601`，会把 `TRACKNUMBER` 写成目标 `no=6`、`DISCNUMBER=1`。
- 可选项：`alignTrack=true` 且唯一命中目标曲目时另写 `NETEASE_MUSIC_ID=目标曲目ID`、
  `TITLE=目标曲目名`、`ARTIST=目标曲目 ar[].name`（FLAC 多条/MP3 单条）、
  `NETEASE_ARTIST_IDS=ar[].id 逗号列表`；未命中时四项保留原值，结果计数
  `trackAligned/trackUnmatched`，页面结果行显示「歌曲 ID、歌名、歌手已对齐 N 首」/
  「有 N 首…保留原…」。`ALIGNTRACK` 关时完全不碰这四项。
- 无歌词：`ErrNotFound`（空 lrc / uncollected / 纯音乐占位）→ `LyricsNone`；转换结果
  `lyricState="none"`，行文显示「无歌词」而非「歌词获取失败」，`SearchLimited=false` 不排限流
  重试；`MarkNoLyrics` 只给 `confirmedNone`。真正 HTTP/api code/网络错误保持 `LyricsFailed`
  +warning+failed。`LyricsOff`/没找到 id 的 none 不写成「已确认无歌词」。

### 验证（已实测）

- `gofmt -l .`（先清掉临时目录后）无输出；`go vet ./...` 无输出。
- `go test -tags "with_quic with_utls" -count=1 ./...`：**12 个测试包全部 ok**（`ncm-studio`、lyric、pipeline、tag、web 等全过；最后一次耗时见终端输出）。新增/改动测试：
  - `TestAlbumCoverAlignFoldsNamesAndOptionallyAlignsTrackIdentity`（subtests release-only / release+track identity）：真实服务 + 3 个多数文件 (930001) 对 1 个少数 (930002)，标题 `Symphony: Nos. 5 & 7` vs `Nos.5 & 7`；无 original 时无 force 409 不改文件；force 后 target 930001、Track 6/Disc 1；release-only 保留 `MusicID/TITLE/ARTIST/ArtistIDs`；alignTrack 后源变 `9300102`、目标标题、三歌手 `Orchestra|Conductor|Composer`、IDs 11/12/13；音频指纹、封面、歌词保留。
  - `TestTargetTrackForPrefersTheMusicIDAndRejectsAmbiguousTitles`：同 ID 优先、折叠标题唯一命中、两个同名目标 → 拒绝、未编号 → 拒绝、空标题 → 拒绝。
  - `TestSetAlbumMembershipAlignsTrackIdentityWhenGiven`：FLAC + MP3，`TITLE`/`ARTIST`/`NETEASE_MUSIC_ID`/`NETEASE_ARTIST_IDS` 与专辑字段一次写入；FLAC 3 条 ARTIST，MP3 一条 TPE1；第二次调用 changed=false。
  - `TestProcessReportsNoLyricsAsAnAnswerNotAFailure`：纯音乐占位 → `LyricsNone=true`、`LyricsFailed/SearchLimited=false`、无 warning、无 .lrc、文件 MusicID/Title/Album 正常且无歌词。
  - `TestProcessKeepsARealLyricFailureAsFailed`：api code 405 → `LyricsFailed=true`+warning、不是 none。
  - `TestLyricResultStateSeparatesNoLyricsFromFailure`（main）：9 个 case（nil、ok、none、none+warning、failed、search refused、search unsure、没请求、ok+warning）。
- 静态：`bun tools/check-static.cjs` → UI 引用 630 key、5 语言全有、表 684 key/语言、15 项 path helper 通过；抽 `<script>` 做 `bun build` → **227.60 KB** OK。
- **Playwright 端到端**（Chrome Beta headless，locale zh-CN；v1.7.12 带 `with_quic with_utls` 的真实二进制；临时 config/workspace；4 个合成小 FLAC 用真实网易云 ID `152843763`/`447178`、真实曲名与 musicID，实际二进制调用真实公开专辑接口）：
  1. 打开封面开关扫描 → 2 行（`152843763` 3 首、`447178` 1 首），尽管原始标题差一个空格；因为有折叠同名，两行都有勾选框；**无 original 记录 → `.album-frame` 0**，两行都显示「无原始封面记录」；新选项可见且默认未勾。
  2. 勾 `152843763` → 仍无 `.album-same`（无 original 不能标红），摘要显示「已选编号 152843763：这张没有可用的原始封面记录…」；合并按钮隐藏。
  3. 勾 `447178` → 弹「原始封面不同」，正文「编号 447178 没有可用的原始封面记录（或记录不一致）…仍要把编号 447178 并入选中的专辑吗？」；点确认后才选中；合并按钮出现。
  4. 选项仍关时点「合并所选」→ 确认框**不含**「同时对齐歌曲 ID」；取消后选择保留。
  5. 勾上选项再点合并 → 确认框含「同时对齐歌曲 ID、歌名和歌手…NETEASE_MUSIC_ID、TITLE、ARTIST 和 NETEASE_ARTIST_IDS」；确认后页面自动重扫：`447178` 行消失、剩 1 行 `152843763` 显示 4 首，`#albumResult` 两行：「…已并入 1 首，已在目标 0 首，失败 0 首」「歌曲 ID、歌名、歌手已对齐 1 首」；无 console/page error。
  - E2E 合并后的临时文件 `m2.flac` 实际标签（Go `tag.Inspect` 读回）：`AlbumID=152843763, MusicID=1987499601, Title="Symphony No. 5 in C Minor, Op. 67:II. Andante con moto", Album="Beethoven: Symphonies Nos. 5 & 7", AlbumArtist="Wiener Philharmoniker, Ludwig van Beethoven, Carlos Kleiber", Year=1995, Track=6, Disc=1, Label="Deutsche Grammophon (DG)", Artists=["Wiener Philharmoniker","Carlos Kleiber","Ludwig van Beethoven"], ArtistIDs=[105286,31032,38731], HasCover=true`；`ARTIST` 三条、`NETEASE_ARTIST_IDS="105286,31032,38731"`。**与用户真实文件应有的目标一致，但只在临时副本中执行。**
  - 截图（合成夹具）：`docs/v1.7.12-folded-names-no-original.png`（折叠同名两行/新选项/无 original）、`docs/v1.7.12-no-original-warning.png`（警告）、`docs/v1.7.12-track-align-confirm.png`（含可选对齐的确认）、`docs/v1.7.12-after-track-align.png`（一行 4 首 + 两行结果）。

### 坑

| # | 症状 | 根因 | 修法 | 防复发 |
| --- | --- | --- | --- | --- |
| 1 | v1.7.11 说“同名多 ID”，用户的 Kleiber 却连勾选框都没出现 | `albumNameKey` 只 trim+lower，`Nos. 5 & 7` 与 `Nos.5 & 7` 不同；网易云重复条目常见标点/空格差异 | Go `foldTextKey` 只留字母数字 + 小写 + 全角折半角；JS `albumNormName` NFKC+lower+剥离标点，两端口径一致 | 单测 `albumNameKey` 多种写法 + web 端到端用真实 `152843763`/`447178` 名字；真实库只读复算 4 组 |
| 2 | 并了以后曲序还是 2，和 5/7/8 对不上 | 目标专辑曲目表使用另一套歌曲 ID（1987499601 vs 4430599），旧代码只查 `album.Tracks[musicID]` | `targetTrackFor` 先 musicID，后唯一折叠标题匹配；歧义/未找到保留旧值 | web 测试 + 真实 API 合成 E2E 断言 2→6；`TestTargetTrackFor…` |
| 3 | 转换一首纯音乐/无歌词歌，行文「歌词获取失败」，也不写 `no-lyrics.json` | `pipeline.Process` 把 ErrNotFound 放进 `Warnings`；main 用 `len(Warnings)>0 → lyricState="failed"`，无法区分无歌词和真失败，且 MarkNoLyrics 条件错位 | `Result.LyricsNone/LyricsFailed` 两旗；ErrNotFound 不再 warning；`lyricResultState` 显式三分，只有 confirmedNone MarkNoLyrics | pipeline 两条测试（纯音乐占位→none，405→failed）+ main 9 case 单测 |
| 4 | （差点）歌词关闭或没找到 ID 的转换也被写成「已确认无歌词」 | 旧 main 只要 `lyricState=="none"` 就 MarkNoLyrics；none 同时表示没请求 | 只有 `confirmedNone` 才 MarkNoLyrics；其它 none 不清不写 | `TestLyricResultStateSeparatesNoLyricsFromFailure` 断言 confirmed 位 |

### v1.7.12 发版结果（已实测）

- commit `27c2c79`（`albums: fold duplicate album names, map tracks across ids, align song identity; convert: no lyrics is not a failure (v1.7.12)`），tag `v1.7.12`；main 已推。
- CI run `51903512811` **success**：创建 05:33:02Z → 结束 05:41:03Z（约 **8 分 01 秒**）。`test` 05:33:10Z→05:36:37Z success（带 `with_quic with_utls`）；10 个 `compile` legs 全部 success；`binaries` 05:38:08Z→05:39:39Z success；`windows-setup`、`linux-packages` success；`release` 05:40:23Z→05:41:03Z success。
- Release `v1.7.12`：release id `498085104`，17 assets，`draft=false`、`prerelease=false`，published 05:41:00Z；release body 含「折叠」/「无歌词」说明。
- 产物校验：`ncm-studio-1.7.12-windows-amd64-setup.exe` 10,871,068 B，sha256 `2a50f929b346a0fe55af706de2cdfbcee4b1b928cc6b47bad4f4e0790cfc2204`，与 `checksums.txt` 和 GitHub asset digest 三方一致；下载后 `ProductVersion` / `FileVersion` = **1.7.12**。
- 链接：https://github.com/w32394045-dotcom/ncm-studio/releases/tag/v1.7.12

### 待真机

- **未在用户真实 `D:\ncm-music` 上执行合并**：只读复算过折叠分组（4 组），未改这四个 Kleiber 文件；用户装 v1.7.12 后需自行：专辑 → 打开封面开关 → 扫描 → 勾 `152843763`（3 首）→ 勾 `447178`（1 首）→ 警告点「仍要合并」→ 勾「合并时同时对齐歌曲 ID、歌名和歌手」→「合并所选」→ 确认。预期得到一行 4 首、Track 6。
- 合并会改写源文件的 `NETEASE_MUSIC_ID/TITLE/ARTIST`（选了可选开关时）；文件已有歌词/翻译原样保留，但以后按新 ID 查歌词/封面。没有在真实文件上验证歌词/翻译是否受播放器显示影响。
- 非中英文案母语校对待人工。

## v1.7.11 · 专辑页按「原始封面」强制对齐同名多编号（2026-12-26）

### 需求原话与最终交互

用户原话（按时间）：

> 「在专辑里面增加使用封面强制对齐（因为有的时候资讯一个名有好几个id）就是看封面然后就是封面如果是同一批则说明他们是一个专辑此时将少数的那个合并到多数那个专辑里这个是个独立的开关因为有时确实可能误判同时判断应该取用那个第一次封面而不是现音频里面的封面」
>
> 「是的就是原始封面」
>
> 「这个封面对齐按钮打开后就显示那个和那个可以对齐……绿框圈住两个/多个专辑那这时用户就可以选择两个/多个专辑进行合并……如果选择第一个那他后面……红色框圈出和他图片相同的专辑如果此时用户还是选择了其他的那就弹出提示……这个和这个图片并不一样是否继续合并」
>
> 「就是封面相同的专辑假设他有好几个这种的就用随机颜色圈出每一批然后选择其中一批其他圈就消失」

- **初始方案被订正**：起初打算开关打开就直接列出「可对齐」计划、绿框 + 自动多数合并按钮。用户随后把交互改成：**按原始封面分批、每批随机颜色；选第一张后其他颜色的框消失，和它原始封面相同的同名专辑改套红框；手选两张以上再合并；勾没有红框的专辑先警告**。实现按最终交互。
- **「原始封面」= 封面库的 `original`**（封面编辑器「真·原始封面」：第一次打开该文件时保存的那张），不是音频现在携带的封面。用户确认：「是的就是原始封面」。

### 只读基线（已实测）

- 真实工作区 `C:\Users\ptfm\Downloads\ncm-studio-data`（`config.json` 的 `workspace`）与曲库 `D:\ncm-music` 只做只读检查：读到 249 个可读 FLAC/MP3，**3 组「专辑名相同但专辑编号不同」**（曲目数分别 62:1、7:2、5:1）；封面库 35 个带 `meta.json` 的目录，22 个 `original` 能对上现存文件；3 组的 original 记录都不完整（分别 1/63、0/9、2/6）。
- 若拿当前封面判断，这 3 组当前封面在组内全部相同、都会被并；**只认 original 时只有 1 组（5:1）两边都有记录且一致，可自动判定**。这印证了「没记录不猜、当前封面不算证据」；UI 必须把「没记录/记录不一致」明确告诉用户，并允许警告后的强制合并。
- 本会话没有改动 `D:\ncm-music`，也没有在真实库执行合并；它只是只读统计。

### 实现（已落盘）

| 文件 | 改动 |
| --- | --- |
| `internal/cover/library.go` | 新增 `Store.OriginalForAudio(hash)`：按音频指纹只读 `meta.json` 的 `original`，**不创建目录/库**。`Library(hash)` 保持编辑入口的创建行为 |
| `internal/tag/album.go` | 新增 `AlbumMembership` 与 `SetAlbumMembership`：一次 `SetEntries` 把来源文件改到目标发行版。FLAC/MP3 都覆盖：`ALBUMARTIST`/`TPE2`、`ALBUM`/`TALB`、日期（FLAC 同时清 `YEAR`，MP3 清 `TDRC`）、`DISCNUMBER`/`TPOS`、`TRACKNUMBER`/`TRCK`、`LABEL`/`TPUB`、`NETEASE_ALBUM_ID`；目标未知的零/空值保留旧值；`ARTIST`、标题、MusicID、歌词、封面、音频不动。幂等 |
| `internal/web/albums.go` + `server.go` | `GET /api/albums?...&coverAlign=1`：只对「同名多编号」的组，按文件指纹读 `original`，汇总 `originalCover`（唯一 digest）、`originalCoverPath`、`originalCoverCount`、`originalCoverConflict`；正常扫描（不带参数）不哈希、无新增字段。`POST /api/albums/cover-align`：同名多编号手选合并 |
| `internal/web/static/index.html` | 独立 checkbox + 选择/清空/合并所选；按「专辑名 trim+lower 相同 + 非空 original digest 相同」分批随机调色；首勾后其它颜色消失+同批红框；无红框选择 `askConfirm`；合并确认；结果写进 `#albumResult` |
| `internal/web/static/i18n.json` | 新增 25 个 key × 5 语言（`albums.cover*`），全表 679 key/语言 |
| `README.md` / `README.zh.md` / `DEVELOPMENT.md` | 顶部功能、专辑页说明、新「按原始封面强制对齐」小节；开发不变量 |
| `packaging/release-notes.sh` | 「这一版」换成 v1.7.11，原 v1.7.10 保留为上一版 |

**服务端规则（`handleAlbumCoverAlign`）**：

- 请求 `{dir, recursive, albumIds[按选择顺序], force}`；至少 2 个不同 id；它们必须同名（trim+lower，非空），否则 400；任一 id 已不在扫描结果也 400。
- 重新计算每个所选 id 的 original 证据。`force=false` 时，第一个与任一其它 id 的 digest 必须都非空且相等，否则 **409，且不写任何文件**。`force=true` 仅由页面在用户确认过警告后发送。
- 目标 = 所选里 `tracks` 最多的 id（并列取选择顺序第一个）；其余为 sources。目标自己的文件不重写。目录 `album.artists` 为空/取不到目录 → 整个结果带 `error`，来源不动。
- 来源文件逐个 `SetAlbumMembership`：`Album=目标组文件里的多数拼写`（不用目录名，避免合并后与多数文件拼写不一致）、`Artist=目标目录 album.artists`、`Year/Label=目标目录`、`Track/Disc` 仅当 `album.Tracks[musicID]` 存在时写入（用户库里那个少数文件不在目标曲目表里，因此保留旧曲序/碟号）。写入走 `acquireWrite` 信号量。
- **`OriginalForAudio` 只读**：`Store.Library` 会为每个查过的指纹建目录；扫描绝不能用它。

**页面规则**：

- 开关是 `localStorage` 的 `albumCoverAlign`（`saveUI`），默认关、每个浏览器记住；打开才发 `coverAlign=1` 的扫描。关掉恢复原列表（不显示勾选框/彩框/工具），「全部统一」不受影响。只有「同名多编号」的专辑有勾选框与封面记录 chip（有记录 / 无记录 / 记录不一致）。
- 批次 = 同名 + 同一非空 `originalCover` 且至少 2 个 id；每批从**无红色**调色板随机取一色（`--album-frame`）。初次扫描 2 批 → 同批同色、不同批不同色；单 id 批次、无记录、`originalCoverConflict` 不配色。
- 首次勾选成为 anchor：页面不再显示任何 `album-frame`；`coverSame(anchor,g)` 的行（含 anchor）加 `.album-same` 红框。其它同名行仍可选但无红框；勾它们先 `askConfirm`（标题「原始封面不同」，正文分「图片不一样」/「没有可用记录或记录不一致」两种，`danger:true`，确认按钮「仍要合并」）。取消 → 取消勾选、红框不变；确认 → 选中、`coverForce=true`。`refreshAlbumCoverForce` 每次按 anchor 重算（退掉有问题的可选可撤销强制标记）。清空/取消选择颜色回来。
- 至少 2 张才显示「合并所选」；摘要实时算目标（`tracks` 最多，并列先选）与来源；最终确认 `askConfirm` 写清目标、来源 id、首数、改哪些字段；有强制来源时正文追加「注意：你选择了原始封面不同（或没有记录）的专辑……强制合并」，按钮 danger。提交 `force`；成功后清选择、重扫。

### 验证（已实测）

- `gofmt -l .` 无输出；`go vet ./...` 无输出。
- `go test -tags "with_quic with_utls" -count=1 ./...`：**全部 12 个包 ok**（`internal/cover` 2.777s、`internal/tag` 7.788s、`internal/web` 7.388s；其余 9 个包也全 ok，耗时见当次终端输出）。
  - 新增 `TestOriginalForAudioReadsWithoutCreatingALibrary`：original 可读、重启后仍在、只有 history 时无 original、未知指纹不创建目录。
  - 新增 `TestSetAlbumMembershipMovesTheReleaseInOneRewrite` / `LeavesUnknownFieldsAlone` / `RefusesInvalidMoves`：FLAC+MP3 都过；字段、替代拼写清理、幂等、未知值保留、音频指纹不变、cover/lyrics/ARTIST 保留。
  - 新增 `TestAlbumCoverAlignMergesOnlyByRecordedOriginalCover`：10 个文件、4 个目标/来源组；断言 scan 只回 original（当前封面与 original 不同也不影响）、扫描不新建封面目录（8 个记录）、选择序 `[910008,910002,910001]` 仍以多数 910001 为目标且移 2 首、来源文件字段/曲序（含不在目标曲目表时保留旧值）、目标字节未动、原封面不同的 409 + force 成功、无 original 的 409 + force 成功、同名但不同名 400、并列取先选（910007）、重扫 910001 变 5 首且 910002/910008 消失。
- 静态：`bun tools/check-static.cjs` → UI 引用 625 key、5 语言全有、679 key/语言、15 项 path helper 全过；`bun tools/check-workflows.cjs` → 通过；`bun build` 抽出脚本 → 226.41 KB 成功；`bash -n packaging/release-notes.sh` → exit 0。
- **Playwright 端到端**（Chrome Beta headless、locale zh-CN、v1.7.11 带 `with_quic with_utls` 的真实二进制、临时 config/workspace/曲库，合成 6 个 FLAC / 5 个同 id）：`.tmp_e2e` 测试脚本全部断言通过、无 console/page error。实际点过的路径：
  1. 开关关 → `#albumCoverTools` 隐藏、无彩框、无勾选框；
  2. 开 → 4 个 `.album-frame`：A 批 2 行同色、B 批 2 行同色且与 A 不同（本次运行 A `#4338CA`、B `#0891B2`，每扫描随机）；C 单 id 无框；5 个复选框；
  3. 勾 157091789 → `.album-same` 2 行、`.album-frame` 0；摘要文案出现；合并按钮仍隐藏；
  4. 勾不同 original 的 999999902 → 弹窗「原始封面不同」+ 两个 id 正文；取消 → 仍未勾、红框仍 2；再次勾 → 确认「仍要合并」→ 变已选、无红框、`已选 2 张`、合并按钮出现；
  5. 清空 → 4 个彩框恢复、无红框；勾 157091789 再勾 157091746 → 不再弹窗、合并按钮出现；点「合并所选」→ 确认框无强制字样；确认 → 结果 `已并入 1 首，已在目标 0 首，失败 0 首`；重扫后来源行消失、目标行 2→3 首、仅 B 批仍彩色；
  6. 再勾 157091789 + 不同 original 的 999999902 → 警告确认 → 合并确认正文含「强制合并」→ 确认 → 来源行消失、目标行 3→4 首、目标行出现 `原始封面记录不一致` chip（如实反映强制合并后的证据冲突）；
  7. 关开关 → 工具隐藏、无 `.album-frame/.album-same`。
  - 截图（测试夹具是合成的，不是用户曲库）：`docs/v1.7.11-cover-batches.png`（两批随机彩框）、`docs/v1.7.11-cover-warning.png`（「原始封面不同」确认框）、`docs/v1.7.11-after-merge.png`（强制合并后：目标 4 首 + 记录不一致 chip、结果行、toast）。
- 真实网易云公开专辑接口在这一步被实际二进制调用成功（查到目标专辑并写回），不是只靠 stub。

### 坑（都实际踩到）

| # | 症状 | 根因 | 修法 | 防复发 |
| --- | --- | --- | --- | --- |
| 1 | 只读检查真实工作区后 `covers/` 从 35 个带 meta 的目录变成 257 个，其中 222 个是空目录 | 检查脚本调了 `cover.Store.Library(hash)`，它按设计 `MkdirAll`（编辑入口） | 已删除这 222 个**确认为本次建的空目录**（无 meta、无文件），恢复 35；实现里新增只读 `OriginalForAudio`，扫描只用它 | `TestOriginalForAudioReadsWithoutCreatingALibrary` 断言无目录；`TestAlbumCoverAlign…` 断言扫描后 cover 目录数仍为 8（记录数） |
| 2 | E2E 第一次截图：还没勾任何专辑，A 批就显示红框；和「选中后同批红框」混淆 | 随机调色板含 `#B91C1C`（红） | 调色板去掉所有红色（改为 10 个非红色；fallback hue 限定 60–300），红色只留给 `.album-same` | E2E 重跑；截图 `v1.7.11-cover-batches.png` 确认初始着色与红色区分 |
| 3 | 测试夹具里 `t2.flac` 和 `u1.flac` 拿到同一 original（本应一个有一个无） | 测试的 `writeAlbumFixture` 用**文件名 rune 和**作音频种子，`t2` 与 `u1` 和相同 → 同音频指纹 → 同一个封面库条目 | 夹具改名 `z1.flac` 避开碰撞 | 真实音频指纹来自内容，不适用；测试保留显式注释 |
| 4 | 设计上差点直接自动「绿框 + 合并」 | 用户后来明确要手选、随机分批色、首勾后其它框消失、不同封面先问 | 改为交互式选择 + 服务端 `force` 复验；多次需求都记录在本节 | 回归里的 E2E 逐条断言这些交互 |

### v1.7.11 发版结果（已实测）

- commit `b465d82`（`albums: force-align same-name albums by recorded original cover (v1.7.11)`），tag `v1.7.11`；main 已推。
- CI run `51899082196` **success**：创建 04:50:38Z → 结束 04:57:45Z（约 **7 分 07 秒**；v1.7.10 约 8.5 分钟）。`version` success；`test` 04:50:52Z→04:53:16Z success（带 `with_quic with_utls`）；10 个 `compile` matrix legs 全部 success（04:54:52Z 时都已 completed）；`binaries` 04:54:56Z→04:56:22Z success；`windows-setup`、`linux-packages` success；`release` 04:57:11Z→04:57:44Z success。
- Release `v1.7.11`：release id `498057287`，17 个 assets，`draft=false`、`prerelease=false`，published 04:57:43Z；release body 含「原始封面」说明。
- 产物校验：`ncm-studio-1.7.11-windows-amd64-setup.exe` 10,861,971 B，sha256 `ab2f0b02c3eeff4f4124098581edeca87458ecef7e296fb2c6caf1ba564c4f2e`，与 `checksums.txt` 和 GitHub asset digest 三方一致；下载后 `ProductVersion` / `FileVersion` = **1.7.11**。
- 链接：https://github.com/w32394045-dotcom/ncm-studio/releases/tag/v1.7.11

### 遗留 / 待真机

- **未在用户真实曲库执行合并**：只做了只读统计，没有点真实合并（用户自己决定装新版后用）。真实库首次开启开关时，预计只对同名多编号的候选组做指纹读取（推断：用户库约 78 个文件；没有记录耗时），更大曲库的扫描耗时未测。
- 五语言新增文案由本会话撰写，静态 key 全覆盖；非中英文案的母语校对是**待人工**。
- 强制合并后同一目标组可能既有 A 的 original 又有 B 的 original → 下次扫描显示「原始封面记录不一致」、不再自动配色；这是如实反映证据冲突，是否要在 UI 里提供「清理冲突记录」本轮未做（没有原始封面改写入口）——**待用户决定**。
- Chrome 端到端用的是本机 Chrome Beta headless，不是用户实际浏览器；真实浏览器 Ctrl+Shift+R 强刷与安装包升级路径待发版后用户确认。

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
