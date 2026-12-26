# 开发

主力平台是手机（Android arm64）和桌面，代码是纯 Go、**没有任何第三方依赖**
（`go.mod` 只有一行 module、一行 go 版本），前端是 `internal/web/static/` 下的
一个 `index.html` + 一个 `i18n.json`，用 `go:embed` 打进二进制。

## 构建与测试

```bash
go build ./...                       # 编译所有包
go test ./...                        # 全部测试
go vet ./...                         # 静态检查

go build -ldflags "-X main.buildVersion=1.0.0" -o ncmstudio .
GOOS=android GOARCH=arm64 CGO_ENABLED=0 \
  go build -ldflags "-X main.buildVersion=1.0.0" -o ncmstudio .
```

## 不装 Go 也能跑的两个静态检查

`internal/web` 里有两个测试会读前端的 `index.html` 和 `i18n.json`
（`TestEveryKeyTheUIRefersToExists`、`TestTranslationsCoverEveryKey`）。
在没有 Go 工具链的机器上改完前端之后，`tools/check-static.cjs` 是同样两件事的
Node 版本，几秒钟就能跑完：

```bash
node tools/check-static.cjs
```

它检查的是：

- `index.html` 里每一个 `t("…")` / `data-i18n` 的 key，五种语言（简中、繁中、英、日、韩）
  的表里都有；
- 五种语言的 key 集合完全一致（少一个 key 的语言会在界面上显示成 key 本身）；
- 这一轮新加的 key 确实在表里，而不是被总数掩盖过去。

改动前端之后先用它跑一遍，再跑 `go test ./...`。

## 目录

| 路径 | 作用 |
| --- | --- |
| `main.go` | 命令行参数、各页面用的 job pool 的组装 |
| `internal/ncm` | `.ncm` 容器解析与解密 |
| `internal/pipeline` | 一次解密的完整流程：解密 → 抓歌词 → 写标签 |
| `internal/tag` | FLAC / MP3 的标签读写（封面、歌词、平台 ID） |
| `internal/lyric` | 网易云接口客户端：搜索、歌词、缓存、限速 |
| `internal/backfill` | 已经解密好的文件的批量补歌词 / .lrc / AI 翻译 |
| `internal/cover` | 封面库（按音频指纹索引）与官方封面下载 |
| `internal/job` | 带进度、可取消的并发池 |
| `internal/store` | 设置、解密记录、指纹缓存 |
| `internal/web` | HTTP 路由、JSON API、内嵌的前端 |
| `internal/web/static` | 单页界面与五语言文案 |

## 约定

- 设置里存的是**值**，界面上的单位只是显示方式（大小过滤存字节数，
  顶上写着 KB/MB/GB 只影响怎么显示和怎么读回来）。
- **目录有四层语义，别混用**：`cfg.Dir` 只回答“去哪找 `.ncm` 来解密”；`cfg.Output` 是
  解出来的音频写到哪；`cfg.AudioRoot()`（`AudioDir`，空值表示跟随 `Output`）是“补歌词 /
  歌詞檔案 / AI / 封面 / 资讯这些页在哪个目录里找音频”；运行目录放封面库和歌词缓存。
  音频页的目录输入框**只能写 `audioDir`**——它们以前写的是 `cfg.dir`，于是在补歌词页换个
  目录，就把转换的扫描目录一起改掉了，用户被迫在两个目录之间来回改。
- **浏览器里的路径不能按 `/` 拆。** 页面拿到的路径是宿主的形式：Windows 上是
  `C:\Users\me`，按 `/` 拆只会得到一段，面包屑就变成一个点不动的死胡同，选目录框
  也永远出不了启动时那个盘。`index.html` 里统一走 `splitPath` / `joinPath` /
  `pathSep`（`baseName` 也认两种分隔符），`/api/mkdir`、`/api/rename` 收到的是
  `joinPath` 拼好的、沿用原分隔符的完整路径。
- **根入口要按平台给**（`internal/web/roots_windows.go` / `roots_other.go`）。文件浏览器
  只能往上走到卷根，越不过去，所以 Windows 必须把每个盘符都当根列出来——只放一个
  “主目录”，用户就只能在 C 盘里转。盘符是**探测**出来的（`os.Stat` 过一遍 C–Z），
  空的光驱、拔掉的移动硬盘自己会消失，不用另写一套插拔监听。
- 读设置文件里的字段要经过 `configMember()`：文件是个信封
  （`{"config":{…},"records":{…}}`），直接问信封「有没有 minSize」永远是没有，
  而那正是「用默认值」的意思——这里错过一次，保存过的过滤设置每次启动都会被重置。
- 目录扫描有两类结果：**过滤掉**（不列出）和**标记跳过**（列出但不能选）。
  音频列表用后者——一个文件无声消失比一个写着原因的灰行更难排查。
- **解密记录是缓存，不是锁。** 跳过与否由 `pipeline.resolveOutput` 看**这次要写的那个文件**
  在不在当前输出目录里决定，不看记录（记录指哪、那个盘还在不在，一律不参与）。记录只用来
  提供 ID / 名字 / 歌词，以及列表上「已完成」这一行字。`store.ExistingMode` 的四个值是
  跳过 / 覆盖 / 保留旧的 / 每次询问（`ExistingAsk` 是**问题而不是模式**：批处理拿不到答案
  时按跳过算，答案由页面收集后放在每个 `job.Item.ExistingMode` 上，也就是 `/api/start` 的
  `existing`）。「覆盖」就是 `pipeline.Options.Existing = ExistingOverwrite`；「保留旧的」
  就是名字被占时往后数 `(1)`、`(2)`；两份同名记录只有一份会命中目标文件。判断同一目录用
  `store.SameDir`（先比 `filepath.Clean`，再退回 `os.SameFile`）。设置页那个独立的
  「重新解密到当前输出目录」按钮走 `POST /api/redecrypt`，只挑「记录里的输出存在、但不在
  当前输出目录」的源，`Force: true` 起一批。
- **列表查记录用路径，不要为了判断"已完成"去哈希。** `store.LookupSource(path)` 按记录的
  `sourcePath` 找（Windows 上大小写和分隔符不敏感），`store.Done(rec)` 再要求那份输出还在
  磁盘上。以前 `/api/files` 对每个文件调 `FingerprintCached`，16 首 176 MB 的目录要读
  2.8 GB、等几分钟，还一直占着浏览器的一条连接（见下一条）。哈希只在真的要写记录时算。
