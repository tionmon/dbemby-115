import fs from "node:fs";
import path from "node:path";
import vm from "node:vm";
import { fileURLToPath } from "node:url";

const here = path.dirname(fileURLToPath(import.meta.url));
const source = fs.readFileSync(path.join(here, "javdb-helper.user.js"), "utf8");
const start = source.indexOf("// ==== DBEMBY_PURE_LOGIC_START ====");
const end = source.indexOf("// ==== DBEMBY_PURE_LOGIC_END ====");
const playEnd = source.indexOf("// Trailer client");
if (start < 0 || end < 0 || playEnd < 0) throw new Error("markers not found");

const store = new Map();
const sandbox = {
  GM_getValue: (k, d) => (store.has(k) ? store.get(k) : d),
  GM_setValue: (k, v) => store.set(k, v),
  GM_xmlhttpRequest: () => {},
  TextEncoder,
  btoa,
  URL,
  URLSearchParams,
  setTimeout,
  clearTimeout,
};
vm.createContext(sandbox);
vm.runInContext(
  `${source.slice(start, playEnd)}\nthis.api = { extractCode, findCodeMatch, normalizeCodeInput, codesEquivalent, firstLetterForCode, targetDirFor, formatBytes, stripDomainPrefix, movieIdFromHref, extractCardCode, fileExt, isSubtitle, linkName, isExtractableDownloadUrl, isSubtitleOnlyDownloadItem, chooseDefaultDownloadIndex, magnetHashOf, parseSizeBytes, detectMagnetTags, mergeAggregatedMagnets, extractTranslatableTitle, buildReleaseSortUrl, computeAgeAtDate, inferSubtitleLangTag, escapeHtml, getConfig, saveConfig, effectiveTranslateMode, effectiveMagnetAutoSearch, clampListCardColumns, clampListPageWidth, normalizeListTitleLines, normalizeListCoverMode, applyHealthMeta, buildPlayerLaunchUrl, normalizeServerUrl, normalizeVrPlayerScheme, isVrMedia, resolvePlayerScheme, getPlayerLabelFor };`,
  sandbox,
);
const api = sandbox.api;

let passed = 0;
let failed = 0;
function check(name, condition, detail = "") {
  if (condition) passed += 1;
  else {
    failed += 1;
    console.error("FAIL", name, detail);
  }
}

// 1. Code extraction
const codeCases = {
  "JUR-963": "JUR-963",
  "jur 963": "JUR-963",
  "JUR963": "JUR-963",
  "[44x.me]ABP-368": "ABP-368",
  "SIVR-381": "SIVR-381",
  "MIDA-139-C": "MIDA-139",
  "JUR-963-LTX.mp4": "JUR-963",
  "HEYZO-1234": "HEYZO-1234",
  "VRKM-01962": "VRKM-01962",
  "S2M-001": "S2M-001",
  "T28-123": "T28-123",
  "259LUXU-1234": "259LUXU-1234",
  "1PONDO-1234": "1PONDO-1234",
  "FC2-PPV-1234567": "FC2-PPV-1234567",
  "Tokyo-Hot-n1234": "TOKYO-HOT-N1234",
  "avfan10.com@juvr00221.part1.mp4": "JUVR-00221",
  "woshimo12@www.SexInSex.net@ANX-011.mp4": "ANX-011",
};
for (const [input, expected] of Object.entries(codeCases)) {
  check(`extractCode(${input})`, api.extractCode(input) === expected, String(api.extractCode(input)));
}
for (const input of ["H264", "X265", "1080p", "2160p", "S01E02", "PART-01", "CD-01", "SP-02", "2024-01-01", "WEB-DL", "DDP5.1", "60FPS", "4K"]) {
  check(`extractCode non-code ${input}`, api.extractCode(input) === null, String(api.extractCode(input)));
}

