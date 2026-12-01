#!/usr/bin/env bash
# Writes the release notes that go on the release page.
#
# The download table is generated from the artifacts that were actually built
# rather than typed, so a platform that failed to build cannot leave a row
# pointing at a file that is not there.
set -Eeuo pipefail

VERSION="${1:?usage: release-notes.sh <version> <commit>}"
VERSION="${VERSION#v}"
COMMIT="${2:-}"
DIST="${DIST:-dist}"
v="${VERSION#v}"

cat <<EOF
# ncm-studio ${VERSION}

网易云音乐 \`.ncm\` 解密工具：Go 单文件、无任何依赖、自带网页界面。解密的同时抓歌词写进
音频标签（FLAC 写 Vorbis comment，MP3 写 ID3v2），并可选生成同名 \`.lrc\`；封面可以逐个
换、也可以按文件名/标签自动补全。

**它只在本机跑**：默认只监听 \`127.0.0.1\`，没有账号、没有上传，除了抓歌词和封面之外
不发起任何网络请求。

## 下载

| 平台 | 文件 | 用法 |
| --- | --- | --- |
EOF

emit() { # emit <file> <platform> <how>
  [ -f "$DIST/$1" ] || return 0
  printf '| %s | `%s` | %s |\n' "$2" "$1" "$3"
}

emit "ncm-studio-${v}-windows-amd64-setup.exe" "Windows x64 安装包" "双击安装：开始菜单/桌面快捷方式，自带卸载"
emit "ncm-studio-${v}-windows-arm64-setup.exe" "Windows on ARM 安装包" "同上"
emit "ncm-studio-${v}-windows-amd64.zip" "Windows x64（免安装）" "解压后双击 start-ncm-studio.bat"
emit "ncm-studio-${v}-windows-arm64.zip" "Windows on ARM（免安装）" "同上"
emit "ncm-studio_${v}_amd64.deb" "Debian / Ubuntu" "\`sudo apt install ./ncm-studio_${v}_amd64.deb\`"
emit "ncm-studio-${v}-x86_64.AppImage" "Linux（免安装）" "chmod +x 后直接运行，双击也行"
emit "ncm-studio-linux-amd64" "Linux x64 单文件" "\`./ncm-studio-linux-amd64\`"
emit "ncm-studio-linux-arm64" "Linux arm64 单文件" "同上"
emit "ncm-studio-linux-arm" "Linux armv7 单文件" "同上（树莓派等）"
emit "ncm-studio-darwin-amd64" "macOS Intel" "首次运行需右键 → 打开"
emit "ncm-studio-darwin-arm64" "macOS Apple Silicon" "同上"
emit "ncm-studio-freebsd-amd64" "FreeBSD x64" "\`./ncm-studio-freebsd-amd64\`"
emit "ncm-studio-freebsd-arm64" "FreeBSD arm64" "同上"
emit "ncm-studio-android-arm64" "Android / Termux" "在 Termux 里运行，浏览器开 127.0.0.1:8080"

cat <<EOF

所有单文件版本都**不带扩展名也可以直接跑**：它们没有任何动态依赖，拷到哪都能用。
\`checksums.txt\` 里是每个文件的 sha256。

## 运行

EOF

cat <<'EOF'
```bash
# 最简单的用法：扫主目录，输出到 ~/ncm-output，界面在 http://127.0.0.1:8080
./ncm-studio-linux-amd64

# 指定目录与并发
./ncm-studio-linux-amd64 -dir ~/Music -output ~/Music/out -workers 4