- **勾选状态属于用户，批次和重扫都不许动它。** 行跑完不要自动取消勾选（`settlePick` 现在只给
  补歌词 / .lrc / 翻译三页用，它们的批次会给每行一个待选答案，跑完就算答过了）；
  `refreshStates` 重扫时保留「文件还在列表里」的全部勾选，包括刚跑完的行。以前这两处会在一批
  结束时把勾选悄悄清掉，用户看到的是"任务还在跑，勾选没了"。界面想收窄选择就只走明确动作
  （「僅選未完成」）。
- **「没有歌词」也是一个答案，要记住，但只是建议不是锁。** `store.NoLyricsMarked` /
  `MarkNoLyrics` / `ClearNoLyrics`，存 `<配置目录>/no-lyrics.json`，键是路径、值是写入时的
  大小和 mtime（`pathKey` 折叠大小写/分隔符）——文件一改就重新问。写入点有两处：补歌词的
  `Apply` 返回 `lyrics:"none"` 时（`ClearNoLyrics` 在拿到歌词时），以及转换处理器的
  `lyricState == "none"` 时。`/api/audio` 把它作为 `noLyrics` 发给页面，页面只在**自动勾选**
  时跳过它；手动勾选照旧执行，再得到 none 就把标记重写一遍。
- **网易云登录凭据单独存文件，不进设置**：`<配置目录>/netease-cookie.json`（`store.Cookie` /
  `SetCookie` / `HasCookie`），和 `ai-keys.json` 同一个理由——设置文件会随 `/api/config` 发给
  浏览器，凭据不能跟着走；`/api/login/state` 只回答「有没有」。客户端在 `forWorkspace` 每次
  取用时 `SetCookie`，所以保存后下一批就生效；`SetCookie` 同时清掉当时的搜索冷却，因为那是针对
  匿名客户端的判断。请求头在 `client.go` / `search.go` 两处发出，改一处要记得另一处。
- **搜索限流不是失败，是"稍后"**：网易云的搜索接口对同一客户端只放行几次，然后整段拒绝
  （`lyric.ErrSearchRateLimited`，2 分钟起、失败翻倍）。批量里遇到它要返回 `job.Skipped` +
  reason `"rate-limited"`（页面翻成「网易云限流，稍后再试」），**不要**当失败——否则一整批
  全是红行，而实际查到的结果已经缓存、下一次接着走。别把登录墙（`ErrSearchUnavailable`）
  也当限流：那不是等一会儿能好的事。
- **被限流的行要带上 `SearchLimited`，翻页也认得出。** 它同时出现在 `job.Result` 和事件里的
  `job.Item` 上，是三个页面「限流时自动重试」的唯一依据：转换页（`#autoRetry` +
  `scheduleConvertRetry`）、补信息页（`#creditAutoRetry` + `scheduleCreditRetry`）、
  补歌词页（`#lyricAutoRetry` + `scheduleLyricRetry`）。三处都是同一个形状：批次结束后只把
  被拒的那几个文件、等 90 秒、最多 6 轮再发一次；页面上显示倒计时，手动开始/停止会取消它。
  补歌词和补信息用的是服务端 `/api/*/state` 里的行，不是页面自己收到的那些事件——中途打开
  页面的人也能看到被拒的行并重试。
- **一整张专辑只查一次**：`backfill` 的 `albumSearch` 用「专辑名 + 歌手」`client.Search(..., 50)`
  拿到专辑曲目，再让每个文件用 `lyric.Decide` 在结果里认领自己（歌名/版本/时长都要对）。
  目前只在 `CreditOnly`（补信息页）启用，那里是按整张专辑跑的；文件没专辑标签或在结果里
  认不出自己时，退回按歌名搜索。
- **一个专辑的年份/音轨号/碟号/公司，一次请求就够**：`lyric.(*Client).Album(ctx, albumID)`
  先打 `https://music.163.com/api/v1/album/<id>`，被拒（实测 `code:-462`「绑定手机后…」的
  验证墙）时再打旧的 `https://music.163.com/api/album/<id>`——两条路都是把 id 当**路径段**，
  `?id=` 的写法实测回「接口未找到」。新写法一次拿到 `album.publishTime`、`album.company`、
  `album.subType` 和每首歌的 `no` 与 `cd`（碟号，字符串 `"01"`），旧写法是数字的 `disc`；
  两个形状用一个结构体读。实测 7–36 KB / 0.3 秒。答案缓存在 client 的内存里（`albumCache`，
  自己的互斥锁：不能拿 `c.mu` 跨请求，那是 pace 的锁），一张专辑整个批次只查一次；「目录
  里没有这个专辑」缓存成 `nil`，**传输/协议失败不缓存**——失败不是答案，下一轮才是重试。
  `publishTime` 是毫秒时间戳，可能为负（1965 年的发行实测是 `-139017600000`），也可能是
  明显错的未来日期，所以只接受 1900–今年+1，音轨号/碟号只接受 1–999，其余当 0（不知道）。
- **文件没有专辑 id 时走歌曲详情**：`lyric.(*Client).Song(ctx, musicID)` 打
  `https://music.163.com/api/song/detail?ids=[<id>]`，同样给出 `album.publishTime`、
  `album.company`、`album.id` 和这首歌的 `no` / `disc`（碟号在这个接口里是字符串）。
  这条路的现实理由很硬：**老库 86 个文件里 0 个带 `NETEASE_ALBUM_ID`**——这一版之前从不写
  它——所以只按专辑 id 找的话，补信息页对老库一个字段也补不出来。`Song` 的答案也会缓存，
  而它查到的专辑 id 会随同一次写入进文件，于是同一张专辑的第二个文件走的是更便宜的专辑接口。
- **同一段录音的多个发行版：不猜，交给人选。** `lyric.Decide` 给出 `Tie` 时（两张专辑
  分数完全一样），补信息和补歌词两条路都返回 `job.Review` + 候选、一个字节都不写——
  选哪张是用户的答案。`job.Match` 带 `albumId`，页面用它做“写到同一张专辑”。
  人点了候选/专辑之后的写走 `tag.Credit.Replace`：**只有这条路径**会盖掉已有的 ID、专辑、
  专辑 ID、年份、音轨、碟号、公司（歌名/歌手仍然只填空），因为那是人明确说的。
  `internal/backfill/choice.go`：`ApplyChoice`（一个候选）、`ApplyAlbum`（一张专辑 + 按歌名/
  时长找这首歌自己的轨道）、`Searcher.Suggest`（页面“换个关键词”）。