// 2. Movie ID & card code parsing
for (const [input, expected] of Object.entries({
  "/v/wK03gn": "wK03gn",
  "https://javdb.com/v/0exwD0?x=1#top": "0exwD0",
  "https://javdb.com/v/abc%2Ddef/": "abc-def",
  "/lists/E2GdJ3": "",
  "": "",
})) {
  check(`movieIdFromHref(${input})`, api.movieIdFromHref(input) === expected, String(api.movieIdFromHref(input)));
}
for (const [input, expected] of [
  [{ strongText: "SAN-519 夫が会社をリストラされ", titleText: "SAN-519 夫が会社をリストラされ" }, "SAN-519"],
  [{ titleText: "ABP-441 我的临时性伴侣是矢田部和纱" }, "ABP-441"],
  [{ strongText: "普通标题", titleText: "普通标题", linkTitle: "JUR-963 作品标题" }, "JUR-963"],
  [{ strongText: "121926_100 素人作品", titleText: "121926_100 素人作品" }, ""],
]) {
  check(`extractCardCode(${JSON.stringify(input)})`, api.extractCardCode(input) === expected, String(api.extractCardCode(input)));
}

// 3. Target dir, codesEquivalent, download URL helpers
check("targetDirFor standard", api.targetDirFor("nsfw/dbemby", "jur-963") === "/nsfw/dbemby/J/JUR-963");
check("codesEquivalent zero-pad", api.codesEquivalent("SIVR-00381", "SIVR-381") && !api.codesEquivalent("SIVR-381", "SIVR-382"));
check("isExtractableDownloadUrl magnet", api.isExtractableDownloadUrl("magnet:?xt=urn:btih:0123456789abcdef0123456789abcdef01234567"));
check("isExtractableDownloadUrl ed2k", api.isExtractableDownloadUrl("ed2k://|file|JUR-963.mp4|123456|0123456789abcdef0123456789abcdef|/"));
check("isExtractableDownloadUrl rejects http", !api.isExtractableDownloadUrl("https://example.com/a.mp4"));
check("linkName ed2k", api.linkName("ed2k://|file|SIVR-476-cd1.mp4|123|0123456789abcdef0123456789abcdef|/") === "SIVR-476-cd1.mp4");
check("chooseDefaultDownloadIndex skips subtitle-only", api.chooseDefaultDownloadIndex([
  { name: "JUR-963.srt", files: "1", url: "magnet:?xt=urn:btih:aaa" },
  { name: "JUR-963.mp4", files: "1", url: "magnet:?xt=urn:btih:bbb" },
]) === 1);

// 4. Legacy v0.x config seamless migration -> unified serverUrl
store.clear();
store.set("dbemby_play_service_url", "http://192.168.1.164:11513/");
store.set("dbemby_mcp_token", "db115_saved_token");
store.set("dbemby_player_scheme", "mpv");
const migrated = api.getConfig();
check("migrates legacy playServiceUrl -> serverUrl", migrated.serverUrl === "http://192.168.1.164:11513", JSON.stringify(migrated));
check("preserves legacy token & playerScheme", migrated.token === "db115_saved_token" && migrated.playerScheme === "mpv");

store.clear();
store.set("dbemby_mcp_url", "http://192.168.1.164:11513/mcp-server");
check("migrates legacy mcpUrl stripping /mcp-server", api.getConfig().serverUrl === "http://192.168.1.164:11513");

// 5. Player URL builders & independent 2D vs VR player routing + multi-window mode
check("mpv scheme multi-window default", api.buildPlayerLaunchUrl("http://192.168.1.164:11513/p/abc/a.mp4", "mpv") === "mpv://http://192.168.1.164:11513/p/abc/a.mp4#dbemby_mode=new");
check("mpv scheme single-window reuse", api.buildPlayerLaunchUrl("http://192.168.1.164:11513/p/abc/a.mp4", "mpv", false) === "mpv://http://192.168.1.164:11513/p/abc/a.mp4#dbemby_mode=reuse");
check("potplayer scheme multi-window", api.buildPlayerLaunchUrl("http://192.168.1.164:11513/p/abc/a.mp4", "potplayer", true) === "potplayer://http://192.168.1.164:11513/p/abc/a.mp4#dbemby_mode=new");
check("mpv-handler scheme", api.buildPlayerLaunchUrl("http://192.168.1.164:11513/p/abc/a.mp4", "mpv-handler").startsWith("mpv-handler://play/"));
check("copy scheme pristine", api.buildPlayerLaunchUrl("http://192.168.1.164:11513/p/abc/a.mp4", "copy") === "http://192.168.1.164:11513/p/abc/a.mp4");

