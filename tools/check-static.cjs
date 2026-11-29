// The static checks the Go suite does not cover, run here because a machine
// without a Go toolchain still has to be able to check its own work:
//   TestEveryKeyTheUIRefersToExists — every key index.html asks for is in the
//     tables, in every language;
//   TestTranslationsCoverEveryKey — no language is missing a key another has;
//   the page's path helpers — splitPath/joinPath/baseName/rootLabel are run
//     against Windows, UNC and unix paths, because "C:\Music" split on "/" is
//     one segment and silently unclickable.
//
// Run it from anywhere: node tools/check-static.cjs
const fs = require("fs");
const path = require("path");
const root = path.resolve(__dirname, "..");
const html = fs.readFileSync(path.join(root, "internal/web/static/index.html"), "utf8");
const dict = JSON.parse(fs.readFileSync(path.join(root, "internal/web/static/i18n.json"), "utf8"));

const keys = new Set();
// A key that is built from a prefix at run time ("stage." + name). The bare
// prefix is recorded here and expanded below; it is not itself a key.
const prefixes = new Set();
const addKey = (k) => {
  if (/[.$^]|\.$/.test(k) && k.endsWith(".")) prefixes.add(k);
  else keys.add(k);
};
for (const m of html.matchAll(/\bt\(\s*"([A-Za-z0-9_.]+)"/g)) addKey(m[1]);
for (const m of html.matchAll(/\bt\(\s*'([A-Za-z0-9_.]+)'/g)) addKey(m[1]);
for (const m of html.matchAll(/data-i18n="([^"]+)"/g)) addKey(m[1].trim());
for (const m of html.matchAll(/data-i18n-attr="([^"]+)"/g)) {
  for (const pair of m[1].split(",")) {
    const at = pair.indexOf(":");
    if (at >= 0) addKey(pair.slice(at + 1).trim());
  }
}
for (const prefix of prefixes) {
  for (const k of Object.keys(dict["en"])) if (k.startsWith(prefix)) keys.add(k);
}

const langs = Object.keys(dict);
const missing = [];
for (const k of keys) for (const l of langs) if (!(k in dict[l])) missing.push(`${l}:${k}`);

console.log(`UI refers to ${keys.size} keys; languages: ${langs.join(", ")}`);
console.log(missing.length ? `MISSING: ${missing.join(" ")}` : "all present in every language");

const all = new Set();
for (const l of langs) for (const k of Object.keys(dict[l])) all.add(k);
const uneven = [];
for (const l of langs) {
  const miss = [...all].filter((k) => !(k in dict[l]));
  if (miss.length) uneven.push(`${l} missing ${miss.length}: ${miss.slice(0, 5).join(",")}`);
}
console.log(`tables hold ${all.size} keys; ${uneven.length ? uneven.join(" | ") : "every language complete"}`);

// The keys this session added, so their presence is explicit rather than
// implied by the totals.
const added = [
  "settings.minSize", "settings.minSizeHint", "settings.minSizePlaceholder", "settings.minSizeOff",
  "source.tooSmall", "source.skipped",
  "covers.fill", "covers.fillHint", "covers.fillConfirm", "covers.fillStop", "covers.fillStopping",
  "covers.fillProgress", "covers.fillDone", "covers.fillNone", "covers.fillToast", "covers.fillStopped",
  "covers.finding", "covers.filled", "covers.alreadyHas",
];
const absent = added.filter((k) => !(k in dict["en"]));
console.log(absent.length ? `ADDED KEYS MISSING: ${absent.join(" ")}` : `all ${added.length} new keys present`);

// The page's path helpers, run for real. A Windows path split on "/" is a single
// segment, which is what made the folder browser unable to leave the drive it
// started on — a bug no key check can catch, because every key was present.
const start = html.indexOf("// Paths arrive in the host's own form");
const end = html.indexOf("/* ── Tabs", start);
if (start < 0 || end < 0) {
  console.log("PATH HELPERS: could not locate the helper block");
  process.exitCode = 1;
} else {
  const helpers = new Function(
    "S", "t",
    html.slice(start, end) + "\nreturn { splitPath, joinPath, baseName, rootLabel };",
  );
  const stub = (lang, table) => {
    const S = { lang, dict: { [lang]: table, en: {} } };
    const t = (key) => (table[key] === undefined ? key : table[key]);
    return helpers(S, t);
  };
  const { splitPath, joinPath, baseName, rootLabel } = stub("zh-TW", { "files.root.home": "主目錄" });

  const cases = [
    ["split a drive path", splitPath("C:\\Users\\ptfm\\Music"), { root: "C:\\", parts: ["Users", "ptfm", "Music"] }],
    ["split a drive root", splitPath("C:\\"), { root: "C:\\", parts: [] }],
    ["split a unix path", splitPath("/home/me"), { root: "/", parts: ["home", "me"] }],
    ["split a UNC share", splitPath("\\\\nas\\share\\music"), { root: "\\\\nas\\share", parts: ["music"] }],
    ["join onto a drive root", joinPath("C:\\", "x"), "C:\\x"],
    ["join deeper, keeping the backslash", joinPath("C:\\Users", "x"), "C:\\Users\\x"],
    ["join a unix path", joinPath("/home/me", "x"), "/home/me/x"],
    ["basename of a windows path", baseName("D:\\Music\\song.flac"), "song.flac"],
    ["basename of a unix directory", baseName("/a/b/"), "b"],
    ["label a drive", rootLabel({ name: "D:", path: "D:\\" }), "D:"],
    ["label a translated shortcut", rootLabel({ name: "home", path: "C:\\Users\\x" }), "主目錄"],
    ["label an unknown shortcut", rootLabel({ name: "weird", path: "/x" }), "weird"],
  ];

  const bad = [];
  for (const [what, got, want] of cases) {
    if (JSON.stringify(got) !== JSON.stringify(want)) bad.push(`${what}: got ${JSON.stringify(got)}, want ${JSON.stringify(want)}`);
  }
  // Every breadcrumb has to land on a real ancestor, and the last one on the path
  // itself: a crumb that reloads the same folder is the same dead end.
  for (const p of ["C:\\Users\\ptfm\\Music", "/home/me", "C:\\"]) {
    const sp = splitPath(p);
    let acc = sp.root;
    const targets = [acc];
    for (const part of sp.parts) targets.push((acc = joinPath(acc, part)));
    if (targets[targets.length - 1] !== p) bad.push(`breadcrumb for ${p} ends at ${targets[targets.length - 1]}`);
  }
  console.log(bad.length ? `PATH HELPERS BROKEN: ${bad.join(" | ")}` : `all ${cases.length + 3} path helper checks pass`);
  if (bad.length) process.exitCode = 1;
}