- **「快速模式」是那条"不猜"规则的唯一例外，而且只属于补信息页。** 页面上那个勾选框
  （`#creditFast`，状态记在浏览器 `localStorage` 里，不写进设置文件）给一批文件打上
  `job.Item.Fast`；处理器里三个原本返回 `job.Review` + 候选的分支（两条搜索各自的 Tie、
  以及 `!d.Auto` 的"认不准"）在带 Fast 时不返回，直接把 `d.Best` 写下去——`rank` 与
  `Decide` 用同一套评分，所以它就是候选列表的第一条，也就是选择框里排在最上面的那个。
  写之前照样走 `creditFromAlbum` 拿年份/公司/音轨/碟号，照样受勾选的字段和
  `writeCreditFields`（只填空；带 overwrite 才 `Replace`）约束。**"写不下去"的行照旧停**：
  没有同名候选、没有可搜的名字，任何模式下都没有东西可写，停下来才是对的。转换和补歌词
  两条路不认这个开关——它是批量补标签时的流程取舍，不是匹配规则的改变。
- **「覆盖已写入的标签」**（`job.Item.Force` + `writeCreditFields(..., overwrite)`）：已经有
  ID/专辑的文件会被重新认一次（Force 时忽略文件自己的 id 和专辑，按标签与文件名重搜），
  再用 `Replace` 写；`identityDiffers` 保证身份没变的文件不会白复制一遍——老工具写错的
  标签靠这一条修，而正常批次仍然只填空字段。
- **「只补缺的」是同一页的另一个模式（`job.Item.FillOnly`），也是唯一会覆盖旁边开关的模式。**
  它在处理器里做三件事：① 忽略传来的字段列表（`Fields=nil`，即全部字段，`creditWantedMissing` /
  `writeCreditFields` 仍然只填空的）；② 强制 `force=false`，也就是永远不带 `Replace`——页面上
  勾着的「覆盖」在 start 里被丢掉，处理器里也再挡一次，所以"文件里已有的信息不动"是硬保证；
  ③ 有 ID 时**不再为了拿专辑名去按名字搜**（`needNames` 只在文件连歌名/歌手都没有时成立），
  改由 `client.Song` → `client.Album` 用 ID 直接问，`lyric.Song.AlbumName` 就是为此新增的字段，
  `fillFromSong` / `creditFromAlbum` 只在**文件没有专辑名**时才把目录的名字写进 credit。
  这条路径比普通批次省掉的就是那次名字搜索，而补信息页的限流几乎全花在搜索上。
- **两条"没写东西"的理由必须分开，否则行上的标记自相矛盾。** `writeCreditFields` 的
  `already tagged` 只表示"这一批要的字段都在了"；文件还缺字段、而这次查询什么也没补上时，
  返回的是 `catalogueSilentReason`（"the catalogue had nothing to add"）——实测有些曲目
  网易云压根没有发行版信息（歌曲详情返回 `album.id=0`、空名字、`publishTime=0`），
  这种行以前被标成"資訊完整"却又列出缺失字段。页面上 `creditReasonText` 再按"这一行是否
  还缺东西"把 `already tagged` 分成「資訊完整」和「所選的字段都已齊」。
- **搜索是最后手段，不是默认路径。** 有 ID 的文件先用 `Song`/`Album` 把发行版问出来；
  只有这两路都没给出专辑（专辑接口失败、或目录回答没有发行版）才退回一次名字搜索，
  那一次被限流时的 reason 是 `rate-limited`（`SearchLimited` 一起置位），不是"没东西可补"。
- **转换时遇到 Tie 也不写发行版**：`pipeline` 只留 ID 和歌词、专辑留空（`releaseAmbiguous`），
  文件回到补信息页由用户挑，转换不会再把某个乐章写到别的版本上。
- **「补信息」页是独立的池和处理器模式，不是补歌词的开关。** `backfill.Options.CreditOnly`
  让现有处理器在匹配完就停：不取歌词、不写 `.lrc`。每项要写哪几项由 `job.Item.Fields`
  （`id`/`title`/`artist`/`album`/`year`/`track`/`disc`/`label`，空 = 全部）决定，
  `creditFields` 负责裁剪，`creditWantedMissing` 先判断文件是否真缺被勾的那几项、
  `writeCreditFields` 只填空字段。`wantsCatalogue` 决定要不要花那次专辑请求：只勾身份信息
  就不查专辑。`creditFromAlbum` 的专辑 id 优先用文件自己的（它对这次匹配有发言权），没有
  才用匹配结果带回来的；请求失败时保留搜索答案里已经给的年份和专辑 id，只让公司/音轨/碟号
  留空——这四项永远不是失败一个文件的理由。`creditFields` 不裁剪 `AlbumID`：页面上没有
  这个勾选框，它是刚花一次请求换来的键，丢掉它下一轮就得再搜一次（`tag.applyCredit` 仍然
  只在文件没有时才写）。页面走 `/api/credit/state`、`/api/credit/start`、`/api/credit/cancel`，
  事件在 `/api/stream` 上的 `m:"credit"`。用户挑选之后走 `/api/credit/search`（只搜不写）、
  `/api/credit/apply`（一个候选）、`/api/credit/album`（一批文件写到同一张专辑）。
- **转换时也写这四项**：`pipeline.fillReleaseTags` 在写标签之前用同一个 `client.Album` 查一次
  （容器自己的 `AlbumID`，没有就用按名字搜到的），只填空着的字段，失败**不加 warning、
  不失败**——解密出来的音频才是用户要的东西，没有网络也得能转。它不看歌词模式：这些不是
  歌词。容器既没有专辑 id 也没有搜到专辑时，退回 `client.Song` 问一次，并把查到的专辑 id
  写进文件。界面上「唱片公司」不计入"缺什么"（`creditMissing` 里没有它）：很多发行本来
  没有公司，让一个补不上的字段把行永久留在"缺信息"是更糟的体验。
- **界面端口在不带 `-port` 时从 8000–9000 随机选**（`pickRandomListener`），只有显式传了
  `-port` 才走 `pickListener` 的「按指定端口、被占用就顺延」逻辑。判断"显式传了"用
  `flagPassed("port")`——默认值 8080 不能当成用户的选择。
- **伴奏不是一律拒绝。** `lyric.sameInstrumental` 只在「目录返回的那条自己也是伴奏、版本后缀
  相同、去掉版本名之后的歌名相同」时放行（网易云把伴奏作为独立条目收录，ID 和专辑都是它的）；
  目录只给原唱、或给的是另一个版本的伴奏时仍然拒绝，走人工确认。这条判断在 `lyric.Decide`
  里，转换 / 补歌词 / 封面 / 资讯四处共用，改一处四处同时生效。