for (const vrCode of ["DSVR-1650", "3DSVR-1650", "SIVR-381", "VRKM-1694", "KIWVR-349", "VRTM-500"]) {
  check(`isVrMedia(${vrCode}) true`, api.isVrMedia(vrCode) === true);
}
for (const flatCode of ["JUR-963", "STARS-804", "ABP-368", "MIDA-139"]) {
  check(`isVrMedia(${flatCode}) false`, api.isVrMedia(flatCode) === false);
}
check("isVrMedia via record.items[].isVr", api.isVrMedia("CBIKMV-100", { items: [{ isVr: true, fileName: "CBIKMV-100.mp4" }] }) === true);
check("isVrMedia via filename VR_8K", api.isVrMedia("FOO-123", null, "FOO-123_VR_8K.mp4") === true);

store.clear();
api.saveConfig({ playerScheme: "mpv", vrPlayerScheme: "potplayer" });
check("vrPlayerScheme persists", api.getConfig().vrPlayerScheme === "potplayer");
check("2D routes to mpv", api.resolvePlayerScheme("JUR-963") === "mpv" && api.getPlayerLabelFor("JUR-963") === "MPV");
check("VR code routes to potplayer", api.resolvePlayerScheme("DSVR-1650") === "potplayer" && api.getPlayerLabelFor("DSVR-1650") === "PotPlayer");
check("VR metadata routes to potplayer", api.resolvePlayerScheme("CBIKMV-100", { isVr: true }) === "potplayer");

api.saveConfig({ playerScheme: "mpv", vrPlayerScheme: "" });
check("empty vrPlayerScheme follows 2D mpv", api.resolvePlayerScheme("DSVR-1650") === "mpv");

// 6. Magnet aggregator pure helpers (hash hex/base32/ed2k, size parser, merge dedup)
const hex40 = "0123456789abcdef0123456789abcdef01234567";
const b32_32 = (() => {
  const alpha = "ABCDEFGHIJKLMNOPQRSTUVWXYZ234567";
  const bytes = Buffer.from(hex40, "hex");
  let bits = 0, val = 0, out = "";
  for (const b of bytes) {
    val = (val << 8) | b;
    bits += 8;
    while (bits >= 5) { bits -= 5; out += alpha[(val >> bits) & 31]; }
  }
  return out;
})();
check("magnetHashOf 40-hex", api.magnetHashOf(`magnet:?xt=urn:btih:${hex40.toUpperCase()}&dn=JUR-963`) === hex40);
check("magnetHashOf 32-base32", b32_32.length === 32 && api.magnetHashOf(`magnet:?xt=urn:btih:${b32_32}`) === hex40, api.magnetHashOf(`magnet:?xt=urn:btih:${b32_32}`));
check("magnetHashOf ed2k", api.magnetHashOf("ed2k://|file|JUR-963.mp4|1234|ABCDEF0123456789ABCDEF0123456789|/") === "ed2k:abcdef0123456789abcdef0123456789");
check("parseSizeBytes GiB", api.parseSizeBytes("4.50 GiB") === Math.round(4.5 * 1024 ** 3));
check("parseSizeBytes MB", api.parseSizeBytes("1,200 MB") === 1200 * 1024 ** 2);

const merged = api.mergeAggregatedMagnets(
  [{ url: `magnet:?xt=urn:btih:${hex40}`, type: "magnet", name: "JUR-963-C.mp4", size: "4.10 GB", date: "2026-05-24", tags: ["高清"] }],
  [
    { hash: hex40, title: "JUR-963-C 4K", maglink: `magnet:?xt=urn:btih:${hex40}`, size: "4.50 GB", sizeBytes: Math.round(4.5 * 1024 ** 3), sources: [{ key: "sukebei", label: "Sukebei" }] },
    { hash: "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb", title: "JUR-963-LTX", maglink: "magnet:?xt=urn:btih:bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb", size: "3.20 GB", isLtx: true, sources: [{ key: "u3c3", label: "U3C3" }] },
  ],
);
check("mergeAggregatedMagnets deduplicates native + remote", merged.length === 2, String(merged.length));
check("mergeAggregatedMagnets combines sources", merged[0].sourceCount === 2 && merged[0].hasNative === true && merged[0].sourceKeys.includes("sukebei"), JSON.stringify(merged[0]));
check("mergeAggregatedMagnets marks remote-only as !hasNative", merged[1].hasNative === false && merged[1].tags.includes("LTX"), JSON.stringify(merged[1]));