# 让同一局域网里的手机也能打开界面
./ncm-studio-linux-amd64 -host 0.0.0.0
```

| 参数 | 默认 | 说明 |
| --- | --- | --- |
| `-host` | `127.0.0.1` | 监听地址；`0.0.0.0` 才会对局域网开放 |
| `-port` | `8080` | 网页端口；被占用时自动顺延到下一个空闲端口 |
| `-dir` | 主目录 | 扫描 `.ncm` 的目录 |
| `-output` | `<dir>/ncm-output` | 解密输出目录 |
| `-workers` | `3` | 同时解密几个文件（1–16） |
| `-lyrics` | `both` | `off` / `embed` / `both` / `file` |
| `-workspace` | 程序所在目录 | 封面库、歌词缓存的存放位置 |
| `-config` | 系统配置目录 | 设置文件位置 |
| `-no-browser` | 关 | 启动时不自动打开浏览器 |
| `-version` | | 打印版本号 |

## 这一版里有什么

- **换了输出目录之后，重新解密「显示成功却一个文件都没写」的问题修了——而且把选择权留给你。**
  以前「已经解密过」只看记录里那个文件还在不在：记录指向旧目录、旧文件也还在，于是整批被当成
  已完成跳过，界面上一条条「成功」，新目录里却空空如也。现在**设置页多了一个独立的
  「重新解密到当前输出目录」按钮**：按一下就把记录里解密到别处的文件真正解密到当前输出目录
  （旧目录里的文件不删）。这些行在文件列表里也会标「（在另一個目錄）」，一眼能看出东西不在
  眼前。
- **设置里新增「已解密过的文件」：跳过 / 覆盖 / 保留旧的 / 每次询问。** 跳过是默认（和以前
  完全一致）；覆盖会重新解密并覆盖同名文件；保留旧的就是名字被占用时加到 `(1)`、`(2)`…，
  旧文件留着；**每次询问**则在开始解密时弹一次窗，问这批已解密的文件怎么办——答案只影响
  这一次，不会把设置改掉。

## 上一版（v1.0.6）里有什么

- **同一张专辑只写了一半专辑名的问题修了。** 有一张 12 首的专辑（Mutter 的《四季》），
  5 首带着专辑名、7 首空着，播放器里看就像分属好几个专辑。两个原因，都修了：
  - **匹配到了、但网易云对这首歌没有歌词**（古典、纯音乐最常见）时，以前什么都不写——
    `musicId`、专辑、歌名全空，只有"恰好有歌词"的那几首写全了。现在没有歌词也照样把
    ID、歌名、歌手、专辑写进文件，只是歌词那一栏仍是「無歌詞」，行上会补一句
    「已寫入 ID 和專輯」。写入模式照旧管着：`off` 和只出 `.lrc` 的模式不碰音频文件。
  - **搜索结果里同一段录音同时挂在原始专辑和再版/精选集上**时（标题、歌手、版本、时长
    全一样），以前一律列为「待確認」，于是这批文件既没有 ID 也没有专辑。现在这种**完全
    并列**取搜索排序的第一笔写进去，行上注明「有另一個版本得分相同」；录音和歌词本来就
    是同一段，差的只是专辑名和 ID 属于哪个发行版，想换可以在「补歌词」页重新挑。
- 顺带一个安全改动：只写身份（不写歌词）的操作走新的 `tag.SetCredit`，不会再碰歌词——
  以前想"只写 ID"只能拿空时间轴去写，那会把文件里已有的歌词清掉。

## 更早（v1.0.0 – v1.0.5）里有什么

- **选目录时能看到所有分区了。** 以前文件浏览器只给「主目录」一个入口，往上也越不过卷根，
  于是能选的永远是 C 盘里的目录——D 盘、E 盘、移动硬盘上的音乐库根本点不到。现在 Windows
  上**每个盘各有入口**（探测出来的：空光驱、拔掉的移动硬盘会自己消失），面包屑的**第一段
  就是盘符本身**，点它回到该分区的根；路径拆分同时认 `\` 和 `/`，Windows 路径不会再被当成
  一段而变成点不动的死胡同；新建文件夹、重命名也沿用原来的分隔符。Linux / Android 上行为
  不变（还是内部存储、SD 卡、根目录那几个入口）。
- **按名字搜歌词不会再"整片失败"了。** 网页版搜索接口对某些网络环境（代理/境外出口）
  会改回一个加密的 `{"result":"<十六进制>","abroad":true}`，程序读不懂，于是每一次按名称
  搜索都报 "search is unavailable"——表现就是**换了几首歌，歌词和 ID 全都没有**。现在遇到
  这种看不懂的回包会**自动改用旧版搜索接口**（同一个关键词、同样的字段，答的是明文），
  搜索恢复正常；真正的限流/登录墙仍然按原来的方式退避，不会去多打一次。
- **音频页有了自己的目录，不再和"扫描目录"绑在一起。** 以前补歌词 / 歌詞檔案 / AI / 封面 /
  资讯 这五页顶上的目录框改的是**转换的扫描目录**：在补歌词页换个文件夹，转换的 `.ncm`
  来源也一起变了，只能来回改。现在它们共用一个**音频目录**，默认跟随**输出目录**（解密出来
  的音频就在那儿），也能在设置里固定到别处、或清空回到"跟随输出目录"；转换的扫描目录只有
  转换页能动。两个目录从此互不影响。
- **AI 翻译的提示词分成两套，可切换。** 默认 **意译**：翻意思和情绪，读起来像目标语言写
  的歌词，允许为通顺增删虚词、翻习语时用等价说法；另一套 **字对字**：贴着原文的词序和
  结构翻，适合对着原文看。两套都保留硬约束——行数与时间轴一一对应、只输出 JSON、不加
  时间戳和注释。
- **AI 页的"服务商"下拉框空着的问题修了。** 以前一次加载失败就会被记成"已加载"，之后
  怎么点都是两个空下拉，只能刷新页面。现在会显示失败原因并可点着重试，每次打开这一页
  也会重新取一次；网页本身也改成不缓存，避免升级后拿旧页面配新接口。

- **Windows 上「补歌词 / 换封面 / 写翻译」终于真的写进文件了。** 以前这三个功能在
  Windows 上会把整条音轨复制完，最后一步改名覆盖时被系统拒绝（`Access is denied`），
  于是界面报失败、文件一个字节没变——看起来就像"根本没写入"。原因不是权限，而是
  程序自己还开着源文件句柄就去改名（Windows 不允许覆盖自己开着的文件）。现在改名之前
  先关句柄，并给播放器/杀毒软件留两三次重试。顺带：Windows 上 `go test ./...` 从
  51 个红变成**全绿**。
- **元数据为空的 `.ncm` 不再只剩一张封面**：标题/歌手从源文件名拆出来写进标签；没有 ID
  时按名字搜一次网易云，确信才把搜到的 ID、歌名、歌手、专辑写进文件并抓歌词；不确定就
  一个猜测值都不写，原因写在这一行上。
- **记录和资讯页拿得到 ID 了**：解密记录以前存的是 `xxx.ncm` 和 `musicId: 0`，现在存
  `歌手 - 歌名` 和实际用于抓歌词的 ID。
- **Windows 双击不再闪退**：端口被占自动顺延、设置目录不可写就回退、真起不来时窗口停住
  等回车；双击 exe 自动打开界面（`-no-browser` 可关）。
- **新增 setup 安装包**：按用户装到 `%LOCALAPPDATA%\Programs\ncm-studio`，不弹 UAC，
  带开始菜单/桌面快捷方式和卸载项，卸载默认保留封面库和设置。
- **没有歌曲 ID 的文件也能按名称找封面**：按钮变成「按名称查找」，确信直接取图并记下 ID，
  不确信就列候选让你挑。
- **扫描大小过滤**：默认跳过小于 500 KB 的文件，跳过的行仍列出并写明原因。
- **封面按名称补全**、**换封面不再重写整个文件**（padding 内原地改写）、**扫描开销降到 1/10**。

## 校验

```bash
sha256sum -c checksums.txt
```

EOF

if [ -n "$COMMIT" ]; then
  printf '从提交 `%s` 构建。\n' "$COMMIT"
fi