- **转换只有一个入口：`POST /api/convert`。** 页面只发它勾了的 `paths`（以及每文件歌词落地的
  `modes`），用哪种模式由服务端读 `Config.Existing` 决定。「每次询问」由服务端回
  `{"needsAnswer":true,"files":N}` 来问，页面把答案放 `answer`（0/1/2）再发一次同一个接口；
  取消提问就等于这批按跳过处理。`/api/start` 是同一个 body 的旧名字，`/api/redecrypt` 是固定
  `scope=elsewhere` 的别名（服务端自己挑「记录指向别的目录」的源，不再哈希文件）。**不要再让
  页面去读单选框、或按 `S.files` 里 `state==="done"` 判断要不要弹窗**——页面判一次、服务端判
  一次，两边不一致就是「选了覆盖却按跳过跑」的来源。
- **页面只有一条 SSE 推送流：`/api/stream`。** 它把四个池（转换 / 补歌词 / .lrc / AI）的
  事件合成一条，每条带 `m` 字段（`job`/`lyrics`/`lrc`/`ai`）。**不要再为某个页面新开
  EventSource**：HTTP/1.1 下浏览器对同一站点只给 6 条连接，四条常驻流就能把「开始解密」
  这类普通请求排队排到永远发不出去，表现是按钮没反应、刷新页面卡住。旧的
  `/api/events`、`/api/lyrics/events`、`/api/lrc/events`、`/api/ai/events` 保留着给脚本用，
  但页面不许再用它们。
- 写文件都是先写 `.part` 再改名，中途断电不会毁掉原文件。`tag.SetLyrics` 和
  `tag.SetCover` 都会先取**按路径的锁**（`lockRewrite`）：两者都以 `<path>.part`
  为中转，同路径并发写会互相覆盖，最后两个 rename 有一个必然失败。
- 测试里凡是读 `/api/files` 或 `/api/audio` 的地方，如果造的是几 KB 的假音频，
  要在 setup 里把 `store.MinSize` 关掉（默认 500 KB），否则会被大小过滤挡掉。
- `.ncm` 的元数据块可能是空的（第三方工具存的、客户端没写的）。`ncm.Open` 对此保持
  `Meta == nil`，所以 **pipeline 必须能在没有元数据时工作**：标题/歌手从源文件名拆
  （`lyric.ParseName`），没有 `musicId` 时按名字搜一次（`lyric.SearchPool` + `lyric.Decide`），
  只有判定为 Auto 才把命中的 ID/歌名/歌手/专辑写进文件——不确定就只往 Warnings 里写原因。
  这条"能确认才写"是 lyrics / 封面补全 / 封面搜索三个入口共用的线。
- 那次搜索的候选池由 `lyric.SearchPool` 提供，补歌词（`backfill`）和解密（`pipeline`）
  都调它：两处各写一份，就会有两套去重和"第一个查询有结果就不再问第二个"的规则。
- **「这首歌没有歌词」不是「什么都没学到」。** 接口回 `uncollected`／空歌词时，补歌词走
  `backfill.writeCredit` → `tag.SetCredit`，把匹配到的 `musicId`、歌名、歌手、专辑写进文件，
  只是没有歌词。以前这里直接返回，于是同一张专辑里有歌词的几首写着专辑名、没歌词的全空着。
  注意**不要**用空 `Lyrics` 调 `SetLyrics` 来实现这件事：空时间轴的含义是「这个文件没有
  歌词」，它会真把已有的歌词清掉；`SetCredit`（`setTags` 的 `nil` 时间轴）才是只写身份。
- **批量换封面（`/api/cover/batch`）的三条硬规则。** ① 每个 action 都先
  `rememberOriginal`（内部就是 `inspectCover`）：文件第一次被看到时它当时带的图就是「原版」，
  批量写之前不做这一步，就等于把文件自己的图覆盖掉、之后再也恢复不了——这正是"批量换成
  同一张图 → 恢复原版 → 所有歌变成其中某一首的图"的来源，所以 `rememberOriginal` 在
  `switch action` **之前**跑，upload 也跑。② 恢复读的是**每个文件自己的**封面库
  （`libraryFor(audioFingerprint)`），拉网易云是**每首按自己的 ID** 查（`officialCoverFor`）；
  同一批里两个不同文件被认成同一首歌时，第二个返回 `errSameSong` 不动——只有音频指纹相同
  （同一首的两份拷贝）才允许共用一张图，见 `used` map。③ 原版确实没了（库里没有
  `IDOriginal`）才回退网易云，结果里 `fellBack` 单独标出来，页面按条数提示。
- **高级编辑（`tag.SetEntries`）是唯一"按用户写什么就写什么"的写入口。** `tag.Entries`
  读 FLAC 的整个 Vorbis comment 区块、读 MP3 的文本帧（键是帧 ID）和 TXXX（键是 description）；
  `SetEntries` 用同一套 `createTemp` + `replaceFile` + `lockRewrite` 重写标签块：FLAC 保留
  vendor 和 PICTURE/PADDING，MP3 保留非文本帧（APIC/USLT），键里带 `=`/NUL 或空值的行被跳过
  （空值就是删除）。它**不**走 `applyCredit` 的任何"只填空"规则，也不核对目录——这是它的用途，
  所以页面保存前必须 `askConfirm` 说明"没列出来的标签会被删掉"。
  页面入口有两处、同一个 `openTagEditor(path)`：独立的「高级编辑」标签页（`tab-tags` →
  `panel-tags`，`TE` 状态，列表来自 `/api/audio`，`writable` 为假的行不给按钮）和封面
  编辑器里的按钮。它是标签功能，不该只挂在封面下面。