// 7. Title translation extraction & preference inheritance
check("extractTranslatableTitle strips leading code", api.extractTranslatableTitle("JUR-963 新人！専属デビュー 美少女", "JUR-963") === "新人！専属デビュー 美少女");
check("extractTranslatableTitle strips bracketed code", api.extractTranslatableTitle("[JUR-963] タイトル", "JUR-963") === "タイトル");
check("extractTranslatableTitle skips code-only", api.extractTranslatableTitle("JUR-963", "JUR-963") === "");

store.clear();
api.applyHealthMeta({ translateMode: "auto", magnetAutoSearch: true });
check("effectiveTranslateMode inherits server auto", api.effectiveTranslateMode() === "auto");
check("effectiveMagnetAutoSearch inherits server true", api.effectiveMagnetAutoSearch() === true);
api.saveConfig({ translateMode: "click", magnetAutoSearch: "off" });
check("local override takes precedence", api.effectiveTranslateMode() === "click" && api.effectiveMagnetAutoSearch() === false);

// 8. List card layout sizing preferences & clamps
check("clampListCardColumns bounds", api.clampListCardColumns(1) === 2 && api.clampListCardColumns(12) === 8 && api.clampListCardColumns(3) === 3);
check("clampListPageWidth bounds", api.clampListPageWidth(40) === 60 && api.clampListPageWidth(120) === 100 && api.clampListPageWidth(92) === 92);
check("normalizeListTitleLines", api.normalizeListTitleLines(0) === 0 && api.normalizeListTitleLines(4) === 4 && api.normalizeListTitleLines(99) === 3);
check("normalizeListCoverMode", api.normalizeListCoverMode("portrait") === "portrait" && api.normalizeListCoverMode("other") === "landscape");
api.saveConfig({ listLayoutEnabled: true, listCardColumns: 3, listPageWidth: 98, listTitleLines: 0, listCoverMode: "portrait", listHideScore: false });
const lc = api.getConfig();
check("list layout config persists", lc.listLayoutEnabled === true && lc.listCardColumns === 3 && lc.listPageWidth === 98 && lc.listTitleLines === 0 && lc.listCoverMode === "portrait" && lc.listHideScore === false, JSON.stringify(lc));

// 9. v1.3.0: Release sort URL rewriter, age calculator, subtitle lang tag & HTML escape
check("buildReleaseSortUrl appends vft=1&vst=1 on entry routes", api.buildReleaseSortUrl("https://javdb.com/censored") === "https://javdb.com/censored?vft=1&vst=1");
check("buildReleaseSortUrl handles root path", api.buildReleaseSortUrl("/", "https://javdb.com") === "https://javdb.com/?vft=1&vst=1");
check("buildReleaseSortUrl leaves existing query untouched", api.buildReleaseSortUrl("https://javdb.com/censored?page=2") === "");
check("buildReleaseSortUrl skips detail & actor pages", api.buildReleaseSortUrl("https://javdb.com/v/abc123") === "" && api.buildReleaseSortUrl("https://javdb.com/actors/xyz") === "");
check("computeAgeAtDate computes exact release age", api.computeAgeAtDate("2000-02-19", "2024-02-18") === 23 && api.computeAgeAtDate("2000-02-19", "2024-02-19") === 24);
check("inferSubtitleLangTag detects zh/zh-tw/en", api.inferSubtitleLangTag(["简体"], "a.srt") === "zh" && api.inferSubtitleLangTag(["繁体"], "a.srt") === "zh-tw" && api.inferSubtitleLangTag(["EN"], "a.srt") === "en");
check("escapeHtml escapes dangerous chars", api.escapeHtml(`<a "b">'c'&`) === "&lt;a &quot;b&quot;&gt;&#39;c&#39;&amp;");
api.saveConfig({ listHideInLibrary: true, listHideBlockedActors: false, listOpenNewTab: false, listReleaseSort: false, listCoverHoverPreview: false, listImmersiveMode: true });
const lc2 = api.getConfig();
check("v1.3.0+ list efficiency & immersive prefs persist", lc2.listHideInLibrary === true && lc2.listHideBlockedActors === false && lc2.listOpenNewTab === false && lc2.listReleaseSort === false && lc2.listCoverHoverPreview === false && lc2.listImmersiveMode === true, JSON.stringify(lc2));

console.log(`Passed ${passed}, failed ${failed}`);
if (failed > 0) process.exit(1);
