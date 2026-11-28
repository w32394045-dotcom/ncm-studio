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

- **元数据为空的 `.ncm` 不再只剩一张封面。** 有些容器里没有 `musicId`，也没有歌名/歌手/
  专辑（第三方工具存的，或者客户端压根没写）。以前这类文件解密出来只有封面，看着像
  "歌词什么都没抓"，其实是解密这步根本没有 ID 可以去抓。现在：标题和歌手从**源文件名**
  拆出来写进标签；没有 ID 时**按名字搜一次**网易云，确信是这一首才把搜到的 ID、歌名、
  歌手、专辑写进文件并抓歌词；不够确信就一个猜测值都不写，原因写在这一行上。判断标准和
  补歌词、补封面是同一套，不确定只提示。
- **记录和资讯页拿得到 ID 了。** 解密记录以前存的是源文件名（`xxx.ncm`）和 `musicId: 0`，
  所以封面页的「官方封面」和资讯页的 ID 一栏对这些文件是空的。现在记录里是
  `歌手 - 歌名` 和实际用于抓歌词的 ID（可能来自那次按名称搜索）。
- **没有元数据的文件在列表里不再是空标题。** 名字和歌手来自文件名，之后补全的信息
  （补歌词、补封面）也会写回文件。

## 上一版（v1.0.1）里有什么

- **Windows 双击不再闪退**。以前端口被占（8080 很热门）或者设置目录写不进去时，
  程序记一行错就退出，控制台窗口跟着一起消失，看起来就是"一闪就没了、打不开"。
  现在：端口被占自动往后顺延（最多九个，再不行由系统分配）；设置目录不可写就退到
  exe 旁边的 `ncm-studio-data\config`、再退到系统临时目录，并说明实际用的是哪个；
  真的起不来时窗口会停住、把原因和四个目录列出来等你按回车，而不是自己消失。
- **双击 exe 会自动打开界面**。以前只会打印一个地址，得自己去浏览器里敲；
  被服务管理器或管道拉起来时不会多开标签页，`-no-browser` 可以关掉。
- **没有歌曲 ID 的文件也能按名称找封面**。封面编辑器里那个按钮以前在文件不带
  `musicId` 时整个隐藏，现在会变成「按名称查找」：把握足够就直接取官方大图并记住搜到的
  ID；把握不够就把候选（歌名 · 歌手 · 专辑）列出来，挑一首点「用这首」才取它的图。
  判定标准与批量补封面、补歌词同一套，不确定就不写。

## 更早（v1.0.0）里有什么

- **扫描大小过滤**（设置页）：数字 + KB/MB/GB 单位，默认跳过小于 500 KB 的文件；
  这类文件基本都是没下完或损坏的。被跳过的行仍然列出来并写明原因，不是悄悄消失。
- **封面按名称补全**：没有封面的文件用标签和文件名去搜索，匹配确定后写入官方封面；
  不确定的标成「待确认」不写。可以随时停止。
- **换封面不再重写整个文件**：元数据链里有 padding 时原地改写，实测 40 MB 的曲子
  只写 0.08 MB；塞不下才回退整文件重写。
- **扫描每个文件的开销降到 1/10**：元数据窗口按实际链长分配，只看「有没有封面」时
  不再把整张封面图复制进内存（每文件 1.1 MB → 106 KB 分配）。
- 改完封面后**列表里那一个文件的缩略图立即更新**，不用重扫页面。

## 校验

```bash
sha256sum -c checksums.txt
```

EOF

if [ -n "$COMMIT" ]; then
  printf '从提交 `%s` 构建。\n' "$COMMIT"
fi