- **专辑艺人（ALBUMARTIST / TPE2）是专辑级的，不是每首歌的 ARTIST。** 播放器按
  `(ALBUM, ALBUMARTIST)` 归并专辑卡；原声带里 `ARTIST` 每首不同（`马友友,Ennio Morricone`
  / `马友友,Ennio Morricone,Roma Sinfonietta` / 换顺序的第三种），把 `ARTIST` 列表写进
  `ALBUMARTIST` 就是"专辑号一样却被拆成三张卡"的根因。`lyric.Album.Artists` 从
  `album.artists` 读（旧接口/缺数组时才退回 `album.artist`），`ArtistText()` 按目录顺序
  用 `", "` 连接；`pipeline.fillReleaseTags` 只在 `tags.AlbumArtist` 为空时写它，绝不从
  `album.Tracks` 或每首的 `ar` 推。**修复入口是 `tag.SetAlbumCredit`，不要用
  `SetCredit`/`applyCredit`**：后者是只填空，遇到不一致的旧值不会替换，而这里要做的正是
  替换。`SetAlbumCredit` 的规则：`ALBUMARTIST`/`TPE2` 永远替换成目录的专辑级艺人（并删掉
  重复行）；`ALBUM`、`DATE`/`TYER`、`DISCNUMBER`/`TPOS` 只在文件没有可读值时补，已有的
  拼写不覆盖；`ARTIST` 和其它所有字段、音频一律不动。它借 `Entries`/`SetEntries` 重写标签
  块，所以不会碰封面和非文本帧。`AudioInfo.AlbumArtist` 是 `Inspect` 读回的当前值，
  `/api/albums` 只按 `AudioInfo.AlbumID` 分组并统计 `ALBUMARTIST` 的不同取值；没有专辑
  号的算 orphan、不改，目录查不到或 `album.artists` 为空时整张不动并给出原因。
- **按原始封面强制对齐同名专辑：只认封面库的 `original`，绝不认音频当前封面。** 网易云会
  把同一张专辑收录成多个同名 id，标题还可能只差空格/标点（实测用户库的
  `Beethoven: Symphonies Nos. 5 & 7` vs `Nos.5 & 7`，两条目录条目的曲序、歌曲 ID、
  专辑艺人和厂牌都不同）。所以「同名」用 `albumNameKey`=`foldTextKey`：只保留字母和数字、
  lower、全角 ASCII 折半角；JS 端的 `albumNormName` 用 NFKC + `.toLowerCase()` +
  `[^\p{L}\p{N}]` 剥离，两边等价。专辑页有独立开关（`localStorage` 的
  `albumCoverAlign`，默认关），`GET /api/albums?...&coverAlign=1` 才会对「同名多 id」的组
  按 `tag.AudioFingerprint` 查封面库。读取必须走 `cover.Store.OriginalForAudio`（只读
  `meta.json`，不创建目录）；用 `Store.Library` 会给文件夹里每个没打开过的文件建空目录，
  这是实测踩过的坑。每个组汇总**本组文件记录过的 original**：只有一个 digest 才算已知，
  多个 digest 记 `originalCoverConflict` 且不参与配色，空表示没有记录（不拿当前封面猜）。
  页面把「同专辑名 + 同一个非空 digest」且 ≥2 个 id 的批次套上**同一种随机颜色**（调色板
  不含红色，红色专门留给选中后的那一批）；首次勾选后其他颜色的框全部消失，只有和第一张
  原始封面相同的同名组（含它自己）套红框。仍去勾没有红框的，先 `askConfirm` 警告「图片
  不是同一张 / 没有记录无法确认」，确认后才加入，`coverForce` 随选择重新计算（退选可以
  撤回）。`albumPickable` 只允许同名多 id 内的专辑；不同名在页面被禁用、服务端也 400。
- **合并的规则在 `handleAlbumCoverAlign`，写标签在 `tag.SetAlbumMembership`。** 目标是所选
  里 `tracks` 最多的 id（并列取先选的）；`POST /api/albums/cover-align` 收选择顺序的
  `albumIds`。`force` 为假时服务端重算每个所选 id 的 original 证据：任何一个为空或与第一
  个不同即 **409 且不写**（页面只有确认过警告才发 `force:true`）。来源 id 的每个文件一次
  `SetEntries` 重写：`ALBUMARTIST`/`TPE2` 换成目标专辑目录的 `album.artists`；`ALBUM` 用
  目标**文件里的多数拼写**（不是目录名，否则合并后反而和多数文件不同名）；`DATE`/`TYER`
  （同时清掉 `YEAR`/`TDRC` 旧拼写）、`DISCNUMBER`/`TPOS`、`TRACKNUMBER`/`TRCK`、
  `LABEL`/`TPUB` 和 `NETEASE_ALBUM_ID` 按目标目录资料替换。曲序/碟号先查
  `targetTrackFor`：目标 `album.Tracks[f.musicID]` 有且 `No!=0` 就用它；网易云重复条目
  常用**不同歌曲 ID**（用户库那首 II. Andante 源是 4430599，目标是 1987499601），
  找不到时按 `foldTextKey(title)` 与 `AlbumTrack.Title` 唯一匹配且 `No!=0`，歧义/未命中
  就保留旧值；零/空值一律不动。**不勾新选项时，当前封面、歌词、音频、每首自己的
  `ARTIST`、`TITLE`、`NETEASE_MUSIC_ID`、`NETEASE_ARTIST_IDS` 都不动**，目标自己的文件
  也不重写。`lyric.albumSong` 因此要读 `name`/`ar`，`AlbumTrack` 带
  `Title/Artists/ArtistIDs`。
- **「同时对齐歌曲 ID、歌名和歌手」是封面合并下的第二个独立开关，默认关**
  （`localStorage` 的 `albumCoverAlignTrack`；请求字段 `alignTrack`）。开启后，来源文件
  在同一次 `SetAlbumMembership` 重写里，按 `targetTrackFor` 唯一命中的目标曲目额外写：
  `NETEASE_MUSIC_ID`=目标曲目 ID、`TITLE`=目标曲目名、`ARTIST`=目标曲目 `ar[].name`
  （FLAC 每个名字一条 `ARTIST`；MP3 一条 `TPE1`，`", "` 连接）、
  `NETEASE_ARTIST_IDS`=`ar[].id` 逗号列表。四者全有才写对应字段（`AlbumMembership` 的
  `MusicID/Title/Artists/ArtistIDs` 零/空则保持原值）；未命中唯一曲目时这四项保留原值，
  response 的 `trackAligned/trackUnmatched` 计数并在页面结果行显示。`ARTIST` 仅在
  `AlignTrack` 打开时替换；歌曲 ID 变了也是用户显式勾选的结果（旧歌词/翻译仍保留，
  之后按新 ID 查歌词/封面）。测试：
  `TestAlbumCoverAlignMergesOnlyByRecordedOriginalCover`（真实服务：原封面、当前封面干扰、
  多数/并列、强制 409、同名限制、来源文件曲序、封面/音频保留）、
  `TestAlbumCoverAlignFoldsNamesAndOptionallyAlignsTrackIdentity`（真实服务、折叠同名、
  无 original 强制确认、关闭/开启 AlignTrack 两种结果）、
  `TestTargetTrackForPrefersTheMusicIDAndRejectsAmbiguousTitles`、`TestSetAlbumMembership*`
  （含 FLAC/MP3 四项身份改写）、`TestOriginalForAudioReadsWithoutCreatingALibrary`；并用
  Playwright 对实际二进制跑过 v1.7.11 的配色/红框/警告/强制合并，以及 v1.7.12 的
  折叠同名 → 无 original 警告 → 选项默认关/开两版确认框 → 合并后 ID/曲名/歌手对齐。
- **转换时「无歌词」是答案，不是失败。** `pipeline.Result` 新增
  `LyricsNone`（目录明确回答 ErrNotFound：空 lrc、uncollected、纯音乐占位）与
  `LyricsFailed`（真正的传输/HTTP/限流/解码失败）。`Process` 对 ErrNotFound 不再
  append warning（旧代码给「no lyrics available for this track」加 warning，main 再用
  `len(res.Warnings)>0 → lyricState="failed"`，于是每首纯音乐都显示「歌词获取失败」，
  而且不会写 `no-lyrics.json`）。`main.go lyricResultState` 的规则：
  `Lyrics!=nil → ok`；`LyricsNone → none` 且 `confirmedNone=true`；`LyricsFailed` 或其它
  搜索/查找 warning → failed；其余（没请求歌词、没有 client、没找到 id 等）→ none 但
  **不确认**。只有 `confirmedNone` 才 `st.MarkNoLyrics(output)`；`ok` 才 `ClearNoLyrics`。
  补资讯/歌词页早已区分 ErrNotFound 与请求错误，这一条把转换路径补齐；回归：
  `TestProcessReportsNoLyricsAsAnAnswerNotAFailure`（纯音乐占位 → LyricsNone、无 warning、
  无 .lrc、文件身份正常）、`TestProcessKeepsARealLyricFailureAsFailed`（code 405 →
  LyricsFailed + warning）、`TestLyricResultStateSeparatesNoLyricsFromFailure`。
- **「IP 池」（`internal/ippool`）是嵌进主程序的 sing-box，不是系统代理。** `main.go` 把
  `ippool.New(<workspace>/ippool.json)` 建在 `lyricCaches` 旁边；`lyricCaches.forWorkspace`
  给每个 client 装上同一个 `ipPool.Transport()`（稳定的 `*Rotator`），封面下载三处
  （`cover.go` / `coverfill.go` / `tags.go`）的 `cover.FetchOfficial(ctx, nil, id)` 改成
  `s.ipPoolHTTPClient()`。**不要加监听端口/系统代理/TUN**：`Manager.rebuildLocked` 用
  `box.New` + `include.Context` 起一个只有 outbounds + selector 的实例，HTTP 请求的
  `DialContext` 直接调 outbound 的 `DialContext`；发布构建和 CI 测试必须带
  `-tags "with_quic with_utls"`：`with_quic` 注册 hysteria2/tuic，`with_utls` 注册
  reality 和带 `fp` 的 uTLS 指纹。v1.7.9 只带了 `with_quic`，用户 50 个
  vless+ws+tls+utls(chrome) 节点保存成功但启动 box 时 `initialize outbound[0]: uTLS is not
  included in this build`，随后 Test 队列为空显示「0 可用 0 失效」。`internal/ippool/utls_test.go`
  （`//go:build with_utls`）用一条这种链接建 box 防回归；CI 的 host test 也带这两个 tag。
  `poolOn()` 为真时**绝不直连**；`Rotator.roundTrip` 在发请求前删 `Cookie`（池模式不带
  `MUSIC_U`），读响应体判 `code` 405/406 或 HTTP 429（读完必须把 `Body` 换回新 reader，
  否则调用方读到空体）。限流 → `markLimited`（该出口 IP 与共享它的节点都设
  `CooldownUntil=now+5m`）→ 同一请求用下一个 alive、未冷却、没在本请求里试过的节点重试；
  全用完返回最后一次 405 原样给调用方（`lyric.Client` 自己的搜索冷却仍会生效）。
  **按实测出口 IP 记账**（`State.History`），节点名不参与；节点存活 = 经**自己的 outbound**
  真发一次网易云 HTTPS + 经同节点问 IP 回显，并发 6 个（`probe.go`），不经过 selector。
  **重拉订阅**只在 `AutoRefetch` 勾上时由 `recover()` 触发：`MaxRefetch` >0 是每轮耗尽的上限
  （`refetchCount` 在 `acquire` 真正选到下一个可用节点时才清零，**`importLocked` 里绝不能
  重置它**，否则上限失效会无限拉）；`0` 为无限，但连续 3 次拉完没有任何新出口 IP 就置
  `stallUntil=now+1m` 并停手（固定订阅）。一次重拉**用新列表替换节点集**（同 ID 保留测量
  状态）；`Import` 换 URL 时清空节点与历史。状态文件含订阅 URL 与节点 outbound（凭据），
  权限 0600，`Snapshot()` 只给 `NodeView`，绝不把 outbound 发给页面。
- **年份/音轨号/碟号/公司是 `tag.Credit` 的另一半，只填不清。** `Credit` 和 `AudioInfo`
  都有 `Year`/`Track`/`Disc`/`Label`（还有 `Credit.AlbumID`），写进 FLAC 的 `DATE`/
  `TRACKNUMBER`/`DISCNUMBER`/`LABEL` 和 ID3v2.3 的 `TYER`/`TRCK`/`TPOS`/`TPUB`。读回来
  比写进去宽容——`DATE` 带日期取年份、`TRACKNUMBER` 带总数取前面的号、也认 `YEAR`/`TRACK`/
  `ORGANIZATION` 和 v2.4 的 `TDRC`——因为文件可能是别的 tagger 写的。范围检查（年份
  1900–今年+1、序号 1–999）在 `internal/tag/fields.go`，读写共用一份；超范围的**当没有**，
  并且允许被可读的值覆盖（否则 `Credit.Fills` 会永远报同一个缺口，每一轮都白复制一遍文件）。
  `Credit.Fills` 只算 credit 真正带着的值：0/空 = 不知道，绝不表示"把这个字段清掉"。
  `setTags` 的守卫原本要求 credit 有 id 或名字；补信息页可以只勾这四项，所以 `hasCatalogue`
  也算"有东西可写"，而 `SetLyrics` 的「没有歌词就没什么可写」那条**没有**放松。
- **完全并列的两笔搜索结果按搜索排序取第一笔**，这是唯一一处不等人确认的写入（`lyric.Decide`
  的 tie 分支）。理由：分数相等意味着标题、歌手、版本、时长全一样，区别只是同一段录音挂在
  原始专辑还是再版／精选集上——录音和歌词都一样，而拒绝会让这个文件的 ID 和专辑永远是空的
  （实测一个 12 首的专辑因此只有 5 首写了专辑名）。`Decision.Tie` 告诉调用方这次是排序决定
  的，两个入口（`backfill` 的 Result.Reason、`pipeline` 的 Warnings）都把它写进这一行。
- **搜索接口有两个，不能只认一个。** 网页版 `/api/search/get/web` 在代理/境外出口下会回
  `{"result":"<十六进制>","abroad":true}`（加密成一段读不懂的字符串），于是所有按名称搜索
  都变成 "search is unavailable"。`doSearch` 只在「回包不是歌曲列表」时才改用旧接口
  `/api/search/get`（同关键词、同字段、明文）；真正的限流（`code: 405`）和登录墙**不换**
  接口——那是对这个客户端的决定，换路径只是把同一个拒绝再问一遍。加新的搜索源时照这个
  判定来，别把两种失败混成一个。
- **一次搜索「回来了东西」不等于「找对了歌」。** `SearchPool` 以前只要某一组关键词返回非空
  结果就停手，可是这个接口对长字符串是宽松匹配，会回一整页不相干的曲子：一首 110 字的
  古典乐章标题因此拿到一堆别的东西，`Decide` 报「没有同名结果」，这一行永远是待确认。
  现在每收完一组结果就先用 `sharesTitle` 看一眼有没有同名，没有才继续下一组；普通歌曲第一组
  就命中，不多花请求。最后一组是 `titleTail` —— 标题最后一句（`. ` 之后、去尾标点、至少
  8 个字）——实测那一句能直接搜到同一段录音（时长都对）。`GroupQueries` 的四组顺序是
  「主歌手+全标题、全标题、主歌手+尾句、尾句」。
- **「这歌没歌词」要把队列里那一条一起落定。** 这个回答只写进 `no-lyrics.json` 是不够的：
  页面加载时会把 `/api/lyrics/state` 里的旧 item 重新读进来，那条还是 review，于是行回到
  「待确认」，而且再也不会变。`handleLyricsNone` 现在同时 `s.lyrics.Mutate`：state=done、
  lyrics="none"、清掉 candidates（和 `handleLyricsApply` 对用户挑选的处理一致）。改这一处
  时注意 `job.Pool.Mutate` 只改**已经在池里**的 item，没有就什么也不做——那是故意的。
- 测试里要造 `.ncm` 容器（本程序只读不写）时，看 `internal/pipeline/ncm_fixture_test.go`：
  它按真实格式写容器（同样的固定密钥与"弱化 RC4"），再用真实 `ncm.Open` 读回来，
  所以测的是真链路而不是桩。

## 性能取向：先量，再改

这台设备就是目标设备（Android arm64、FUSE 外置存储），所以性能问题一律先在手机上量。
测出来的基线（142.7 MB 的曲子，并发 3）：整轨解密约 2 秒、峰值 RSS 12.3 MB、
RC4 变换 460 MB/s、SHA-256 520 MB/s、目录遍历 400 个文件 0.5 秒。

已经改掉的两处，都是量出来才确认的：

1. **扫描每个文件的开销**。`tag.Inspect` 原来固定按 1 MB 窗口读元数据，读完再重试，
   而 `parseFLACBlocks` 会把 PICTURE 块的图像字节也复制一份。结果每读一个文件分配
   1.1 MB、耗时约 3 ms。现在：先用 4 字节块头把链的长度算出来，一次分配正好那么大的
   窗口（不再倍增重试）；只看「有没有封面」的调用把 PICTURE 的负载跳过不复制。
   实测**每文件 106 KB、1.0 ms**（分配降到 1/10，时间降到 1/3），整库扫描少几百 MB 垃圾。
2. **换封面要重写整个文件**。FLAC 链尾通常有 PADDING。现在新图塞得进旧图 + padding 的
   空间时就原地改写（只 `pwrite` 元数据那一段），塞不下才回退整文件重写。见
   `fitInPadding`，实测 40.3 MB → 写 0.08 MB。

量性能的工具是一次性的，测完就删了，没有留在仓库里：它们的路径写死了这台手机的存储
目录，放进仓库只会成为没人维护的负担。需要重测时照下面的形状再写一个就行——
`go run` 一个 main 包，对真实文件调用 `tag.Inspect` / `ncm.Open` / `tag.SetCover`，
用 `time.Since` 计时、`runtime.ReadMemStats` 看分配、`/proc/self/io` 看真实读写字节。
第二个数字是关键：只看时钟会被页缓存骗过去，只看结果会被「重写了但恰好一样大」骗过去。

## 发版

发版全在 GitHub 云端做，本机不需要工具链：

```bash
git tag v1.0.1 && git push origin v1.0.1
```

推 tag 会触发 `.github/workflows/build.yml`，依次跑测试 → 交叉编译十个平台 →
打 Windows 一键包 → 打 .deb 和 AppImage → 检查包内容 → 建 Release 并把产物挂上去。

也可以手动跑（Actions → build → Run workflow）：`publish` 不勾就只构建、不发版，
用来验证打包改动；勾上才会建 Release。手动跑不填版本就用 `日期-短commit`。

产物（17 个）：

| 文件 | 说明 |
| --- | --- |
| `ncm-studio-<v>-windows-{amd64,arm64}-setup.exe` | **安装包**：按用户装到 `%LOCALAPPDATA%\Programs\ncm-studio`，带开始菜单/桌面快捷方式和卸载项，不弹 UAC |
| `ncm-studio-<v>-windows-amd64.zip` / `-arm64.zip` | 免安装：解压后双击 `start-ncm-studio.bat`，浏览器自动开 |
| `ncm-studio_<v>_amd64.deb` | `apt install ./…deb`，装 `/usr/bin/ncm-studio`，带菜单项和图标 |
| `ncm-studio-<v>-x86_64.AppImage` | 免安装，双击即跑（AppRun 里会 `xdg-open` 打开界面） |
| `ncm-studio-linux-{amd64,arm64,arm}` | 单文件，`arm` 是 armv7（树莓派） |
| `ncm-studio-{darwin-amd64,darwin-arm64}` | macOS Intel / Apple Silicon |
| `ncm-studio-{freebsd-amd64,freebsd-arm64}` | FreeBSD |
| `ncm-studio-android-arm64` | Termux 里直接跑 |
| `ncm-studio-windows-{amd64,arm64}.exe` | 裸 exe，zip 里和安装包里的那个 |
| `checksums.txt` | 上面每个文件的 sha256 |

安装包用 **NSIS** 编：`makensis` 能在 Linux 上直接产出 Windows 安装器，所以 CI 里
`apt-get install -y nsis` 就够了，不需要 wine、不需要 Windows runner、不需要容器。
`packaging/windows/make-setup.sh` 跑 `go run ./packaging/icon` 生成 `.ico`，再对每个
架构调一次 `makensis`；`packaging/windows/ncm-studio.nsi` 是安装器脚本本体。

打包脚本在 `packaging/`，都是普通 shell，可以在任何 Linux 上单独跑：

```bash
VERSION=1.0.1 bash packaging/build-linux.sh        # .deb + AppImage
VERSION=1.0.1 bash packaging/build-windows.sh      # 一键 zip + setup.exe（需要 zip、nsis）
VERSION=1.0.1 bash packaging/windows/make-setup.sh amd64 arm64  # 只打安装包（需要 nsis）
VERSION=1.0.1 bash packaging/check-linux-packages.sh  # 检查包内容
bash packaging/release-notes.sh 1.0.1 abc1234      # 发布说明
```

几个坑，都是踩过的：

- **`.deb` 的版本号不能以字母开头**：tag 是 `v1.0.0`，进 deb 之前必须去掉 `v`。
  版本在 workflow 的 `version` job 里统一归一化，脚本里也各自 `VERSION="${VERSION#v}"` 兜一层。
- **NSIS 的 `VIProductVersion` 只收 `X.X.X.X`**：手动触发的版本是 `20261127-abc1234`
  这种没有数字形式的串，直传必挂编译。所以 `make-setup.sh` 另算一个 `VERSIONNUM`
  （非 `x.y.z` 就退成 `0.0.0.0`），真版本仍然进 `DisplayVersion` 和版本资源。
- **`ncm-studio.nsi` 必须带 UTF-8 BOM**：没有 BOM 时 makensis 按 ANSI 解，
  安装界面里的中文（快捷方式名、卸载询问）全是乱码；而编辑工具通常会把 BOM 吃掉，
  改完这个文件要确认头三个字节还是 `EF BB BF`。
- **makensis 会先 `cd` 到 .nsi 所在目录再解析路径**：所以 `File` 里指向仓库其它位置的
  路径（`../../README.md`）是相对 `packaging/windows/` 的，交给它的 `SRCEXE`/`OUTFILE`/
  `ICON` 一律用绝对路径。
- **通过 API 上传的文件没有可执行位**：所以 workflow 里一律 `bash packaging/xxx.sh`，
  不要写 `./packaging/xxx.sh`。
- **`FOO=bar cmd` 这种前缀只在字面量时才算赋值**：`$extra` 展开出的 `GOARM=7`
  会被 shell 当成命令去找，写成 `env GOARM="$goarm" go build …` 才对。
- **`ldd` 把「不是动态可执行文件」写在 stderr**：只抓 stdout 会把好二进制判成坏的。


- 改文件用 PowerShell 的 `-replace` + `Set-Content` 会把非 ASCII 字符写成 mojibake，
  Go 源文件里全是中文注释和 `t("覆盖")` 这类字符串，**别用 PowerShell 改源码**。
  用编辑工具，或者从仓库里取回正确的那份再改。
- **Windows 上「自己开着的文件不能改名覆盖」，不是平台的锅而是调用顺序的锅。**
  `os.Rename(tmp, path)` 要覆盖的那个 `path` 如果本进程还开着句柄（Go 的 `os.Open`
  只共享读写、不共享删除），会稳定返回 `Access is denied`——而 `SetLyrics` / `SetCover`
  过去正是"开着源文件 → 写完临时文件 → 改名"，于是 Windows 上每一次写歌词、换封面、
  写翻译都在最后一步失败，而且是把整条音轨复制完才失败。现在两个函数都先 `f.Close()`
  再 `replaceFile()`（`internal/tag/replace.go`，顺带重试两次给 antivirus/播放器让路）。
  如果以后再加"写临时文件再覆盖"的路径，照这个顺序来，否则在 Windows 上必挂。
- 2026-11 之后 `go test ./...` 在 Windows 上应该是**全绿**的（此前有约 51 个红，全部是上面
  那条改名问题，含 `server_test.go` 里两处用字符串拼 JSON 导致 Windows 路径反斜杠把 JSON
  弄坏）。如果又出现一批 `rename ... Access is denied`，先查是不是又开着自己的文件去改名。
- **Windows 上 `core.autocrlf=true` 会让 `gofmt -l` 把所有文件都列出来**：工作树写成
  CRLF，而 gofmt 按 LF 判断，于是每个文件都"格式不对"，CI（Linux）却是绿的。
  在仓库里 `git config core.autocrlf false` 再重新 checkout 一次，`gofmt -l .` 才可信。
- 测试夹具里的 FLAC 必须让音频帧**跟在元数据链后面**。先写文件再 append 音频会把
  音频塞到 PADDING 块后面，链就走不通了——这会让人以为是代码坏了。

## Windows 上双击启动

双击 exe 是这个项目最容易坏的一条路径，而且坏了没有日志：控制台窗口会随进程一起消失，
用户看到的就是「一闪就没了、打不开」。所以**启动期不允许因为「端口被占」「设置目录
不可写」就退出**：

- `pickListener`（`main.go`）先试 `-port`，被占用就往后顺延九个，再不行让系统分配，
  日志打印的是**实际**端口。端口不是用户钉死的设置，让位比退出合理。
- 设置目录不可写时 `openStore` 退到 exe 旁的 `ncm-studio-data\config`、再退到系统临时
  目录，并把实际用的目录写进启动日志；启动时那一次保存设置失败也只 log 不退出。
- 启动期的致命错误走 `startupFatal` → `holdOnStartupFailure`：Windows 且是交互式控制台
  时，把原因和四个目录打出来、等一次回车再退出（`main_windows.go`）。
- 浏览器由程序自己开（`main_windows.go` / `main_other.go`，`-no-browser` 可关），
  而且只在交互式控制台里开：服务管理器、管道、CI 里凭空多一个标签页没人要。
  `packaging/windows/start-ncm-studio.bat` 因此不再自己开浏览器，只负责把 exe 拉起来
  并在出错时 `pause`。
