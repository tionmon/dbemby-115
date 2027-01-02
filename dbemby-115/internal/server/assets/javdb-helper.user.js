// ==UserScript==
// @name         JavDB 助手（预告 / VR / 短评 / 115 / Emby）
// @namespace    https://github.com/tionmon/dbemby
// @version      0.1.0
// @description  JavDB 作品页与列表页增强：Emby 一键并发预刮削与 STRM 极速入库、详情页自动预热、全屏沉浸海报墙、自定义列表卡片与过滤、外挂字幕 115 直传、演员百科与跨设备收藏屏蔽、4 站稳定磁力聚合、预告片/VR、标题翻译与 302 极速起播。
// @author       tionmon
// @match        https://javdb.com/*
// @include      /^https:\/\/javdb[0-9]*\.com\/.*$/
// @run-at       document-idle
// @noframes
// @grant        GM_xmlhttpRequest
// @grant        GM_getValue
// @grant        GM_setValue
// @grant        GM_addValueChangeListener
// @grant        GM_addStyle
// @grant        GM_registerMenuCommand
// @grant        unsafeWindow
// @connect      api.video.dmm.co.jp
// @connect      javdb.com
// @connect      192.168.1.164
// @connect      *
// @require      https://cdn.jsdelivr.net/npm/three-vr-player@0.11.0/dist/three-vr-player.standalone.js
// @license      MIT
// ==/UserScript==

(function () {
  "use strict";

  // ==== DBEMBY_PURE_LOGIC_START ====
  const SUBTITLE_EXTENSIONS = new Set(["srt", "ass", "ssa", "vtt", "sub"]);
  const EXCLUDED_CODE_PREFIXES = new Set([
    "PART", "PT", "CD", "DISC", "DISK", "VOL", "VOLUME", "EP", "EPISODE",
    "SP", "SPECIAL", "SAMPLE", "TRAILER", "TEASER", "SCREEN", "SCREENSHOT",
    "PREVIEW", "FPS", "HDR", "HDR10", "WEB", "WEBDL", "WEBRIP", "BLURAY",
    "BDRIP", "REMUX", "X264", "X265", "H264", "H265", "HEVC", "AVC", "AAC",
    "AC3", "DTS", "FLAC", "MP3", "MP4", "MKV", "AVI", "WMV", "M4V", "RMVB",
    "TS", "ISO", "RAR", "ZIP", "7Z", "CHS", "CHT", "GB", "BIG5",
    "UNCENSORED", "LEAK", "LEAKED", "LTX", "VR", "UHD", "FHD", "HD", "SD",
    "4K", "8K", "60FPS", "120FPS", "DDP", "DD", "ATMOS", "DV", "10BIT", "8BIT",
  ]);
  const DOMAIN_RE = /(?:^|[^A-Za-z0-9])(?:[A-Za-z0-9-]+\.)+(?:com|net|org|co|la|cc|tv|me|vip|xyz)(?![A-Za-z0-9])/i;
  const BRACKET_DOMAIN_RE = /^\s*(?:\[[^\]]*(?:\.com|\.net|\.org|\.co|\.la|\.cc|\.tv|\.me|\.vip|\.xyz)[^\]]*\]|\([^)]*(?:\.com|\.net|\.org|\.co|\.la|\.cc|\.tv|\.me|\.vip|\.xyz)[^)]*\)|【[^】]*(?:\.com|\.net|\.org|\.co|\.la|\.cc|\.tv|\.me|\.vip|\.xyz)[^】]*】)\s*/i;
  const LEADING_DOMAIN_RE = /^\s*(?:[A-Za-z0-9-]+\.)+(?:com|net|org|co|la|cc|tv|me|vip|xyz)(?:[/_-]+|\s+)/i;

  function sleep(ms) {
    return new Promise((resolve) => setTimeout(resolve, ms));
  }

  function stripDomainPrefix(value) {
    let text = String(value || "").trim();
    if (text.includes("@")) {
      const parts = text.split("@");
      if (parts.slice(0, -1).some((part) => DOMAIN_RE.test(part))) {
        text = parts[parts.length - 1].trim();
      }
    }
    return text.replace(BRACKET_DOMAIN_RE, "").replace(LEADING_DOMAIN_RE, "").trim();
  }

  function canonicalDigits(prefix, digits) {
    if (prefix && /^\d/.test(prefix)) return digits;
    return digits.length <= 3 ? digits.padStart(3, "0") : digits;
  }

  function findCodeMatch(text, { decode = false, stripDomain = true } = {}) {
    let raw = String(text || "");
    if (decode) {
      try { raw = decodeURIComponent(raw.replace(/\+/g, " ")); } catch (_) { /* ignore */ }
    }
    if (stripDomain) raw = stripDomainPrefix(raw);
    if (!raw) return null;

    let match = raw.match(/FC2[-\s_]*PPV[-\s_]*(\d{6,9})/i);
    if (match) {
      return { code: `FC2-PPV-${match[1]}`, start: match.index, end: match.index + match[0].length };
    }
    match = raw.match(/TOKYO[-\s_]*HOT[-\s_]*N?[-\s_]*(\d{3,5})/i);
    if (match) {
      return { code: `TOKYO-HOT-N${match[1]}`, start: match.index, end: match.index + match[0].length };
    }
    const patterns = [
      /(?<![A-Z0-9])([A-Z]{2,10})[-_\s]*(\d{2,5})(?![A-Z0-9])/gi,
      /(?<![A-Z0-9])([A-Z0-9]{2,10})[-_\s]+(\d{2,5})(?![A-Z0-9])/gi,
    ];
    for (const pattern of patterns) {
      for (const candidate of raw.matchAll(pattern)) {
        const prefix = candidate[1].toUpperCase();
        const digits = candidate[2];
        if (!/[A-Z]/.test(prefix)) continue;
        if (EXCLUDED_CODE_PREFIXES.has(prefix)) continue;
        if (/^S\d+E?$/.test(prefix)) continue;
        return {
          code: `${prefix}-${canonicalDigits(prefix, digits)}`,
          start: candidate.index,
          end: candidate.index + candidate[0].length,
        };
      }
    }
    return null;
  }

  function extractCode(text) {
    const match = findCodeMatch(text, { decode: true });
    return match ? match.code : null;
  }

  function movieIdFromHref(href) {
    const text = String(href || "").trim();
    if (!text) return "";
    const match = text.match(/\/v\/([^/?#]+)(?:[/?#]|$)/);
    if (!match) return "";
    try {
      return decodeURIComponent(match[1]);
    } catch (_) {
      return match[1];
    }
  }

  function extractCardCode({ strongText = "", titleText = "", linkTitle = "" } = {}) {
    for (const text of [strongText, titleText, linkTitle]) {
      const code = extractCode(text);
      if (code) return code;
    }
    return "";
  }

  function normalizeCodeInput(value) {
    const text = String(value || "").trim();
    if (!text) throw new Error("番号为空");
    const extracted = extractCode(text);
    if (extracted) return extracted;
    const normalized = text.toUpperCase().replace(/[\s_]+/g, "-").replace(/^[-.]+|[-.]+$/g, "");
    if (!normalized || normalized.includes("..") || !/^[A-Z0-9][A-Z0-9._-]{0,63}$/.test(normalized)) {
      throw new Error(`无法规范化番号: ${value}`);
    }
    return normalized;
  }

  function codesEquivalent(left, right) {
    const parts = (value) => {
      const match = String(value || "").toUpperCase().match(/^(.*?)(\d+)$/);
      return match ? [match[1], Number(match[2])] : [String(value || "").toUpperCase(), null];
    };
    const [lp, ln] = parts(left);
    const [rp, rn] = parts(right);
    return lp === rp && ln === rn;
  }

  function firstLetterForCode(code) {
    for (const char of String(code || "")) {
      if (/[A-Za-z0-9]/.test(char)) return char.toUpperCase();
    }
    return "_";
  }

  function targetDirFor(root, code) {
    const cleanRoot = String(root || "nsfw/dbemby").replace(/^\/+|\/+$/g, "") || "nsfw/dbemby";
    const norm = normalizeCodeInput(code);
    return `/${cleanRoot}/${firstLetterForCode(norm)}/${norm}`;
  }

  function fileExt(name) {
    const text = String(name || "").trim();
    const match = text.match(/\.([A-Za-z0-9]{1,10})$/);
    return match ? match[1].toLowerCase() : "";
  }

  function isSubtitle(name) {
    return SUBTITLE_EXTENSIONS.has(fileExt(name));
  }

  function formatBytes(value) {
    let size = Number(value) || 0;
    if (size <= 0) return "0 B";
    const units = ["B", "KB", "MB", "GB", "TB"];
    let index = 0;
    while (size >= 1024 && index < units.length - 1) {
      size /= 1024;
      index += 1;
    }
    return `${size.toFixed(2)} ${units[index]}`;
  }

  function linkName(url) {
    const text = String(url || "");
    if (text.toLowerCase().startsWith("magnet:")) {
      try {
        return new URLSearchParams(text.split("?")[1] || "").get("dn") || "";
      } catch (_) {
        return "";
      }
    }
    if (text.toLowerCase().startsWith("ed2k://|file|")) {
      const raw = text.split("|")[2] || "";
      try {
        return decodeURIComponent(raw);
      } catch (_) {
        return raw;
      }
    }
    return "";
  }

  function isExtractableDownloadUrl(url) {
    const text = String(url || "").trim();
    if (/^magnet:\?/i.test(text)) return true;
    if (/^ed2k:\/\/\|file\|[^|]+\|\d+\|[0-9a-f]{32}\|/i.test(text)) return true;
    return false;
  }

  function isSubtitleOnlyDownloadItem(item) {
    const files = String(item?.files || "").trim();
    if (files && files !== "1") return false;
    const name = String(item?.name || "").trim();
    const fromUrl = linkName(item?.url || "").trim();
    return (Boolean(name) && isSubtitle(name)) || (Boolean(fromUrl) && isSubtitle(fromUrl));
  }

  const DEFAULT_MAGNET_PRIORITY_RULES = [
    { type: "subtitle" },
    { type: "hd" },
    { type: "size_desc" },
  ];

  const MAGNET_PRIORITY_RULE_OPTIONS = [
    ["keyword", "含关键词（不区分大小写）"],
    ["exclude_keyword", "避开关键词（不区分大小写）"],
    ["subtitle", "含中文字幕"],
    ["uncensored", "无码 / 破解"],
    ["hd", "高清（1080P / 4K / 8K）"],
    ["vr", "VR / 8KVR"],
    ["size_desc", "文件体积较大优先"],
    ["size_asc", "文件体积较小优先"],
    ["date_desc", "发布日期较新优先"],
    ["sources_desc", "多站命中数优先"],
    ["native_first", "JavDB 原生链接优先"],
  ];

  function normalizeMagnetPriorityRules(raw, fallback = DEFAULT_MAGNET_PRIORITY_RULES) {
    if (!Array.isArray(raw)) {
      return Array.isArray(fallback) ? fallback.map((r) => ({ ...r })) : [];
    }
    const out = [];
    const seenNonKw = new Set();
    const allowedNonKw = new Set(["subtitle", "uncensored", "hd", "vr", "size_desc", "size_asc", "date_desc", "sources_desc", "native_first"]);
    for (const item of raw) {
      if (out.length >= 12) break;
      if (!item || typeof item !== "object") continue;
      const type = String(item.type || "").trim().toLowerCase();
      const value = String(item.value || "").trim();
      if (type === "keyword" || type === "exclude_keyword") {
        if (!value) continue;
        out.push({ type, value: value.slice(0, 80) });
      } else if (allowedNonKw.has(type) && !seenNonKw.has(type)) {
        seenNonKw.add(type);
        out.push({ type });
      }
    }
    return out;
  }

  function getEffectiveMagnetPriorityRules() {
    if (Array.isArray(serverRuntimeMeta.magnetPriorityRules)) {
      return serverRuntimeMeta.magnetPriorityRules;
    }
    return DEFAULT_MAGNET_PRIORITY_RULES;
  }

  function splitKeywordTokens(value) {
    return String(value || "")
      .split(/[,，|]+/)
      .map((s) => s.trim().toLowerCase())
      .filter(Boolean);
  }

  function normalizeMagnetCandidate(item, index) {
    const url = String(item?.url || item?.maglink || "").trim();
    const name = String(item?.name || item?.title || linkName(url) || "").trim();
    const files = String(item?.files || "").trim();
    const size = String(item?.size || "").trim();
    const sizeBytes = Number(item?.sizeBytes) > 0 ? Number(item.sizeBytes) : parseSizeBytes(size);
    const date = String(item?.date || "").trim();
    const dateMs = Number(item?.dateMs) > 0 ? Number(item.dateMs) : parseDateMs(date);
    const rawTags = Array.isArray(item?.tags) ? item.tags : [];
    const tags = detectMagnetTags(name, url, rawTags);
    const haystack = `${name} ${rawTags.join(" ")} ${tags.join(" ")} ${linkName(url)}`.toLowerCase();
    const hasNative = item?.hasNative !== undefined ? Boolean(item.hasNative) : true;
    const sourceCount = Number(item?.sourceCount) > 0 ? Number(item.sourceCount) : 1;
    const subtitleOnly = isSubtitleOnlyDownloadItem({ name, url, files });
    const hash = String(item?.hash || "").toLowerCase() || magnetHashOf(url);
    return {
      index,
      raw: item,
      url,
      hash,
      name: name || `链接 ${index + 1}`,
      size,
      sizeBytes,
      date,
      dateMs,
      files,
      tags,
      haystack,
      hasNative,
      sourceCount,
      subtitleOnly,
    };
  }

  function evalMagnetRuleScore(cand, rule) {
    const type = rule && rule.type;
    switch (type) {
      case "keyword": {
        const toks = splitKeywordTokens(rule.value);
        if (!toks.length) return { score: 0, label: "" };
        const hit = toks.find((t) => cand.haystack.includes(t));
        return hit ? { score: 1, label: `命中:${rule.value}` } : { score: 0, label: "" };
      }
      case "exclude_keyword": {
        const toks = splitKeywordTokens(rule.value);
        if (!toks.length) return { score: 0, label: "" };
        const hit = toks.find((t) => cand.haystack.includes(t));
        return hit ? { score: 0, label: "" } : { score: 1, label: "" };
      }
      case "subtitle":
        return cand.tags.includes("字幕") ? { score: 1, label: "字幕" } : { score: 0, label: "" };
      case "uncensored":
        return cand.tags.includes("无码") ? { score: 1, label: "无码" } : { score: 0, label: "" };
      case "hd":
        return cand.tags.includes("高清") ? { score: 1, label: "高清" } : { score: 0, label: "" };
      case "vr":
        return cand.tags.includes("VR") ? { score: 1, label: "VR" } : { score: 0, label: "" };
      case "size_desc":
        return { score: cand.sizeBytes || 0, label: "" };
      case "size_asc":
        return { score: cand.sizeBytes > 0 ? -cand.sizeBytes : Number.NEGATIVE_INFINITY, label: "" };
      case "date_desc":
        return { score: cand.dateMs || 0, label: "" };
      case "sources_desc":
        return { score: cand.sourceCount || 1, label: "" };
      case "native_first":
        return { score: cand.hasNative ? 1 : 0, label: "" };
      default:
        return { score: 0, label: "" };
    }
  }

  function rankMagnetCandidates(items, rules = null, minSizeMbOverride = null) {
    if (!Array.isArray(items) || !items.length) return [];
    const activeRules = Array.isArray(rules) ? rules : getEffectiveMagnetPriorityRules();
    const minMb = minSizeMbOverride !== null && minSizeMbOverride !== undefined
      ? Number(minSizeMbOverride)
      : Number(serverRuntimeMeta.minSizeMb || 0);
    const minSizeBytes = Number.isFinite(minMb) && minMb > 0 ? minMb * 1024 * 1024 : 0;

    const evaluated = items.map((item, idx) => {
      const cand = normalizeMagnetCandidate(item, idx);
      const tier = cand.subtitleOnly
        ? 0
        : (minSizeBytes > 0 && cand.sizeBytes > 0 && cand.sizeBytes < minSizeBytes ? 1 : 2);
      const scores = [];
      const matchedLabels = [];
      for (const rule of activeRules) {
        const ev = evalMagnetRuleScore(cand, rule);
        scores.push(ev.score);
        if (ev.label) matchedLabels.push(ev.label);
      }
      return { cand, tier, scores, matchedLabels };
    });

    evaluated.sort((a, b) => {
      if (b.tier !== a.tier) return b.tier - a.tier;
      for (let i = 0; i < activeRules.length; i += 1) {
        const sa = a.scores[i];
        const sb = b.scores[i];
        if (sb !== sa) return sb > sa ? 1 : -1;
      }
      return a.cand.index - b.cand.index;
    });

    return evaluated.map((entry) => {
      const reasons = [...entry.matchedLabels];
      if (entry.cand.size) reasons.push(entry.cand.size);
      return {
        ...entry.cand,
        tier: entry.tier,
        matchSummary: reasons.join(" · "),
      };
    });
  }

  function chooseBestMagnetCandidate(items, rules = null) {
    const ranked = rankMagnetCandidates(items, rules);
    if (!ranked.length) return null;
    return ranked[0];
  }

  function chooseDefaultDownloadIndex(items, rules = null) {
    const best = chooseBestMagnetCandidate(items, rules);
    return best ? best.index : -1;
  }

  // Scheme A smart decision for cold list-card pushes:
  // - If native JavDB already hits boolean/keyword Rule #1 (e.g. LTX / subtitle) with a valid-sized video -> 0ms extra wait.
  // - If native missed Rule #1 or has no valid-sized video -> wait up to 2.5s total for 4-site aggregated pool.
  // - If Rule #1 is comparative (size/date/sources/exclude) -> wait up to 1.2s total from click.
  function assessNativeHitTopRule(nativeMags, rules = null) {
    const activeRules = Array.isArray(rules) ? rules : getEffectiveMagnetPriorityRules();
    const best = chooseBestMagnetCandidate(nativeMags, activeRules);
    if (!best || !best.url || best.tier < 2) {
      return { best, hitTopRule: false, waitBudgetMs: 2500, reason: "no_valid_native" };
    }
    if (!activeRules.length) {
      return { best, hitTopRule: true, waitBudgetMs: 0, reason: "no_rules" };
    }
    const topRule = activeRules[0];
    const matchTypes = new Set(["keyword", "subtitle", "uncensored", "hd", "vr", "native_first"]);
    if (matchTypes.has(topRule.type)) {
      const ev = evalMagnetRuleScore(best, topRule);
      if (ev.score > 0) {
        return { best, hitTopRule: true, waitBudgetMs: 0, reason: "hit_top_rule" };
      }
      return { best, hitTopRule: false, waitBudgetMs: 2500, reason: "missed_top_rule" };
    }
    return { best, hitTopRule: false, waitBudgetMs: 1200, reason: "comparative_top_rule" };
  }

  function base32ToHex(b32) {
    const alphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZ234567";
    const clean = String(b32 || "").toUpperCase().replace(/=+$/g, "").trim();
    if (!clean) return "";
    let bits = 0;
    let value = 0;
    let out = "";
    for (let i = 0; i < clean.length; i += 1) {
      const idx = alphabet.indexOf(clean[i]);
      if (idx < 0) return "";
      value = (value << 5) | idx;
      bits += 5;
      while (bits >= 4) {
        bits -= 4;
        out += ((value >> bits) & 0xf).toString(16);
      }
    }
    return out.length >= 40 ? out.slice(0, 40) : out;
  }

  function magnetHashOf(url) {
    const text = String(url || "").trim();
    if (!text) return "";
    const btih = text.match(/xt=urn:btih:([A-Za-z0-9]+)/i);
    if (btih) {
      const raw = btih[1];
      if (/^[0-9a-f]{40}$/i.test(raw)) return raw.toLowerCase();
      if (/^[A-Z2-7]{32}$/i.test(raw)) {
        const hex = base32ToHex(raw);
        if (hex.length === 40) return hex;
      }
      return raw.toLowerCase();
    }
    const ed2k = text.match(/^ed2k:\/\/\|file\|[^|]+\|\d+\|([0-9a-f]{32})\|/i);
    if (ed2k) return `ed2k:${ed2k[1].toLowerCase()}`;
    return "";
  }

  function parseSizeBytes(text) {
    const raw = String(text || "").replace(/,/g, "").trim();
    if (!raw) return 0;
    const match = raw.match(/(\d+(?:\.\d+)?)\s*(TB|TiB|GB|GiB|MB|MiB|KB|KiB|B)\b/i);
    if (!match) return 0;
    const val = parseFloat(match[1]);
    if (!Number.isFinite(val) || val <= 0) return 0;
    const unit = match[2].toUpperCase();
    if (unit === "TB" || unit === "TIB") return Math.round(val * 1024 ** 4);
    if (unit === "GB" || unit === "GIB") return Math.round(val * 1024 ** 3);
    if (unit === "MB" || unit === "MIB") return Math.round(val * 1024 ** 2);
    if (unit === "KB" || unit === "KIB") return Math.round(val * 1024);
    return Math.round(val);
  }

  function parseDateMs(text) {
    const raw = String(text || "").trim();
    if (!raw) return 0;
    const m = raw.match(/(\d{4})[-/.](\d{1,2})[-/.](\d{1,2})/);
    if (m) {
      const ts = Date.UTC(Number(m[1]), Number(m[2]) - 1, Number(m[3]));
      return Number.isFinite(ts) ? ts : 0;
    }
    const parsed = Date.parse(raw);
    return Number.isFinite(parsed) ? parsed : 0;
  }

  function detectMagnetTags(title, url = "", existingTags = []) {
    const tags = [];
    const seen = new Set();
    const push = (label) => {
      const k = String(label || "").trim();
      if (!k) return;
      const lower = k.toLowerCase();
      if (seen.has(lower)) return;
      seen.add(lower);
      tags.push(k);
    };
    const isEd2k = /^ed2k:\/\//i.test(String(url || ""));
    if (isEd2k) push("ED2K");
    for (const t of Array.isArray(existingTags) ? existingTags : []) push(t);
    const s = String(title || "");
    if (/(?:^|[^a-z0-9])(?:c|ch|chs|cht|sub|uc|zh)(?:$|[^a-z0-9])|[-_]c(?:\.|\[|\s|$)|中字|字幕|中文/i.test(s)) push("字幕");
    if (/uncensored|无码|無碼|破解|流出|leak|[-_]u(?:c)?(?:\.|\[|\s|$)/i.test(s)) push("无码");
    if (/\b(?:4k|8k|2160p|1080p|fhd|uhd|hd)\b|高清/i.test(s)) push("高清");
    if (/(?:^|[^a-z0-9])ltx(?:$|[^a-z0-9])/i.test(s)) push("LTX");
    if (/(?:^|[^a-z0-9])(?:vr|8kvr|4kvr|sbs)(?:$|[^a-z0-9])/i.test(s)) push("VR");
    return tags;
  }

  function mergeAggregatedMagnets(nativeMagnets = [], remoteItems = []) {
    const byKey = new Map();
    const order = [];
    const ensure = (key, initial) => {
      if (!byKey.has(key)) {
        byKey.set(key, initial);
        order.push(key);
      }
      return byKey.get(key);
    };
    const addSource = (entry, src) => {
      if (!src || !src.key) return;
      if (!entry.sourceKeys.includes(src.key)) {
        entry.sourceKeys.push(src.key);
        entry.sources.push({ key: src.key, label: src.label || src.key, src: src.src || "" });
        entry.sourceCount = entry.sources.length;
      }
    };

    for (const m of Array.isArray(nativeMagnets) ? nativeMagnets : []) {
      const url = String(m?.url || "").trim();
      if (!url) continue;
      const hash = magnetHashOf(url);
      const key = hash || `url:${url.toLowerCase()}`;
      const sizeBytes = parseSizeBytes(m.size || "");
      const dateMs = parseDateMs(m.date || "");
      const isEd2k = m.type === "ed2k" || /^ed2k:\/\//i.test(url);
      const tags = detectMagnetTags(m.name || "", url, m.tags || []);
      const entry = ensure(key, {
        hash,
        title: String(m.name || linkName(url) || "磁力资源"),
        maglink: url,
        size: String(m.size || ""),
        sizeBytes,
        date: String(m.date || ""),
        dateMs,
        files: String(m.files || ""),
        isEd2k,
        isLtx: tags.includes("LTX"),
        tags,
        hasNative: true,
        sources: [],
        sourceKeys: [],
        sourceCount: 0,
      });
      entry.hasNative = true;
      addSource(entry, { key: "javdb", label: "JavDB" });
    }

    for (const r of Array.isArray(remoteItems) ? remoteItems : []) {
      const url = String(r?.maglink || r?.url || "").trim();
      if (!url) continue;
      const hash = String(r.hash || "").toLowerCase() || magnetHashOf(url);
      const key = hash || `url:${url.toLowerCase()}`;
      const sizeBytes = Number(r.sizeBytes) > 0 ? Number(r.sizeBytes) : parseSizeBytes(r.size || "");
      const dateMs = Number(r.dateMs) > 0 ? Number(r.dateMs) : parseDateMs(r.date || "");
      const isEd2k = Boolean(r.isEd2k) || /^ed2k:\/\//i.test(url);
      const tags = detectMagnetTags(r.title || "", url, r.isLtx ? ["LTX"] : []);
      const existing = byKey.get(key);
      if (!existing) {
        const entry = ensure(key, {
          hash,
          title: String(r.title || linkName(url) || "磁力资源"),
          maglink: url,
          size: String(r.size || ""),
          sizeBytes,
          date: String(r.date || ""),
          dateMs,
          files: String(r.files || ""),
          isEd2k,
          isLtx: Boolean(r.isLtx) || tags.includes("LTX"),
          tags,
          hasNative: false,
          sources: [],
          sourceKeys: [],
          sourceCount: 0,
        });
        for (const s of Array.isArray(r.sources) ? r.sources : []) addSource(entry, s);
      } else {
        if (sizeBytes > existing.sizeBytes) {
          existing.sizeBytes = sizeBytes;
          if (r.size) existing.size = String(r.size);
        } else if (!existing.size && r.size) {
          existing.size = String(r.size);
        }
        if (dateMs > existing.dateMs) {
          existing.dateMs = dateMs;
          if (r.date) existing.date = String(r.date);
        } else if (!existing.date && r.date) {
          existing.date = String(r.date);
        }
        if (!existing.files && r.files) existing.files = String(r.files);
        if (r.isLtx) existing.isLtx = true;
        existing.tags = detectMagnetTags(`${existing.title} ${r.title || ""}`, existing.maglink, existing.tags);
        for (const s of Array.isArray(r.sources) ? r.sources : []) addSource(existing, s);
      }
    }

    return order.map((k) => byKey.get(k));
  }

  function extractTranslatableTitle(rawText, code = "") {
    let text = String(rawText || "").replace(/\s+/g, " ").trim();
    if (!text) return "";
    const normCode = String(code || "").trim();
    if (normCode) {
      const escaped = normCode.replace(/[.*+?^${}()|[\]\\]/g, "\\$&").replace(/[-_\s]+/g, "[-_\\s]*");
      text = text.replace(new RegExp(`^[\\[【(（\\s]*${escaped}[\\]】)）\\s:：·—-]*`, "i"), "").trim();
    }
    if (!text) return "";
    // Skip strings that are purely numbers/punctuation or identical to the code
    if (!/[\p{L}\u3040-\u30ff\u3400-\u9fff]/u.test(text)) return "";
    return text;
  }

  const RELEASE_SORT_ENTRY_PATHS = new Set(["", "/", "/censored", "/uncensored", "/western", "/fc2", "/anime"]);

  function buildReleaseSortUrl(rawHref, baseOrigin = "https://javdb.com") {
    const clean = String(rawHref || "").trim();
    if (!clean || clean.startsWith("#") || /^javascript:/i.test(clean)) return "";
    let parsed;
    let baseParsed;
    try {
      baseParsed = new URL(baseOrigin);
      parsed = new URL(clean, baseOrigin);
    } catch (_) {
      return "";
    }
    if (parsed.origin !== baseParsed.origin) return "";
    if (parsed.search && parsed.search !== "?") return "";
    const normPath = parsed.pathname.replace(/\/+$/, "") || "/";
    if (!RELEASE_SORT_ENTRY_PATHS.has(normPath)) return "";
    parsed.search = "?vft=1&vst=1";
    return parsed.toString();
  }

  function computeAgeAtDate(birthdayStr, refDateStr = "") {
    const bm = String(birthdayStr || "").match(/(\d{4})[-/.年](\d{1,2})[-/.月](\d{1,2})/);
    if (!bm) return 0;
    const by = Number(bm[1]);
    const bmo = Number(bm[2]);
    const bd = Number(bm[3]);
    if (!Number.isFinite(by) || by < 1950 || bmo < 1 || bmo > 12 || bd < 1 || bd > 31) return 0;
    let ry; let rmo; let rd;
    const rm = String(refDateStr || "").match(/(\d{4})[-/.年](\d{1,2})[-/.月](\d{1,2})/);
    if (rm) {
      ry = Number(rm[1]);
      rmo = Number(rm[2]);
      rd = Number(rm[3]);
    } else {
      const now = new Date();
      ry = now.getFullYear();
      rmo = now.getMonth() + 1;
      rd = now.getDate();
    }
    let age = ry - by;
    if (rmo < bmo || (rmo === bmo && rd < bd)) age -= 1;
    if (age < 14 || age > 99) return 0;
    return age;
  }

  function inferSubtitleLangTag(languages = [], name = "") {
    const joined = `${Array.isArray(languages) ? languages.join(" ") : ""} ${name || ""}`.toLowerCase();
    if (/繁体|繁體|zh-tw|cht|繁中/.test(joined)) return "zh-tw";
    if (/简体|簡體|zh-cn|chs|简中|中文|中字|双语/.test(joined)) return "zh";
    if (/英|en\b|english/.test(joined)) return "en";
    if (/日|ja\b|jp|原版/.test(joined)) return "ja";
    return "zh";
  }

  function escapeHtml(value) {
    return String(value ?? "")
      .replace(/&/g, "&amp;")
      .replace(/</g, "&lt;")
      .replace(/>/g, "&gt;")
      .replace(/"/g, "&quot;")
      .replace(/'/g, "&#39;");
  }
  // ==== DBEMBY_PURE_LOGIC_END ====

  // ---------------------------------------------------------------------------
  // Local browser preferences & dbemby-115 client (server settings live in /admin)
  // ---------------------------------------------------------------------------
  const DEFAULT_CONFIG = {
    serverUrl: "http://192.168.1.164:11513",
    token: "",
    playerScheme: "mpv",
    vrPlayerScheme: "",
    playerMultiWindow: true,
    playMissingBehavior: "manual",
    embyAutoPlay: "",
    trailerPrefetch: true,
    translateMode: "",
    magnetAutoSearch: "",
    listLayoutEnabled: true,
    listCardColumns: 4,
    listPageWidth: 94,
    listTitleLines: 3,
    listCoverMode: "landscape",
    listHideScore: true,
    listHideInLibrary: false,
    listHideBlockedActors: true,
    listOpenNewTab: true,
    listReleaseSort: true,
    listCoverHoverPreview: true,
    listImmersiveMode: false,
    listDockCollapsed: false,
    listTagsCollapsed: false,
    listActorFilterOpen: false,
  };

  const serverRuntimeMeta = {
    root: "nsfw/dbemby",
    minSizeMb: 1024,
    adminPlayerScheme: "mpv",
    adminVrPlayerScheme: "",
    playerMultiWindow: true,
    magnetAutoSearch: true,
    magnetPriorityRules: typeof GM_getValue === "function"
      ? normalizeMagnetPriorityRules(GM_getValue("dbemby_server_magnet_prio_rules", null), DEFAULT_MAGNET_PRIORITY_RULES)
      : DEFAULT_MAGNET_PRIORITY_RULES.map((r) => ({ ...r })),
    translateMode: "click",
    translateProvider: "google",
    translateTargetLang: "zh-CN",
    embyEnabled: typeof GM_getValue === "function" ? Boolean(GM_getValue("dbemby_server_emby_enabled", false)) : false,
    embyPublicUrl: "",
    embyAutoPlay: typeof GM_getValue === "function" ? Boolean(GM_getValue("dbemby_server_emby_auto_play", false)) : false,
    loaded: false,
    at: 0,
  };

  function normalizeServerUrl(value) {
    const clean = String(value || "").trim().replace(/\/+$/, "");
    if (!clean) return "";
    return clean.replace(/\/mcp-server$/i, "");
  }

  function normalizePlayerScheme(value) {
    const v = String(value || "").trim().toLowerCase();
    return ["potplayer", "mpv", "mpv-handler", "vlc", "copy"].includes(v) ? v : DEFAULT_CONFIG.playerScheme;
  }

  function normalizeVrPlayerScheme(value) {
    const v = String(value || "").trim().toLowerCase();
    if (!v || v === "same" || v === "default") return "";
    return ["potplayer", "mpv", "mpv-handler", "vlc", "copy"].includes(v) ? v : "";
  }

  function normalizePlayMissingBehavior(value) {
    const v = String(value || "").trim().toLowerCase();
    return v === "auto" ? "auto" : "manual";
  }

  function normalizeTranslateModePref(value) {
    const v = String(value || "").trim().toLowerCase();
    return ["auto", "click", "off"].includes(v) ? v : "";
  }

  function normalizeMagnetAutoPref(value) {
    const v = String(value || "").trim().toLowerCase();
    return ["on", "off"].includes(v) ? v : "";
  }

  function normalizeEmbyAutoPlayPref(value) {
    const v = String(value || "").trim().toLowerCase();
    return ["on", "off"].includes(v) ? v : "";
  }

  function clampListCardColumns(value) {
    const n = parseInt(value, 10);
    if (!Number.isFinite(n)) return DEFAULT_CONFIG.listCardColumns;
    return Math.min(8, Math.max(2, n));
  }

  function clampListPageWidth(value) {
    const n = parseInt(value, 10);
    if (!Number.isFinite(n)) return DEFAULT_CONFIG.listPageWidth;
    return Math.min(100, Math.max(60, n));
  }

  function normalizeListTitleLines(value) {
    const n = parseInt(value, 10);
    if (n === 0 || n === 2 || n === 3 || n === 4) return n;
    return DEFAULT_CONFIG.listTitleLines;
  }

  function normalizeListCoverMode(value) {
    return String(value || "").trim().toLowerCase() === "portrait" ? "portrait" : "landscape";
  }

  function effectiveTranslateMode(cfg = null) {
    const c = cfg || getConfig();
    if (c.translateMode) return c.translateMode;
    return serverRuntimeMeta.translateMode || "click";
  }

  function effectiveMagnetAutoSearch(cfg = null) {
    const c = cfg || getConfig();
    if (c.magnetAutoSearch === "on") return true;
    if (c.magnetAutoSearch === "off") return false;
    return Boolean(serverRuntimeMeta.magnetAutoSearch);
  }

  function effectiveEmbyAutoPlay(cfg = null) {
    const c = cfg || getConfig();
    if (c.embyAutoPlay === "on") return true;
    if (c.embyAutoPlay === "off") return false;
    return Boolean(serverRuntimeMeta.embyAutoPlay);
  }

  let cachedConfigSnapshot = null;
  let cachedConfigMetaAt = -1;
  let configListenerBound = false;

  function invalidateConfigCache() {
    cachedConfigSnapshot = null;
    cachedConfigMetaAt = -1;
  }

  function bindConfigChangeListener() {
    if (configListenerBound) return;
    configListenerBound = true;
    if (typeof GM_addValueChangeListener === "function") {
      try {
        GM_addValueChangeListener("dbemby_cfg_rev", () => {
          invalidateConfigCache();
        });
      } catch (_) {}
    }
  }

  function getConfig() {
    bindConfigChangeListener();
    if (cachedConfigSnapshot && cachedConfigMetaAt === serverRuntimeMeta.at) {
      return cachedConfigSnapshot;
    }
    let serverUrl = normalizeServerUrl(GM_getValue("dbemby_server_url", ""));
    if (!serverUrl) {
      // Seamless automatic migration from earlier v0.x keys so users never have to re-enter settings.
      const legacyPlay = normalizeServerUrl(GM_getValue("dbemby_play_service_url", ""));
      const legacyMcp = normalizeServerUrl(GM_getValue("dbemby_mcp_url", ""));
      serverUrl = legacyPlay || legacyMcp || DEFAULT_CONFIG.serverUrl;
    }
    const rawMultiWin = GM_getValue("dbemby_player_multi_window", null);
    const playerMultiWindow = rawMultiWin === null || rawMultiWin === undefined
      ? serverRuntimeMeta.playerMultiWindow !== false
      : Boolean(rawMultiWin);
    cachedConfigSnapshot = {
      serverUrl,
      token: String(GM_getValue("dbemby_mcp_token", DEFAULT_CONFIG.token) || "").trim(),
      playerScheme: normalizePlayerScheme(GM_getValue("dbemby_player_scheme", DEFAULT_CONFIG.playerScheme)),
      vrPlayerScheme: normalizeVrPlayerScheme(GM_getValue("dbemby_vr_player_scheme", DEFAULT_CONFIG.vrPlayerScheme)),
      playerMultiWindow,
      playMissingBehavior: normalizePlayMissingBehavior(GM_getValue("dbemby_play_missing_behavior", DEFAULT_CONFIG.playMissingBehavior)),
      embyAutoPlay: normalizeEmbyAutoPlayPref(GM_getValue("dbemby_emby_auto_play", DEFAULT_CONFIG.embyAutoPlay)),
      trailerPrefetch: GM_getValue("dbemby_trailer_prefetch", DEFAULT_CONFIG.trailerPrefetch) !== false,
      translateMode: normalizeTranslateModePref(GM_getValue("dbemby_translate_mode", DEFAULT_CONFIG.translateMode)),
      magnetAutoSearch: normalizeMagnetAutoPref(GM_getValue("dbemby_magnet_auto_search", DEFAULT_CONFIG.magnetAutoSearch)),
      listLayoutEnabled: GM_getValue("dbemby_list_layout_enabled", DEFAULT_CONFIG.listLayoutEnabled) !== false,
      listCardColumns: clampListCardColumns(GM_getValue("dbemby_list_card_columns", DEFAULT_CONFIG.listCardColumns)),
      listPageWidth: clampListPageWidth(GM_getValue("dbemby_list_page_width", DEFAULT_CONFIG.listPageWidth)),
      listTitleLines: normalizeListTitleLines(GM_getValue("dbemby_list_title_lines", DEFAULT_CONFIG.listTitleLines)),
      listCoverMode: normalizeListCoverMode(GM_getValue("dbemby_list_cover_mode", DEFAULT_CONFIG.listCoverMode)),
      listHideScore: GM_getValue("dbemby_list_hide_score", DEFAULT_CONFIG.listHideScore) !== false,
      listHideInLibrary: Boolean(GM_getValue("dbemby_list_hide_in_library", DEFAULT_CONFIG.listHideInLibrary)),
      listHideBlockedActors: GM_getValue("dbemby_list_hide_blocked_actors", DEFAULT_CONFIG.listHideBlockedActors) !== false,
      listOpenNewTab: GM_getValue("dbemby_list_open_new_tab", DEFAULT_CONFIG.listOpenNewTab) !== false,
      listReleaseSort: GM_getValue("dbemby_list_release_sort", DEFAULT_CONFIG.listReleaseSort) !== false,
      listCoverHoverPreview: GM_getValue("dbemby_list_cover_hover_preview", DEFAULT_CONFIG.listCoverHoverPreview) !== false,
      listImmersiveMode: Boolean(GM_getValue("dbemby_list_immersive_mode", DEFAULT_CONFIG.listImmersiveMode)),
      listDockCollapsed: Boolean(GM_getValue("dbemby_list_dock_collapsed", DEFAULT_CONFIG.listDockCollapsed)),
      listTagsCollapsed: Boolean(GM_getValue("dbemby_list_tags_collapsed", DEFAULT_CONFIG.listTagsCollapsed)),
      listActorFilterOpen: Boolean(GM_getValue("dbemby_list_actor_filter_open", DEFAULT_CONFIG.listActorFilterOpen)),
    };
    cachedConfigMetaAt = serverRuntimeMeta.at;
    return cachedConfigSnapshot;
  }

  function saveConfig(config) {
    if (config.serverUrl !== undefined) {
      const clean = normalizeServerUrl(config.serverUrl);
      GM_setValue("dbemby_server_url", clean);
      GM_setValue("dbemby_play_service_url", clean);
    }
    if (config.token !== undefined) {
      GM_setValue("dbemby_mcp_token", String(config.token || "").trim());
    }
    if (config.playerScheme !== undefined) {
      GM_setValue("dbemby_player_scheme", normalizePlayerScheme(config.playerScheme));
    }
    if (config.vrPlayerScheme !== undefined) {
      GM_setValue("dbemby_vr_player_scheme", normalizeVrPlayerScheme(config.vrPlayerScheme));
    }
    if (config.playerMultiWindow !== undefined) {
      GM_setValue("dbemby_player_multi_window", Boolean(config.playerMultiWindow));
    }
    if (config.playMissingBehavior !== undefined) {
      GM_setValue("dbemby_play_missing_behavior", normalizePlayMissingBehavior(config.playMissingBehavior));
    }
    if (config.embyAutoPlay !== undefined) {
      GM_setValue("dbemby_emby_auto_play", normalizeEmbyAutoPlayPref(config.embyAutoPlay));
    }
    if (config.trailerPrefetch !== undefined) {
      GM_setValue("dbemby_trailer_prefetch", Boolean(config.trailerPrefetch));
    }
    if (config.translateMode !== undefined) {
      GM_setValue("dbemby_translate_mode", normalizeTranslateModePref(config.translateMode));
    }
    if (config.magnetAutoSearch !== undefined) {
      GM_setValue("dbemby_magnet_auto_search", normalizeMagnetAutoPref(config.magnetAutoSearch));
    }
    if (config.listLayoutEnabled !== undefined) {
      GM_setValue("dbemby_list_layout_enabled", Boolean(config.listLayoutEnabled));
    }
    if (config.listCardColumns !== undefined) {
      GM_setValue("dbemby_list_card_columns", clampListCardColumns(config.listCardColumns));
    }
    if (config.listPageWidth !== undefined) {
      GM_setValue("dbemby_list_page_width", clampListPageWidth(config.listPageWidth));
    }
    if (config.listTitleLines !== undefined) {
      GM_setValue("dbemby_list_title_lines", normalizeListTitleLines(config.listTitleLines));
    }
    if (config.listCoverMode !== undefined) {
      GM_setValue("dbemby_list_cover_mode", normalizeListCoverMode(config.listCoverMode));
    }
    if (config.listHideScore !== undefined) {
      GM_setValue("dbemby_list_hide_score", Boolean(config.listHideScore));
    }
    if (config.listHideInLibrary !== undefined) {
      GM_setValue("dbemby_list_hide_in_library", Boolean(config.listHideInLibrary));
    }
    if (config.listHideBlockedActors !== undefined) {
      GM_setValue("dbemby_list_hide_blocked_actors", Boolean(config.listHideBlockedActors));
    }
    if (config.listOpenNewTab !== undefined) {
      GM_setValue("dbemby_list_open_new_tab", Boolean(config.listOpenNewTab));
    }
    if (config.listReleaseSort !== undefined) {
      GM_setValue("dbemby_list_release_sort", Boolean(config.listReleaseSort));
    }
    if (config.listCoverHoverPreview !== undefined) {
      GM_setValue("dbemby_list_cover_hover_preview", Boolean(config.listCoverHoverPreview));
    }
    if (config.listImmersiveMode !== undefined) {
      GM_setValue("dbemby_list_immersive_mode", Boolean(config.listImmersiveMode));
    }
    if (config.listDockCollapsed !== undefined) {
      GM_setValue("dbemby_list_dock_collapsed", Boolean(config.listDockCollapsed));
    }
    if (config.listTagsCollapsed !== undefined) {
      GM_setValue("dbemby_list_tags_collapsed", Boolean(config.listTagsCollapsed));
    }
    if (config.listActorFilterOpen !== undefined) {
      GM_setValue("dbemby_list_actor_filter_open", Boolean(config.listActorFilterOpen));
    }
    if (config.serverUrl !== undefined || config.token !== undefined) {
      serverRuntimeMeta.loaded = false;
      serverRuntimeMeta.at = 0;
    }
    invalidateConfigCache();
    try {
      GM_setValue("dbemby_cfg_rev", Date.now());
    } catch (_) {}
  }

  function gmRequest(options) {
    return new Promise((resolve, reject) => {
      const { onHandle, ...rest } = options || {};
      const details = { method: "GET", timeout: 30000, ...rest };
      details.onload = (response) => resolve(response);
      details.onerror = () => reject(new Error("请求失败，请检查网络或 @connect 权限"));
      details.ontimeout = () => reject(new Error("请求超时"));
      details.onabort = () => reject(new Error("请求已取消"));
      try {
        const handle = GM_xmlhttpRequest(details);
        if (typeof onHandle === "function") onHandle(handle);
      } catch (error) {
        reject(error);
      }
    });
  }

  // ---------------------------------------------------------------------------
  // LE 302 fast-playback index & server client
  // ---------------------------------------------------------------------------
  const PLAYER_SCHEME_LABELS = {
    potplayer: "PotPlayer",
    mpv: "MPV",
    "mpv-handler": "MPV",
    vlc: "VLC",
    copy: "复制 302 短链",
  };
  const VR_MEDIA_RE = /(?:^|[^A-Z0-9])(?:(?:[0-9]*[A-Z]{1,6}VR|VR[A-Z]{1,6}|VR)[-_\s]*\d{2,6}|(?:VR[_\s-]?(?:8K|4K|2K|HQ|180|360)|(?:8K|4K|2K|HQ)[_\s-]*VR|180[_\s-]*SBS|SBS[_\s-]*180|360[_\s-]*SBS)|VR(?=\.[A-Za-z0-9]{2,4}$|$))(?![A-Z0-9])/i;

  function isVrMedia(code, record = null, fileName = "") {
    if (record && typeof record === "object") {
      if (record.isVr === true || record.isVR === true) return true;
      if (Array.isArray(record.items) && record.items.length) {
        for (const it of record.items) {
          if (it && (it.isVr === true || it.isVR === true)) return true;
          if (it && it.fileName && VR_MEDIA_RE.test(String(it.fileName))) return true;
        }
      }
    }
    if (fileName && VR_MEDIA_RE.test(String(fileName))) return true;
    if (code && VR_MEDIA_RE.test(String(code))) return true;
    return false;
  }

  function resolvePlayerScheme(code, record = null, fileName = "", cfg = null) {
    const c = cfg || getConfig();
    if (isVrMedia(code, record, fileName)) {
      const localVr = normalizeVrPlayerScheme(c.vrPlayerScheme);
      if (localVr) return localVr;
      const serverVr = normalizeVrPlayerScheme(serverRuntimeMeta.adminVrPlayerScheme);
      if (serverVr) return serverVr;
    }
    return normalizePlayerScheme(c.playerScheme);
  }

  function getPlayerLabelFor(code, record = null, fileName = "", cfg = null) {
    const scheme = resolvePlayerScheme(code, record, fileName, cfg);
    return PLAYER_SCHEME_LABELS[scheme] || "PotPlayer";
  }

  const PLAY_CACHE_TTL_MS = 2 * 60 * 1000;
  const playIndexCache = new Map();
  const playIndexListeners = new Set();

  function playCodeKey(code) {
    const norm = normalizeCodeInput(code);
    const match = norm.match(/^(.*?)(\d+)$/);
    return match ? `${match[1]}${Number(match[2])}` : norm;
  }

  function encodeUrlSafeBase64(text) {
    const bytes = new TextEncoder().encode(String(text || ""));
    let binary = "";
    for (let i = 0; i < bytes.length; i += 1) binary += String.fromCharCode(bytes[i]);
    return btoa(binary).replace(/\//g, "_").replace(/\+/g, "-").replace(/=+$/, "");
  }

  function buildPlayerLaunchUrl(shortUrl, scheme = "mpv", multiWindow = true) {
    const cleanUrl = String(shortUrl || "").trim();
    if (!cleanUrl) return "";
    const mode = normalizePlayerScheme(scheme);
    if (mode === "copy") return cleanUrl;
    const frag = `#dbemby_mode=${multiWindow ? "new" : "reuse"}`;
    const targetUrl = cleanUrl.includes("#") ? cleanUrl : `${cleanUrl}${frag}`;
    if (mode === "mpv-handler") {
      return `mpv-handler://play/${encodeUrlSafeBase64(targetUrl)}`;
    }
    if (mode === "mpv" || mode === "potplayer") {
      return `${mode}://${targetUrl}`;
    }
    return `${mode}://${cleanUrl}`;
  }

  function getCachedPlayRecord(code) {
    try {
      const key = playCodeKey(code);
      const entry = playIndexCache.get(key);
      if (!entry) return null;
      if (Date.now() - entry.at > PLAY_CACHE_TTL_MS) {
        playIndexCache.delete(key);
        return null;
      }
      return entry;
    } catch (_) {
      return null;
    }
  }

  function setPlayIndexCache(code, record) {
    try {
      const key = playCodeKey(code);
      const normalized = normalizeCodeInput(code);
      const found = Boolean(record && record.shortUrl && Array.isArray(record.items) && record.items.length);
      const entry = { found, record: found ? record : null, code: normalized, at: Date.now() };
      playIndexCache.set(key, entry);
      for (const listener of playIndexListeners) {
        try {
          listener(normalized, entry);
        } catch (_) {
          // ignore listener errors
        }
      }
    } catch (_) {
      // ignore invalid code
    }
  }

  function clearPlayIndexCache() {
    playIndexCache.clear();
  }

  async function dbembyServerJson(baseUrl, token, path, { method = "GET", body = null, timeout = 15000, onHandle = null } = {}) {
    const base = normalizeServerUrl(baseUrl);
    if (!base) throw new Error("尚未配置 dbemby-115 服务地址");
    const headers = { Accept: "application/json" };
    if (token) headers.Authorization = `Bearer ${String(token).trim()}`;
    if (body !== null) headers["Content-Type"] = "application/json";
    const response = await gmRequest({
      method,
      url: `${base}${path}`,
      headers,
      data: body !== null ? JSON.stringify(body) : undefined,
      timeout,
      onHandle,
    });
    let parsed = null;
    try {
      parsed = JSON.parse(response.responseText || "{}");
    } catch (_) {
      parsed = null;
    }
    if (response.status < 200 || response.status >= 300) {
      const msg = (parsed && (parsed.error || parsed.message)) || String(response.responseText || "").slice(0, 200);
      const err = new Error(msg || `dbemby-115 HTTP ${response.status}`);
      err.status = response.status;
      err.data = parsed;
      throw err;
    }
    if (!parsed || typeof parsed !== "object") {
      throw new Error("dbemby-115 返回了无效 JSON");
    }
    if (parsed.ok === false) {
      const err = new Error(parsed.error || "dbemby-115 操作失败");
      err.data = parsed;
      throw err;
    }
    return parsed;
  }

  function applyHealthMeta(data) {
    if (!data || typeof data !== "object") return;
    if (typeof data.root === "string" && data.root.trim()) {
      serverRuntimeMeta.root = data.root.trim().replace(/^\/+|\/+$/g, "");
    }
    if (Number.isFinite(Number(data.minSizeMb)) && Number(data.minSizeMb) >= 0) {
      serverRuntimeMeta.minSizeMb = Number(data.minSizeMb);
    }
    if (typeof data.adminPlayerScheme === "string" && data.adminPlayerScheme.trim()) {
      serverRuntimeMeta.adminPlayerScheme = normalizePlayerScheme(data.adminPlayerScheme);
    }
    if (typeof data.adminVrPlayerScheme === "string") {
      serverRuntimeMeta.adminVrPlayerScheme = normalizeVrPlayerScheme(data.adminVrPlayerScheme);
    }
    if (typeof data.playerMultiWindow === "boolean") {
      serverRuntimeMeta.playerMultiWindow = data.playerMultiWindow;
    }
    if (typeof data.magnetAutoSearch === "boolean") {
      serverRuntimeMeta.magnetAutoSearch = data.magnetAutoSearch;
    }
    if (Array.isArray(data.magnetPriorityRules)) {
      serverRuntimeMeta.magnetPriorityRules = normalizeMagnetPriorityRules(data.magnetPriorityRules, DEFAULT_MAGNET_PRIORITY_RULES);
      try { GM_setValue("dbemby_server_magnet_prio_rules", serverRuntimeMeta.magnetPriorityRules); } catch (_) {}
    }
    if (typeof data.translateMode === "string" && data.translateMode.trim()) {
      serverRuntimeMeta.translateMode = normalizeTranslateModePref(data.translateMode) || "click";
    }
    if (typeof data.translateProvider === "string" && data.translateProvider.trim()) {
      serverRuntimeMeta.translateProvider = data.translateProvider.trim().toLowerCase() === "openai" ? "openai" : "google";
    }
    if (typeof data.translateTargetLang === "string" && data.translateTargetLang.trim()) {
      serverRuntimeMeta.translateTargetLang = data.translateTargetLang.trim();
    }
    if (typeof data.embyEnabled === "boolean") {
      serverRuntimeMeta.embyEnabled = data.embyEnabled;
      try { GM_setValue("dbemby_server_emby_enabled", data.embyEnabled); } catch (_) {}
    }
    if (typeof data.embyPublicUrl === "string") {
      serverRuntimeMeta.embyPublicUrl = data.embyPublicUrl.trim();
    }
    if (typeof data.embyAutoPlay === "boolean") {
      serverRuntimeMeta.embyAutoPlay = data.embyAutoPlay;
      try { GM_setValue("dbemby_server_emby_auto_play", data.embyAutoPlay); } catch (_) {}
    }
    serverRuntimeMeta.loaded = true;
    serverRuntimeMeta.at = Date.now();
    if (typeof refreshTrackedEmbyButtonTitles === "function") {
      refreshTrackedEmbyButtonTitles();
    }
  }

  let serverMetaInFlight = null;

  async function refreshServerMeta(baseUrl = "", { force = false } = {}) {
    const base = normalizeServerUrl(baseUrl || getConfig().serverUrl);
    if (!base) return serverRuntimeMeta;
    if (!force && serverRuntimeMeta.loaded && Date.now() - serverRuntimeMeta.at < 60000) {
      return serverRuntimeMeta;
    }
    if (!force && serverMetaInFlight && serverMetaInFlight.base === base) {
      return serverMetaInFlight.promise;
    }
    const promise = (async () => {
      try {
        const data = await dbembyServerJson(base, "", "/health", { timeout: 4000 });
        applyHealthMeta(data);
        if (typeof onServerMetaRefreshed === "function") onServerMetaRefreshed();
      } catch (_) {
        // keep previous defaults silently
      }
      return serverRuntimeMeta;
    })().finally(() => {
      if (serverMetaInFlight && serverMetaInFlight.promise === promise) {
        serverMetaInFlight = null;
      }
    });
    serverMetaInFlight = { base, promise };
    return promise;
  }

  async function searchAggregatedMagnets(code, { refresh = false, engines = [] } = {}) {
    const base = normalizeServerUrl(getConfig().serverUrl);
    if (!base) throw new Error("尚未配置 dbemby-115 服务地址");
    const params = new URLSearchParams();
    params.set("code", String(code || "").trim());
    if (refresh) params.set("refresh", "1");
    if (Array.isArray(engines) && engines.length) params.set("engines", engines.join(","));
    return dbembyServerJson(base, "", `/api/magnets?${params.toString()}`, { timeout: 22000 });
  }

  async function requestTranslateSingle(text, { force = false, withWords = false } = {}) {
    const base = normalizeServerUrl(getConfig().serverUrl);
    if (!base) throw new Error("尚未配置 dbemby-115 服务地址");
    return dbembyServerJson(base, "", "/api/translate", {
      method: "POST",
      body: { text: String(text || ""), force: Boolean(force), withWords: Boolean(withWords) },
      timeout: 25000,
    });
  }

  async function requestTranslateBatch(texts) {
    const base = normalizeServerUrl(getConfig().serverUrl);
    if (!base) throw new Error("尚未配置 dbemby-115 服务地址");
    return dbembyServerJson(base, "", "/api/translate/batch", {
      method: "POST",
      body: { texts: Array.isArray(texts) ? texts : [] },
      timeout: 30000,
    });
  }

  const prewarmCooldownMap = new Map();
  const embyPrewarmCooldownMap = new Map();
  const embyStatusCache = new Map();
  const embyStatusListeners = new Set();
  const inFlightBatchLookupCodes = new Set();

  function getCachedEmbyStatus(code) {
    let key;
    try {
      key = playCodeKey(code);
    } catch (_) {
      return null;
    }
    const entry = embyStatusCache.get(key);
    if (!entry) return null;
    if (Date.now() - entry.at > 5 * 60 * 1000) {
      embyStatusCache.delete(key);
      return null;
    }
    return entry;
  }

  function setEmbyStatusCache(code, raw) {
    if (!code || !raw || typeof raw !== "object") return;
    let key;
    try {
      key = playCodeKey(code);
    } catch (_) {
      return;
    }
    const entry = {
      inEmby: Boolean(raw.inEmby),
      status: String(raw.status || ""),
      embyItemId: String(raw.embyItemId || ""),
      serverId: String(raw.serverId || ""),
      embyUrl: String(raw.embyUrl || ""),
      title: String(raw.title || ""),
      at: Date.now(),
    };
    embyStatusCache.set(key, entry);
    if (embyStatusCache.size > 600) {
      const oldest = embyStatusCache.keys().next().value;
      embyStatusCache.delete(oldest);
    }
    for (const listener of embyStatusListeners) {
      try { listener(code, entry); } catch (_) {}
    }
  }

  async function lookupPlayMedia(code, { prewarm = false, force = false, baseUrl = "" } = {}) {
    const serviceUrl = normalizeServerUrl(baseUrl || getConfig().serverUrl);
    if (!serviceUrl) return { found: false, record: null };
    const normalized = normalizeCodeInput(code);
    const cached = getCachedPlayRecord(normalized);
    if (!force && !prewarm && cached) {
      return cached;
    }
    if (prewarm && !force) {
      const lastWarm = prewarmCooldownMap.get(normalized) || 0;
      if (Date.now() - lastWarm < 45000 && cached) {
        return cached;
      }
      prewarmCooldownMap.set(normalized, Date.now());
      if (prewarmCooldownMap.size > 200) {
        const oldestKey = prewarmCooldownMap.keys().next().value;
        prewarmCooldownMap.delete(oldestKey);
      }
    }
    const qs = `?code=${encodeURIComponent(normalized)}${prewarm ? "&prewarm=1" : ""}`;
    const data = await dbembyServerJson(serviceUrl, "", `/api/lookup${qs}`, { timeout: 6000 });
    if (data && data.emby && typeof data.emby === "object") {
      setEmbyStatusCache(normalized, data.emby);
    }
    const record = data && data.found ? {
      code: data.code || normalized,
      count: data.count || (data.items ? data.items.length : 0),
      isMultiPart: Boolean(data.isMultiPart),
      shortUrl: data.shortUrl || "",
      m3uUrl: data.m3uUrl || "",
      items: Array.isArray(data.items) ? data.items : [],
    } : null;
    setPlayIndexCache(normalized, record);
    return { found: Boolean(record), record };
  }

  async function batchLookupPlayMedia(codes, { baseUrl = "" } = {}) {
    const serviceUrl = normalizeServerUrl(baseUrl || getConfig().serverUrl);
    if (!serviceUrl || !Array.isArray(codes) || !codes.length) return {};
    const uniqueCodes = [];
    const seen = new Set();
    for (const raw of codes) {
      try {
        const norm = normalizeCodeInput(raw);
        if (!seen.has(norm) && !inFlightBatchLookupCodes.has(norm)) {
          seen.add(norm);
          uniqueCodes.push(norm);
        }
      } catch (_) {
        // skip invalid
      }
    }
    if (!uniqueCodes.length) return {};
    const mergedFound = {};
    const CHUNK = 80;
    for (const c of uniqueCodes) inFlightBatchLookupCodes.add(c);
    try {
      for (let i = 0; i < uniqueCodes.length; i += CHUNK) {
        const slice = uniqueCodes.slice(i, i + CHUNK);
        const data = await dbembyServerJson(serviceUrl, "", "/api/lookup/batch", {
          method: "POST",
          body: { codes: slice },
          timeout: 8000,
        });
        const foundMap = (data && data.found && typeof data.found === "object") ? data.found : {};
        const embyMap = (data && data.emby && typeof data.emby === "object") ? data.emby : {};
        for (const code of slice) {
          const hit = foundMap[code] || null;
          if (hit) mergedFound[code] = hit;
          setPlayIndexCache(code, hit ? { code, ...hit } : null);
          if (embyMap[code]) {
            setEmbyStatusCache(code, embyMap[code]);
          } else {
            setEmbyStatusCache(code, { inEmby: false, status: "" });
          }
        }
      }
    } finally {
      for (const c of uniqueCodes) inFlightBatchLookupCodes.delete(c);
    }
    return mergedFound;
  }

  async function testServerConnection(baseUrl, token) {
    const started = Date.now();
    const base = normalizeServerUrl(baseUrl);
    if (!base) throw new Error("请先填写 dbemby-115 服务地址");
    const health = await dbembyServerJson(base, "", "/health", { timeout: 6000 });
    applyHealthMeta(health);
    let authOk = !health.authRequired;
    let authUser = "";
    if (token || !health.authRequired) {
      const authRes = await dbembyServerJson(base, token, "/api/auth/status", { timeout: 6000 });
      authOk = true;
      authUser = authRes?.auth?.userName || "";
    }
    return {
      ...health,
      authOk,
      authUser,
      elapsedMs: Date.now() - started,
    };
  }

  // ---------------------------------------------------------------------------
  // Trailer client (backed by dbemby-115 SQLite 3-stage DB + lightweight direct fallback)
  // ---------------------------------------------------------------------------
  const DIRECT_FANZA_GRAPHQL_URL = "https://api.video.dmm.co.jp/graphql";
  const TRAILER_CACHE_TTL_MS = 15 * 60 * 1000;
  const trailerCache = new Map();
  const trailerInFlight = new Map();

  function clearTrailerRuntimeCache() {
    trailerCache.clear();
    trailerInFlight.clear();
  }

  function splitCodeForDirectFallback(code) {
    const match = String(code || "").trim().match(/^([A-Za-z0-9]+?)[\s_-]+(\d+)$/);
    if (!match) return null;
    const numInt = parseInt(match[2], 10);
    if (!Number.isFinite(numInt)) return null;
    return { series: match[1].toLowerCase(), numInt };
  }

  async function resolveTrailerDirectFallback(normalized) {
    const parts = splitCodeForDirectFallback(normalized);
    if (!parts) throw new Error(`无法解析番号: ${normalized}`);
    const pad5 = String(parts.numInt).padStart(5, "0");
    const ids = [`${parts.series}${pad5}`, `1${parts.series}${pad5}`];
    const query = `query Fallback($id0: ID!, $id1: ID!) {
      c0: ppvContent(id: $id0) { id makerContentId contentType sample2DMovie { highestMovieUrl } sampleVRMovie { highestMovieUrl } }
      c1: ppvContent(id: $id1) { id makerContentId contentType sample2DMovie { highestMovieUrl } sampleVRMovie { highestMovieUrl } }
    }`;
    const response = await gmRequest({
      method: "POST",
      url: DIRECT_FANZA_GRAPHQL_URL,
      headers: { "Content-Type": "application/json", Accept: "application/json" },
      data: JSON.stringify({ query, variables: { id0: ids[0], id1: ids[1] } }),
      timeout: 12000,
    });
    if (response.status < 200 || response.status >= 300) {
      throw new Error(`FANZA 直连 HTTP ${response.status}`);
    }
    const payload = JSON.parse(response.responseText || "{}");
    const data = payload?.data || {};
    for (const key of ["c0", "c1"]) {
      const detail = data[key];
      if (!detail || !codesEquivalent(detail.makerContentId || "", normalized)) continue;
      for (const field of ["sampleVRMovie", "sample2DMovie"]) {
        const rawUrl = detail?.[field]?.highestMovieUrl;
        if (typeof rawUrl === "string" && rawUrl) {
          return {
            code: detail.makerContentId || normalized,
            contentId: detail.id || "",
            contentType: detail.contentType || "",
            field: `${field}.highestMovieUrl`,
            rawUrl,
            url: rawUrl,
            proxiedVideo: false,
            isVR: field === "sampleVRMovie" || String(detail.contentType || "").toUpperCase() === "VR",
          };
        }
      }
    }
    throw new Error(`没有找到 ${normalized} 的 FANZA 预告`);
  }

  async function resolveFanzaTrailer(code, options = {}) {
    const normalized = normalizeCodeInput(code);
    const cfg = getConfig();
    const serviceUrl = normalizeServerUrl(options.serverUrl !== undefined ? options.serverUrl : cfg.serverUrl);
    const cacheKey = `${normalized}|${serviceUrl}`;
    if (!options.force) {
      const cached = trailerCache.get(cacheKey);
      if (cached && Date.now() - cached.at < TRAILER_CACHE_TTL_MS) {
        return cached.value;
      }
      if (trailerInFlight.has(cacheKey)) {
        return trailerInFlight.get(cacheKey);
      }
    }

    const work = (async () => {
      if (serviceUrl) {
        try {
          const qs = `?code=${encodeURIComponent(normalized)}${options.force ? "&refresh=1" : ""}`;
          const data = await dbembyServerJson(serviceUrl, "", `/api/trailer${qs}`, { timeout: 15000 });
          const rawVideo = data.rawUrl || data.url || "";
          let playVideo = data.url || rawVideo;
          let proxied = Boolean(data.proxiedVideo);
          // Guard against Chrome HTTPS Mixed Content auto-upgrade breaking plain HTTP LAN video proxy on https://javdb.com
          if (
            proxied
            && typeof location !== "undefined"
            && location.protocol === "https:"
            && /^http:\/\/(?!(?:127\.0\.0\.1|localhost)(?::|\/|$))/i.test(playVideo)
            && /^https:\/\//i.test(rawVideo)
          ) {
            playVideo = rawVideo;
            proxied = false;
          }
          const result = {
            code: data.code || normalized,
            contentId: data.contentId || "",
            contentType: data.contentType || "",
            field: data.field || "",
            rawUrl: rawVideo,
            url: playVideo,
            proxiedVideo: proxied,
            isVR: Boolean(data.isVr),
            cacheHit: data.cacheHit || "",
          };
          if (!result.url) throw new Error(`没有找到 ${normalized} 的 FANZA 预告`);
          trailerCache.set(cacheKey, { value: result, at: Date.now() });
          return result;
        } catch (error) {
          // HTTP 404 means dbemby-115 already completed the full 3-stage search and confirmed no trailer exists.
          if (error && error.status === 404) {
            throw error;
          }
          // Network/5xx fallback: keep trailers working even if LE server is restarting.
        }
      }
      const fallback = await resolveTrailerDirectFallback(normalized);
      trailerCache.set(cacheKey, { value: fallback, at: Date.now() });
      return fallback;
    })();

    trailerInFlight.set(cacheKey, work);
    try {
      return await work;
    } finally {
      if (trailerInFlight.get(cacheKey) === work) trailerInFlight.delete(cacheKey);
    }
  }

  function scheduleTrailerPrefetch(code) {
    try {
      const cfg = getConfig();
      if (cfg.trailerPrefetch === false) return;
      const normalized = normalizeCodeInput(code);
      const cacheKey = `${normalized}|${normalizeServerUrl(cfg.serverUrl)}`;
      const cached = trailerCache.get(cacheKey);
      if (cached && Date.now() - cached.at < TRAILER_CACHE_TTL_MS) return;
      if (trailerInFlight.has(cacheKey)) return;
      resolveFanzaTrailer(normalized).catch(() => {});
    } catch (_) {
      // ignore prefetch errors
    }
  }

  // ---------------------------------------------------------------------------
  // UI base and players
  // ---------------------------------------------------------------------------
  const UI_ICONS = {
    play: '<svg viewBox="0 0 24 24" aria-hidden="true"><polygon points="6 4 20 12 6 20 6 4" fill="currentColor" stroke="none"/></svg>',
    playDirect: '<svg viewBox="0 0 24 24" aria-hidden="true"><rect x="2.5" y="4.5" width="19" height="13" rx="2.5"/><path d="M8 20.5h8"/><polygon points="10 8.2 15.8 11 10 13.8" fill="currentColor" stroke="none"/></svg>',
    pause: '<svg viewBox="0 0 24 24" aria-hidden="true"><rect x="6" y="4" width="4" height="16" rx="1" fill="currentColor" stroke="none"/><rect x="14" y="4" width="4" height="16" rx="1" fill="currentColor" stroke="none"/></svg>',
    reviews: '<svg viewBox="0 0 24 24" aria-hidden="true"><path d="M21 12a8 8 0 0 1-8 8H5l2.2-3.3A8 8 0 1 1 21 12Z"/><path d="M9 11h6"/><path d="M9 14.5h4"/></svg>',
    lists: '<svg viewBox="0 0 24 24" aria-hidden="true"><path d="M8 6h12"/><path d="M8 12h12"/><path d="M8 18h12"/><circle cx="4" cy="6" r="1" fill="currentColor" stroke="none"/><circle cx="4" cy="12" r="1" fill="currentColor" stroke="none"/><circle cx="4" cy="18" r="1" fill="currentColor" stroke="none"/></svg>',
    cloudPush: '<svg viewBox="0 0 24 24" aria-hidden="true"><path d="M8 17H6a4 4 0 0 1-.4-7.98A5.5 5.5 0 0 1 16.3 7.4 4 4 0 0 1 18 15h-2"/><path d="M12 20v-9"/><path d="m9 14 3-3 3 3"/></svg>',
    emby: '<svg viewBox="0 0 24 24" aria-hidden="true"><polygon points="12 2.2 21.2 7.5 21.2 16.5 12 21.8 2.8 16.5 2.8 7.5 12 2.2"/><polygon points="9.8 8.3 16.6 12 9.8 15.7 9.8 8.3" fill="currentColor" stroke="none"/></svg>',
    settings: '<svg viewBox="0 0 24 24" aria-hidden="true"><circle cx="12" cy="12" r="3"/><path d="M19.4 15a1.65 1.65 0 0 0 .33 1.82l.06.06a2 2 0 1 1-2.83 2.83l-.06-.06a1.65 1.65 0 0 0-1.82-.33 1.65 1.65 0 0 0-1 1.51V21a2 2 0 1 1-4 0v-.09A1.65 1.65 0 0 0 9 19.4a1.65 1.65 0 0 0-1.82.33l-.06.06a2 2 0 1 1-2.83-2.83l.06-.06a1.65 1.65 0 0 0 .33-1.82 1.65 1.65 0 0 0-1.51-1H3a2 2 0 1 1 0-4h.09A1.65 1.65 0 0 0 4.6 9a1.65 1.65 0 0 0-.33-1.82l-.06-.06a2 2 0 1 1 2.83-2.83l.06.06a1.65 1.65 0 0 0 1.82.33H9a1.65 1.65 0 0 0 1-1.51V3a2 2 0 1 1 4 0v.09a1.65 1.65 0 0 0 1 1.51 1.65 1.65 0 0 0 1.82-.33l.06-.06a2 2 0 1 1 2.83 2.83l-.06.06a1.65 1.65 0 0 0-.33 1.82V9c.26.6.85 1 1.51 1H21a2 2 0 1 1 0 4h-.09a1.65 1.65 0 0 0-1.51 1Z"/></svg>',
    close: '<svg viewBox="0 0 24 24" aria-hidden="true"><path d="M18 6 6 18"/><path d="m6 6 12 12"/></svg>',
    refresh: '<svg viewBox="0 0 24 24" aria-hidden="true"><path d="M21 12a9 9 0 1 1-2.64-6.36"/><path d="M21 3v6h-6"/></svg>',
    external: '<svg viewBox="0 0 24 24" aria-hidden="true"><path d="M14 5h5v5"/><path d="M10 14 19 5"/><path d="M19 14v5H5V5h5"/></svg>',
    collapse: '<svg viewBox="0 0 24 24" aria-hidden="true"><path d="m9 6 6 6-6 6"/></svg>',
    expand: '<svg viewBox="0 0 24 24" aria-hidden="true"><path d="m15 6-6 6 6 6"/></svg>',
    check: '<svg viewBox="0 0 24 24" aria-hidden="true"><path d="m5 12.5 4.5 4.5L19 7.5"/></svg>',
    clock: '<svg viewBox="0 0 24 24" aria-hidden="true"><circle cx="12" cy="12" r="9"/><path d="M12 7v5l3 2"/></svg>',
    search: '<svg viewBox="0 0 24 24" aria-hidden="true"><circle cx="11" cy="11" r="7"/><path d="m20 20-3.8-3.8"/></svg>',
    grid: '<svg viewBox="0 0 24 24" aria-hidden="true"><rect x="3" y="3" width="7" height="7" rx="1.5"/><rect x="14" y="3" width="7" height="7" rx="1.5"/><rect x="3" y="14" width="7" height="7" rx="1.5"/><rect x="14" y="14" width="7" height="7" rx="1.5"/></svg>',
    copy: '<svg viewBox="0 0 24 24" aria-hidden="true"><rect x="9" y="9" width="11" height="11" rx="2"/><path d="M5 15H4a2 2 0 0 1-2-2V4a2 2 0 0 1 2-2h9a2 2 0 0 1 2 2v1"/></svg>',
    translate: '<svg viewBox="0 0 24 24" aria-hidden="true"><path d="m5 8 6 6"/><path d="m4 14 6-6 2-3"/><path d="M2 5h12"/><path d="M7 2h1"/><path d="m22 22-5-10-5 10"/><path d="M14 18h6"/></svg>',
    subtitles: '<svg viewBox="0 0 24 24" aria-hidden="true"><rect x="2.5" y="4.5" width="19" height="15" rx="2.5"/><path d="M7 13h4"/><path d="M13 13h4"/><path d="M7 16h6"/><path d="M15 16h2"/></svg>',
    star: '<svg viewBox="0 0 24 24" aria-hidden="true"><polygon points="12 2.5 14.9 8.4 21.4 9.3 16.7 13.9 17.8 20.4 12 17.3 6.2 20.4 7.3 13.9 2.6 9.3 9.1 8.4 12 2.5"/></svg>',
    ban: '<svg viewBox="0 0 24 24" aria-hidden="true"><circle cx="12" cy="12" r="9"/><path d="m5.6 5.6 12.8 12.8"/></svg>',
    eye: '<svg viewBox="0 0 24 24" aria-hidden="true"><path d="M2 12s3.5-6.5 10-6.5S22 12 22 12s-3.5 6.5-10 6.5S2 12 2 12Z"/><circle cx="12" cy="12" r="2.8"/></svg>',
    download: '<svg viewBox="0 0 24 24" aria-hidden="true"><path d="M12 4v11"/><path d="m7.5 11.5 4.5 4.5 4.5-4.5"/><path d="M4 20h16"/></svg>',
    filter: '<svg viewBox="0 0 24 24" aria-hidden="true"><path d="M3 5h18l-7 8v5l-4 2v-7L3 5Z"/></svg>',
    immersive: '<svg viewBox="0 0 24 24" aria-hidden="true"><path d="M3 8V5a2 2 0 0 1 2-2h3"/><path d="M21 8V5a2 2 0 0 0-2-2h-3"/><path d="M3 16v3a2 2 0 0 0 2 2h3"/><path d="M21 16v3a2 2 0 0 1-2 2h-3"/><rect x="7.5" y="7.5" width="9" height="9" rx="1.5"/></svg>',
  };

  const STYLE_TEXT = `
    :root {
      --dbemby-font-sans: "Geist", -apple-system, BlinkMacSystemFont, "PingFang SC", "Hiragino Sans GB", "Microsoft YaHei", sans-serif;
      --dbemby-font-mono: "Geist Mono", ui-monospace, SFMono-Regular, Menlo, Monaco, Consolas, monospace;
      --dbemby-bg: #ffffff;
      --dbemby-popover: #ffffff;
      --dbemby-popover-glass: rgba(255, 255, 255, 0.9);
      --dbemby-surface: #fafafa;
      --dbemby-surface-elevated: #f5f5f5;
      --dbemby-muted: rgba(0, 0, 0, 0.04);
      --dbemby-muted-strong: rgba(0, 0, 0, 0.068);
      --dbemby-accent: rgba(0, 0, 0, 0.045);
      --dbemby-fg: #262626;
      --dbemby-fg-strong: #171717;
      --dbemby-muted-fg: #676767;
      --dbemby-subtle-fg: #8c8c8c;
      --dbemby-primary: #262626;
      --dbemby-primary-hover: #383838;
      --dbemby-primary-fg: #fafafa;
      --dbemby-border: rgba(0, 0, 0, 0.08);
      --dbemby-border-strong: rgba(0, 0, 0, 0.16);
      --dbemby-input-border: rgba(0, 0, 0, 0.11);
      --dbemby-input-bg: #ffffff;
      --dbemby-ring: rgba(115, 115, 115, 0.24);
      --dbemby-ring-border: #a3a3a3;
      --dbemby-inset-highlight: rgba(255, 255, 255, 0.16);
      --dbemby-edge-shadow: inset 0 1px 0 rgba(255, 255, 255, 0.7), 0 1px 2px rgba(0, 0, 0, 0.04);
      --dbemby-shadow-xs: 0 1px 2px rgba(0, 0, 0, 0.05);
      --dbemby-shadow-dock: 0 10px 30px rgba(0, 0, 0, 0.08), 0 1px 3px rgba(0, 0, 0, 0.05);
      --dbemby-shadow-modal: 0 24px 64px rgba(0, 0, 0, 0.14), 0 2px 10px rgba(0, 0, 0, 0.06);
      --dbemby-backdrop: rgba(0, 0, 0, 0.32);
      --dbemby-code-bg: #fafafa;
      --dbemby-code-fg: #262626;
      --dbemby-info: #3b82f6;
      --dbemby-info-fg: #1d4ed8;
      --dbemby-info-bg: rgba(59, 130, 246, 0.07);
      --dbemby-info-border: rgba(59, 130, 246, 0.22);
      --dbemby-success: #10b981;
      --dbemby-success-fg: #047857;
      --dbemby-success-bg: rgba(16, 185, 129, 0.07);
      --dbemby-success-border: rgba(16, 185, 129, 0.24);
      --dbemby-warning: #f59e0b;
      --dbemby-warning-fg: #b45309;
      --dbemby-warning-bg: rgba(245, 158, 11, 0.08);
      --dbemby-warning-border: rgba(245, 158, 11, 0.26);
      --dbemby-danger: #ef4444;
      --dbemby-danger-fg: #b91c1c;
      --dbemby-danger-bg: rgba(239, 68, 68, 0.07);
      --dbemby-danger-border: rgba(239, 68, 68, 0.24);
    }
    html[data-theme="dark"] {
      --dbemby-bg: #0a0a0a;
      --dbemby-popover: #111111;
      --dbemby-popover-glass: rgba(17, 17, 17, 0.88);
      --dbemby-surface: #171717;
      --dbemby-surface-elevated: #1c1c1c;
      --dbemby-muted: rgba(255, 255, 255, 0.045);
      --dbemby-muted-strong: rgba(255, 255, 255, 0.08);
      --dbemby-accent: rgba(255, 255, 255, 0.06);
      --dbemby-fg: #e5e5e5;
      --dbemby-fg-strong: #fafafa;
      --dbemby-muted-fg: #a3a3a3;
      --dbemby-subtle-fg: #737373;
      --dbemby-primary: #f5f5f5;
      --dbemby-primary-hover: #e5e5e5;
      --dbemby-primary-fg: #171717;
      --dbemby-border: rgba(255, 255, 255, 0.08);
      --dbemby-border-strong: rgba(255, 255, 255, 0.18);
      --dbemby-input-border: rgba(255, 255, 255, 0.11);
      --dbemby-input-bg: rgba(255, 255, 255, 0.035);
      --dbemby-ring: rgba(163, 163, 163, 0.28);
      --dbemby-ring-border: #737373;
      --dbemby-inset-highlight: rgba(255, 255, 255, 0.24);
      --dbemby-edge-shadow: inset 0 1px 0 rgba(255, 255, 255, 0.06), 0 1px 2px rgba(0, 0, 0, 0.35);
      --dbemby-shadow-xs: 0 1px 2px rgba(0, 0, 0, 0.36);
      --dbemby-shadow-dock: 0 12px 36px rgba(0, 0, 0, 0.52), 0 1px 2px rgba(0, 0, 0, 0.32);
      --dbemby-shadow-modal: 0 28px 72px rgba(0, 0, 0, 0.64), 0 2px 10px rgba(0, 0, 0, 0.36);
      --dbemby-backdrop: rgba(0, 0, 0, 0.58);
      --dbemby-code-bg: #171717;
      --dbemby-code-fg: #e5e5e5;
      --dbemby-info: #3b82f6;
      --dbemby-info-fg: #60a5fa;
      --dbemby-info-bg: rgba(59, 130, 246, 0.12);
      --dbemby-info-border: rgba(59, 130, 246, 0.28);
      --dbemby-success: #10b981;
      --dbemby-success-fg: #34d399;
      --dbemby-success-bg: rgba(16, 185, 129, 0.11);
      --dbemby-success-border: rgba(16, 185, 129, 0.28);
      --dbemby-warning: #f59e0b;
      --dbemby-warning-fg: #fbbf24;
      --dbemby-warning-bg: rgba(245, 158, 11, 0.11);
      --dbemby-warning-border: rgba(245, 158, 11, 0.28);
      --dbemby-danger: #ef4444;
      --dbemby-danger-fg: #f87171;
      --dbemby-danger-bg: rgba(239, 68, 68, 0.11);
      --dbemby-danger-border: rgba(239, 68, 68, 0.28);
    }
    @media (prefers-color-scheme: dark) {
      html:not([data-theme="light"]) {
        --dbemby-bg: #0a0a0a;
        --dbemby-popover: #111111;
        --dbemby-popover-glass: rgba(17, 17, 17, 0.88);
        --dbemby-surface: #171717;
        --dbemby-surface-elevated: #1c1c1c;
        --dbemby-muted: rgba(255, 255, 255, 0.045);
        --dbemby-muted-strong: rgba(255, 255, 255, 0.08);
        --dbemby-accent: rgba(255, 255, 255, 0.06);
        --dbemby-fg: #e5e5e5;
        --dbemby-fg-strong: #fafafa;
        --dbemby-muted-fg: #a3a3a3;
        --dbemby-subtle-fg: #737373;
        --dbemby-primary: #f5f5f5;
        --dbemby-primary-hover: #e5e5e5;
        --dbemby-primary-fg: #171717;
        --dbemby-border: rgba(255, 255, 255, 0.08);
        --dbemby-border-strong: rgba(255, 255, 255, 0.18);
        --dbemby-input-border: rgba(255, 255, 255, 0.11);
        --dbemby-input-bg: rgba(255, 255, 255, 0.035);
        --dbemby-ring: rgba(163, 163, 163, 0.28);
        --dbemby-ring-border: #737373;
        --dbemby-inset-highlight: rgba(255, 255, 255, 0.24);
        --dbemby-edge-shadow: inset 0 1px 0 rgba(255, 255, 255, 0.06), 0 1px 2px rgba(0, 0, 0, 0.35);
        --dbemby-shadow-xs: 0 1px 2px rgba(0, 0, 0, 0.36);
        --dbemby-shadow-dock: 0 12px 36px rgba(0, 0, 0, 0.52), 0 1px 2px rgba(0, 0, 0, 0.32);
        --dbemby-shadow-modal: 0 28px 72px rgba(0, 0, 0, 0.64), 0 2px 10px rgba(0, 0, 0, 0.36);
        --dbemby-backdrop: rgba(0, 0, 0, 0.58);
        --dbemby-code-bg: #171717;
        --dbemby-code-fg: #e5e5e5;
        --dbemby-info: #3b82f6;
        --dbemby-info-fg: #60a5fa;
        --dbemby-info-bg: rgba(59, 130, 246, 0.12);
        --dbemby-info-border: rgba(59, 130, 246, 0.28);
        --dbemby-success: #10b981;
        --dbemby-success-fg: #34d399;
        --dbemby-success-bg: rgba(16, 185, 129, 0.11);
        --dbemby-success-border: rgba(16, 185, 129, 0.28);
        --dbemby-warning: #f59e0b;
        --dbemby-warning-fg: #fbbf24;
        --dbemby-warning-bg: rgba(245, 158, 11, 0.11);
        --dbemby-warning-border: rgba(245, 158, 11, 0.28);
        --dbemby-danger: #ef4444;
        --dbemby-danger-fg: #f87171;
        --dbemby-danger-bg: rgba(239, 68, 68, 0.11);
        --dbemby-danger-border: rgba(239, 68, 68, 0.28);
      }
    }

    /* Floating Command Dock (Detail Page — Vertical Right Rail) */
    #dbemby-dock {
      position: fixed !important;
      right: 14px !important;
      bottom: 20px !important;
      z-index: 2147483000 !important;
      display: flex !important;
      flex-direction: column !important;
      align-items: stretch !important;
      gap: 3px !important;
      padding: 6px !important;
      min-width: 106px !important;
      background: var(--dbemby-popover-glass) !important;
      color: var(--dbemby-fg) !important;
      border: 1px solid var(--dbemby-border) !important;
      border-radius: 14px !important;
      box-shadow: var(--dbemby-shadow-dock) !important;
      backdrop-filter: blur(14px) saturate(150%) !important;
      -webkit-backdrop-filter: blur(14px) saturate(150%) !important;
      font-family: var(--dbemby-font-sans) !important;
      -webkit-font-smoothing: antialiased !important;
    }
    .dbemby-dock-sep {
      width: 1px !important;
      height: 22px !important;
      margin: 0 3px !important;
      background: var(--dbemby-border) !important;
      flex: none !important;
    }
    #dbemby-dock .dbemby-dock-sep {
      width: auto !important;
      height: 1px !important;
      margin: 3px 4px !important;
    }
    .dbemby-fab {
      appearance: none !important;
      display: inline-flex !important;
      align-items: center !important;
      justify-content: center !important;
      gap: 7px !important;
      height: 36px !important;
      padding: 0 12px !important;
      border: 1px solid transparent !important;
      border-radius: 10px !important;
      background: transparent !important;
      color: var(--dbemby-fg) !important;
      font: 500 13px/1 var(--dbemby-font-sans) !important;
      letter-spacing: -0.006em !important;
      cursor: pointer !important;
      white-space: nowrap !important;
      transition: background-color 150ms ease, color 150ms ease, border-color 150ms ease, box-shadow 150ms ease, transform 120ms ease !important;
      outline: none !important;
    }
    #dbemby-dock .dbemby-fab {
      width: 100% !important;
      justify-content: flex-start !important;
      padding: 0 11px !important;
    }
    #dbemby-dock .dbemby-fab.is-ghost {
      width: 100% !important;
      justify-content: flex-start !important;
      padding: 0 11px !important;
    }
    .dbemby-fab svg {
      width: 18px !important;
      height: 18px !important;
      flex: none !important;
      stroke: currentColor !important;
      stroke-width: 1.8 !important;
      stroke-linecap: round !important;
      stroke-linejoin: round !important;
      fill: none !important;
      opacity: 0.84 !important;
      transition: opacity 150ms ease !important;
    }
    .dbemby-fab:hover {
      background: var(--dbemby-accent) !important;
      color: var(--dbemby-fg-strong) !important;
    }
    .dbemby-fab:hover svg { opacity: 1 !important; }
    .dbemby-fab:active { transform: scale(0.97) !important; }
    .dbemby-fab:focus-visible {
      box-shadow: 0 0 0 2px var(--dbemby-popover), 0 0 0 4px var(--dbemby-ring-border) !important;
    }
    .dbemby-fab.is-primary {
      background: var(--dbemby-primary) !important;
      border-color: var(--dbemby-primary) !important;
      color: var(--dbemby-primary-fg) !important;
      box-shadow: var(--dbemby-shadow-xs), inset 0 1px 0 var(--dbemby-inset-highlight) !important;
      font-weight: 500 !important;
    }
    .dbemby-fab.is-primary svg { opacity: 0.94 !important; }
    .dbemby-fab.is-primary:hover {
      background: var(--dbemby-primary-hover) !important;
      border-color: var(--dbemby-primary-hover) !important;
      color: var(--dbemby-primary-fg) !important;
    }
    .dbemby-fab.is-ghost {
      width: 38px !important;
      padding: 0 !important;
      color: var(--dbemby-muted-fg) !important;
    }
    .dbemby-fab.is-ghost:hover {
      color: var(--dbemby-fg-strong) !important;
    }
    .dbemby-fab.is-in-library {
      position: relative !important;
      background: var(--dbemby-success-bg) !important;
      border-color: var(--dbemby-success-border) !important;
      color: var(--dbemby-success-fg) !important;
    }
    .dbemby-fab.is-in-library svg { opacity: 1 !important; }
    .dbemby-fab.is-in-library:hover {
      background: var(--dbemby-success-bg) !important;
      border-color: var(--dbemby-success) !important;
      color: var(--dbemby-success-fg) !important;
    }
    .dbemby-fab.is-in-library::after {
      content: "" !important;
      position: absolute !important;
      top: 5px !important;
      right: 5px !important;
      width: 7px !important;
      height: 7px !important;
      border-radius: 999px !important;
      background: var(--dbemby-success) !important;
      box-shadow: 0 0 0 1.5px var(--dbemby-popover) !important;
    }

    /* List Card Quick Actions (generous click targets) */
    .dbemby-card-actions {
      display: inline-flex !important;
      align-items: center !important;
      justify-content: flex-end !important;
      gap: 4px !important;
      margin-left: auto !important;
      flex: 0 0 auto !important;
      flex-wrap: nowrap !important;
      max-width: 100% !important;
    }
    .dbemby-card-btn {
      appearance: none !important;
      width: 30px !important;
      height: 30px !important;
      min-width: 30px !important;
      padding: 0 !important;
      margin: 0 !important;
      border: 1px solid transparent !important;
      border-radius: 7px !important;
      background: transparent !important;
      color: var(--dbemby-muted-fg) !important;
      display: inline-flex !important;
      align-items: center !important;
      justify-content: center !important;
      cursor: pointer !important;
      opacity: 0.9 !important;
      line-height: 1 !important;
      box-shadow: none !important;
      text-decoration: none !important;
      vertical-align: middle !important;
      transition: opacity 150ms ease, color 150ms ease, background-color 150ms ease, border-color 150ms ease, transform 120ms ease !important;
    }
    .dbemby-card-btn:hover {
      color: var(--dbemby-fg-strong) !important;
      background: var(--dbemby-muted-strong) !important;
      opacity: 1 !important;
    }
    .dbemby-card-btn:active {
      transform: scale(0.94) !important;
    }
    .dbemby-card-btn:focus-visible {
      outline: none !important;
      box-shadow: 0 0 0 2px var(--dbemby-ring) !important;
      border-color: var(--dbemby-ring-border) !important;
      opacity: 1 !important;
    }
    .dbemby-card-btn svg {
      width: 17px !important;
      height: 17px !important;
      display: block !important;
      stroke: currentColor !important;
      stroke-width: 1.9 !important;
      stroke-linecap: round !important;
      stroke-linejoin: round !important;
      fill: none !important;
    }
    .dbemby-card-btn-115 {
      font: 600 11.5px/1 var(--dbemby-font-mono) !important;
      letter-spacing: -0.02em !important;
      width: auto !important;
      min-width: 34px !important;
      height: 28px !important;
      padding: 0 7px !important;
      margin-left: 2px !important;
      border: 1px solid var(--dbemby-border) !important;
      background: var(--dbemby-surface) !important;
      color: var(--dbemby-fg) !important;
      border-radius: 7px !important;
    }
    .dbemby-card-btn-115:hover {
      background: var(--dbemby-primary) !important;
      border-color: var(--dbemby-primary) !important;
      color: var(--dbemby-primary-fg) !important;
    }
    .dbemby-card-btn-emby {
      color: #52b54b !important;
      border: 1px solid rgba(82, 181, 75, 0.28) !important;
      background: rgba(82, 181, 75, 0.08) !important;
      border-radius: 7px !important;
      margin-left: 2px !important;
    }
    .dbemby-card-btn-emby:hover {
      background: #52b54b !important;
      border-color: #52b54b !important;
      color: #ffffff !important;
    }
    .dbemby-card-btn-emby.is-in-emby {
      position: relative !important;
      background: rgba(82, 181, 75, 0.18) !important;
      border-color: #52b54b !important;
      color: #2f8b29 !important;
      opacity: 1 !important;
    }
    .dbemby-card-btn-emby.is-in-emby::after {
      content: "" !important;
      position: absolute !important;
      top: 1px !important;
      right: 1px !important;
      width: 7px !important;
      height: 7px !important;
      border-radius: 999px !important;
      background: #52b54b !important;
      box-shadow: 0 0 0 1.5px var(--dbemby-popover) !important;
    }
    .dbemby-fab.is-emby {
      color: #3c9b36 !important;
    }
    .dbemby-fab.is-emby.is-in-emby {
      background: rgba(82, 181, 75, 0.16) !important;
      color: #2a7f24 !important;
      border-color: rgba(82, 181, 75, 0.45) !important;
    }
    .dbemby-job-inline-btn.is-emby {
      background: #52b54b !important;
      border-color: #52b54b !important;
      color: #ffffff !important;
    }
    .dbemby-job-inline-btn.is-emby:hover {
      background: #429e3c !important;
      border-color: #429e3c !important;
    }
    .dbemby-card-btn.is-busy,
    .dbemby-fab.is-busy {
      opacity: 0.42 !important;
      pointer-events: none !important;
    }
    .dbemby-card-btn.is-in-library {
      position: relative !important;
      color: var(--dbemby-success-fg) !important;
      background: var(--dbemby-success-bg) !important;
      border-color: var(--dbemby-success-border) !important;
      opacity: 1 !important;
    }
    .dbemby-card-btn.is-in-library:hover {
      color: var(--dbemby-success-fg) !important;
      border-color: var(--dbemby-success) !important;
      background: var(--dbemby-success-bg) !important;
    }
    .dbemby-card-btn.is-in-library::after {
      content: "" !important;
      position: absolute !important;
      top: 1px !important;
      right: 1px !important;
      width: 7px !important;
      height: 7px !important;
      border-radius: 999px !important;
      background: var(--dbemby-success) !important;
      box-shadow: 0 0 0 1.5px var(--dbemby-popover) !important;
    }

    /* Right-side Floating Push Queue Tray & Pill */
    @keyframes dbemby-tray-in {
      from { opacity: 0; transform: translateX(28px) scale(0.96); }
      to { opacity: 1; transform: translateX(0) scale(1); }
    }
    @keyframes dbemby-job-enter {
      from { opacity: 0; transform: translateX(32px) scale(0.95); }
      to { opacity: 1; transform: translateX(0) scale(1); }
    }
    @keyframes dbemby-job-pulse {
      0% { box-shadow: 0 0 0 0 var(--dbemby-ring); }
      45% { box-shadow: 0 0 0 3px var(--dbemby-ring-border); }
      100% { box-shadow: 0 0 0 0 transparent; }
    }
    @keyframes dbemby-pill-bump {
      0% { transform: scale(1); }
      35% { transform: scale(1.06) translateX(-4px); }
      100% { transform: scale(1) translateX(0); }
    }
    @keyframes dbemby-bar-shimmer {
      0% { transform: translateX(-100%); }
      100% { transform: translateX(260%); }
    }
    @keyframes dbemby-dot-breathe {
      0%, 100% { opacity: 1; transform: scale(1); }
      50% { opacity: 0.45; transform: scale(0.82); }
    }
    @keyframes dbemby-log-line-in {
      from { opacity: 0; transform: translateY(4px); }
      to { opacity: 1; transform: translateY(0); }
    }
    #dbemby-push-tray {
      position: fixed !important;
      right: 18px !important;
      bottom: 22px !important;
      z-index: 2147482999 !important;
      font-family: var(--dbemby-font-sans) !important;
      -webkit-font-smoothing: antialiased !important;
      display: flex !important;
      flex-direction: column !important;
      align-items: flex-end !important;
      pointer-events: none !important;
    }
    #dbemby-push-tray.has-list-dock {
      bottom: 78px !important;
    }
    #dbemby-push-tray.has-detail-dock {
      right: 134px !important;
      bottom: 20px !important;
    }
    #dbemby-push-tray[hidden] {
      display: none !important;
    }
    .dbemby-tray-panel {
      pointer-events: auto !important;
      width: min(352px, calc(100vw - 32px)) !important;
      max-height: min(62vh, 500px) !important;
      background: var(--dbemby-popover-glass) !important;
      color: var(--dbemby-fg) !important;
      border: 1px solid var(--dbemby-border-strong) !important;
      border-radius: 15px !important;
      box-shadow: var(--dbemby-shadow-modal) !important;
      backdrop-filter: blur(16px) saturate(160%) !important;
      -webkit-backdrop-filter: blur(16px) saturate(160%) !important;
      display: flex !important;
      flex-direction: column !important;
      overflow: hidden !important;
      animation: dbemby-tray-in 240ms cubic-bezier(0.22, 1, 0.36, 1) !important;
    }
    .dbemby-tray-panel[hidden] {
      display: none !important;
    }
    .dbemby-tray-head {
      display: flex !important;
      align-items: center !important;
      justify-content: space-between !important;
      gap: 8px !important;
      padding: 10px 12px !important;
      border-bottom: 1px solid var(--dbemby-border) !important;
      background: var(--dbemby-surface) !important;
      flex: none !important;
    }
    .dbemby-tray-head-left {
      display: inline-flex !important;
      align-items: center !important;
      gap: 8px !important;
      min-width: 0 !important;
    }
    .dbemby-tray-dot {
      width: 8px !important;
      height: 8px !important;
      border-radius: 999px !important;
      flex: none !important;
      background: var(--dbemby-muted-fg) !important;
    }
    .dbemby-tray-dot.is-running {
      background: var(--dbemby-info) !important;
      animation: dbemby-dot-breathe 1.3s ease-in-out infinite !important;
    }
    .dbemby-tray-dot.is-done {
      background: var(--dbemby-success) !important;
    }
    .dbemby-tray-dot.is-warning {
      background: var(--dbemby-warning) !important;
    }
    .dbemby-tray-dot.is-error {
      background: var(--dbemby-danger) !important;
    }
    .dbemby-tray-title {
      font: 600 13px/1.2 var(--dbemby-font-sans) !important;
      color: var(--dbemby-fg-strong) !important;
      white-space: nowrap !important;
    }
    .dbemby-tray-summary {
      font: 500 11px/1 var(--dbemby-font-mono) !important;
      color: var(--dbemby-muted-fg) !important;
      white-space: nowrap !important;
    }
    .dbemby-tray-head-actions {
      display: inline-flex !important;
      align-items: center !important;
      gap: 4px !important;
      flex: none !important;
    }
    .dbemby-tray-icon-btn {
      appearance: none !important;
      height: 26px !important;
      min-width: 26px !important;
      padding: 0 6px !important;
      border: 1px solid transparent !important;
      border-radius: 7px !important;
      background: transparent !important;
      color: var(--dbemby-muted-fg) !important;
      font: 500 11.5px/1 var(--dbemby-font-sans) !important;
      display: inline-flex !important;
      align-items: center !important;
      justify-content: center !important;
      gap: 4px !important;
      cursor: pointer !important;
      transition: background-color 140ms ease, color 140ms ease !important;
    }
    .dbemby-tray-icon-btn:hover {
      background: var(--dbemby-accent) !important;
      color: var(--dbemby-fg-strong) !important;
    }
    .dbemby-tray-icon-btn svg {
      width: 15px !important;
      height: 15px !important;
      stroke: currentColor !important;
      stroke-width: 1.9 !important;
      stroke-linecap: round !important;
      stroke-linejoin: round !important;
      fill: none !important;
    }
    .dbemby-tray-list {
      display: flex !important;
      flex-direction: column !important;
      gap: 8px !important;
      padding: 10px !important;
      overflow-y: auto !important;
      min-height: 0 !important;
      scrollbar-width: thin !important;
      scrollbar-color: var(--dbemby-border-strong) transparent !important;
    }
    .dbemby-job-card {
      position: relative !important;
      border: 1px solid var(--dbemby-border) !important;
      border-radius: 11px !important;
      background: var(--dbemby-popover) !important;
      padding: 10px 11px !important;
      max-height: 260px !important;
      display: flex !important;
      flex-direction: column !important;
      gap: 7px !important;
      transition: border-color 180ms ease, background-color 180ms ease, opacity 320ms ease, transform 320ms cubic-bezier(0.22, 1, 0.36, 1), max-height 340ms ease, padding 320ms ease, margin 320ms ease !important;
      animation: dbemby-job-enter 260ms cubic-bezier(0.22, 1, 0.36, 1) !important;
    }
    .dbemby-job-card.is-running {
      border-color: var(--dbemby-border-strong) !important;
      box-shadow: var(--dbemby-shadow-xs) !important;
    }
    .dbemby-job-card.is-queued {
      background: var(--dbemby-surface) !important;
      padding: 7px 10px !important;
      gap: 0 !important;
      opacity: 0.94 !important;
    }
    .dbemby-job-card.is-done {
      border-color: var(--dbemby-success-border) !important;
      background: var(--dbemby-popover) !important;
      padding: 7px 10px !important;
      gap: 0 !important;
    }
    .dbemby-job-card.is-done.is-logs-open {
      gap: 6px !important;
    }
    .dbemby-job-card.is-suspended {
      border-color: var(--dbemby-warning-border) !important;
      background: var(--dbemby-warning-bg) !important;
      padding: 8px 10px !important;
      gap: 5px !important;
    }
    .dbemby-job-card.is-error {
      border-color: var(--dbemby-danger-border) !important;
    }
    .dbemby-job-card.is-pulsing {
      animation: dbemby-job-pulse 520ms ease !important;
    }
    .dbemby-job-card.is-fading-out {
      opacity: 0 !important;
      transform: translateX(18px) !important;
      max-height: 0 !important;
      padding-top: 0 !important;
      padding-bottom: 0 !important;
      margin-top: -8px !important;
      border-width: 0 !important;
      overflow: hidden !important;
      pointer-events: none !important;
    }
    .dbemby-job-head {
      display: flex !important;
      align-items: center !important;
      justify-content: space-between !important;
      gap: 6px !important;
      min-width: 0 !important;
    }
    .dbemby-job-code-wrap {
      display: inline-flex !important;
      align-items: center !important;
      gap: 7px !important;
      min-width: 0 !important;
      flex: 1 1 auto !important;
    }
    .dbemby-job-card.is-done .dbemby-job-code-wrap,
    .dbemby-job-card.is-suspended .dbemby-job-code-wrap {
      cursor: pointer !important;
    }
    .dbemby-job-head-right {
      display: inline-flex !important;
      align-items: center !important;
      gap: 4px !important;
      flex: none !important;
    }
    .dbemby-job-inline-actions {
      display: inline-flex !important;
      align-items: center !important;
      gap: 4px !important;
      flex: none !important;
    }
    .dbemby-job-inline-actions:empty {
      display: none !important;
    }
    .dbemby-job-done-check {
      display: none !important;
      align-items: center !important;
      justify-content: center !important;
      width: 19px !important;
      height: 19px !important;
      border-radius: 999px !important;
      background: var(--dbemby-success-bg) !important;
      border: 1px solid var(--dbemby-success-border) !important;
      color: var(--dbemby-success) !important;
      flex: none !important;
    }
    .dbemby-job-card.is-done .dbemby-job-done-check {
      display: inline-flex !important;
    }
    .dbemby-job-done-check svg {
      width: 12px !important;
      height: 12px !important;
      stroke: currentColor !important;
      stroke-width: 2.6 !important;
      stroke-linecap: round !important;
      stroke-linejoin: round !important;
      fill: none !important;
    }
    .dbemby-job-code {
      font: 600 13px/1.2 var(--dbemby-font-mono) !important;
      color: var(--dbemby-fg-strong) !important;
      letter-spacing: -0.01em !important;
      white-space: nowrap !important;
      overflow: hidden !important;
      text-overflow: ellipsis !important;
    }
    .dbemby-job-badge {
      display: inline-flex !important;
      align-items: center !important;
      gap: 4px !important;
      height: 19px !important;
      padding: 0 6px !important;
      border-radius: 6px !important;
      font: 500 11px/1 var(--dbemby-font-sans) !important;
      border: 1px solid var(--dbemby-border) !important;
      background: var(--dbemby-muted) !important;
      color: var(--dbemby-muted-fg) !important;
      white-space: nowrap !important;
      flex: none !important;
    }
    .dbemby-job-card.is-done .dbemby-job-badge {
      display: none !important;
    }
    .dbemby-job-badge.is-running {
      border-color: var(--dbemby-info-border) !important;
      background: var(--dbemby-info-bg) !important;
      color: var(--dbemby-info-fg) !important;
    }
    .dbemby-job-badge.is-done {
      border-color: var(--dbemby-success-border) !important;
      background: var(--dbemby-success-bg) !important;
      color: var(--dbemby-success-fg) !important;
    }
    .dbemby-job-badge.is-suspended {
      border-color: var(--dbemby-warning-border) !important;
      background: var(--dbemby-popover) !important;
      color: var(--dbemby-warning-fg) !important;
    }
    .dbemby-job-badge.is-error {
      border-color: var(--dbemby-danger-border) !important;
      background: var(--dbemby-danger-bg) !important;
      color: var(--dbemby-danger-fg) !important;
    }
    .dbemby-job-subnote {
      display: none !important;
      font: 400 11px/1.38 var(--dbemby-font-sans) !important;
      color: var(--dbemby-warning-fg) !important;
      cursor: pointer !important;
      white-space: nowrap !important;
      overflow: hidden !important;
      text-overflow: ellipsis !important;
    }
    .dbemby-job-card.is-suspended .dbemby-job-subnote {
      display: block !important;
    }
    .dbemby-job-card.is-queued .dbemby-job-bar,
    .dbemby-job-card.is-queued .dbemby-job-logs,
    .dbemby-job-card.is-queued .dbemby-job-actions,
    .dbemby-job-card.is-done .dbemby-job-bar,
    .dbemby-job-card.is-done .dbemby-job-actions,
    .dbemby-job-card.is-done:not(.is-logs-open) .dbemby-job-logs,
    .dbemby-job-card.is-suspended .dbemby-job-bar,
    .dbemby-job-card.is-suspended .dbemby-job-actions,
    .dbemby-job-card.is-suspended:not(.is-logs-open) .dbemby-job-logs {
      display: none !important;
    }
    .dbemby-job-inline-btn {
      appearance: none !important;
      display: inline-flex !important;
      align-items: center !important;
      justify-content: center !important;
      gap: 4px !important;
      height: 25px !important;
      padding: 0 8px !important;
      border-radius: 7px !important;
      border: 1px solid var(--dbemby-border-strong) !important;
      background: var(--dbemby-popover) !important;
      color: var(--dbemby-fg-strong) !important;
      font: 500 11.5px/1 var(--dbemby-font-sans) !important;
      text-decoration: none !important;
      white-space: nowrap !important;
      cursor: pointer !important;
      transition: background-color 140ms ease, border-color 140ms ease, color 140ms ease, opacity 140ms ease !important;
    }
    .dbemby-job-inline-btn:hover {
      background: var(--dbemby-accent) !important;
    }
    .dbemby-job-inline-btn:disabled {
      opacity: 0.55 !important;
      cursor: wait !important;
    }
    .dbemby-job-inline-btn.is-primary {
      background: var(--dbemby-primary) !important;
      border-color: var(--dbemby-primary) !important;
      color: var(--dbemby-primary-fg) !important;
    }
    .dbemby-job-inline-btn.is-primary:hover {
      background: var(--dbemby-primary-hover) !important;
      border-color: var(--dbemby-primary-hover) !important;
    }
    .dbemby-job-inline-btn svg {
      width: 12px !important;
      height: 12px !important;
      stroke: currentColor !important;
      stroke-width: 2 !important;
      stroke-linecap: round !important;
      stroke-linejoin: round !important;
      fill: none !important;
      flex: none !important;
    }
    .dbemby-job-bar {
      position: relative !important;
      width: 100% !important;
      height: 3px !important;
      border-radius: 999px !important;
      background: var(--dbemby-muted-strong) !important;
      overflow: hidden !important;
    }
    .dbemby-job-bar-fill {
      position: relative !important;
      height: 100% !important;
      width: 0% !important;
      border-radius: 999px !important;
      background: var(--dbemby-fg-strong) !important;
      transition: width 320ms cubic-bezier(0.22, 1, 0.36, 1), background-color 200ms ease !important;
      overflow: hidden !important;
    }
    .dbemby-job-card.is-running .dbemby-job-bar-fill::after {
      content: "" !important;
      position: absolute !important;
      inset: 0 !important;
      width: 45% !important;
      background: linear-gradient(90deg, transparent, rgba(255, 255, 255, 0.55), transparent) !important;
      animation: dbemby-bar-shimmer 1.15s ease-in-out infinite !important;
    }
    .dbemby-job-card.is-done .dbemby-job-bar-fill {
      background: var(--dbemby-success) !important;
      width: 100% !important;
    }
    .dbemby-job-card.is-error .dbemby-job-bar-fill {
      background: var(--dbemby-danger) !important;
    }
    .dbemby-job-logs {
      max-height: 62px !important;
      overflow-y: auto !important;
      border-radius: 7px !important;
      background: var(--dbemby-code-bg) !important;
      border: 1px solid var(--dbemby-border) !important;
      padding: 6px 8px !important;
      font: 11px/1.48 var(--dbemby-font-mono) !important;
      color: var(--dbemby-muted-fg) !important;
      cursor: pointer !important;
      scrollbar-width: thin !important;
      scrollbar-color: var(--dbemby-border-strong) transparent !important;
      transition: max-height 220ms ease !important;
    }
    .dbemby-job-logs.is-expanded {
      max-height: 180px !important;
    }
    .dbemby-job-log-line {
      overflow-wrap: anywhere !important;
      animation: dbemby-log-line-in 160ms ease-out !important;
    }
    .dbemby-job-log-line:last-child {
      color: var(--dbemby-fg-strong) !important;
    }
    .dbemby-job-actions {
      display: flex !important;
      align-items: center !important;
      gap: 6px !important;
      flex-wrap: wrap !important;
    }
    .dbemby-job-actions[hidden] {
      display: none !important;
    }
    .dbemby-job-mini-btn {
      appearance: none !important;
      display: inline-flex !important;
      align-items: center !important;
      justify-content: center !important;
      gap: 5px !important;
      height: 26px !important;
      padding: 0 9px !important;
      border-radius: 7px !important;
      border: 1px solid var(--dbemby-border) !important;
      background: var(--dbemby-surface) !important;
      color: var(--dbemby-fg-strong) !important;
      font: 500 11.5px/1 var(--dbemby-font-sans) !important;
      text-decoration: none !important;
      cursor: pointer !important;
      transition: background-color 140ms ease, border-color 140ms ease, color 140ms ease !important;
    }
    .dbemby-job-mini-btn:hover {
      border-color: var(--dbemby-border-strong) !important;
      background: var(--dbemby-accent) !important;
    }
    .dbemby-job-mini-btn.is-primary {
      background: var(--dbemby-primary) !important;
      border-color: var(--dbemby-primary) !important;
      color: var(--dbemby-primary-fg) !important;
    }
    .dbemby-job-mini-btn.is-primary:hover {
      background: var(--dbemby-primary-hover) !important;
      border-color: var(--dbemby-primary-hover) !important;
    }
    .dbemby-job-mini-btn svg {
      width: 13px !important;
      height: 13px !important;
      stroke: currentColor !important;
      stroke-width: 1.9 !important;
      fill: none !important;
    }

    /* Collapsed Floating Pill on Right Edge */
    .dbemby-tray-pill {
      pointer-events: auto !important;
      appearance: none !important;
      display: inline-flex !important;
      align-items: center !important;
      gap: 9px !important;
      max-width: min(320px, calc(100vw - 32px)) !important;
      height: 44px !important;
      padding: 0 12px 0 13px !important;
      border-radius: 999px !important;
      border: 1px solid var(--dbemby-border-strong) !important;
      background: var(--dbemby-popover-glass) !important;
      color: var(--dbemby-fg-strong) !important;
      box-shadow: var(--dbemby-shadow-modal) !important;
      backdrop-filter: blur(16px) saturate(160%) !important;
      -webkit-backdrop-filter: blur(16px) saturate(160%) !important;
      cursor: pointer !important;
      transition: transform 150ms ease, border-color 150ms ease, box-shadow 150ms ease !important;
      animation: dbemby-tray-in 220ms cubic-bezier(0.22, 1, 0.36, 1) !important;
    }
    .dbemby-tray-pill[hidden] {
      display: none !important;
    }
    .dbemby-tray-pill:hover {
      transform: translateY(-1px) !important;
      border-color: var(--dbemby-ring-border) !important;
    }
    .dbemby-tray-pill.is-bumping {
      animation: dbemby-pill-bump 360ms cubic-bezier(0.22, 1, 0.36, 1) !important;
    }
    .dbemby-tray-pill-copy {
      display: flex !important;
      flex-direction: column !important;
      align-items: flex-start !important;
      min-width: 0 !important;
      gap: 2px !important;
      text-align: left !important;
    }
    .dbemby-tray-pill-code {
      font: 600 12px/1.1 var(--dbemby-font-mono) !important;
      color: var(--dbemby-fg-strong) !important;
      white-space: nowrap !important;
    }
    .dbemby-tray-pill-ticker {
      font: 400 11px/1.15 var(--dbemby-font-sans) !important;
      color: var(--dbemby-muted-fg) !important;
      max-width: 190px !important;
      overflow: hidden !important;
      text-overflow: ellipsis !important;
      white-space: nowrap !important;
    }
    .dbemby-tray-pill-count {
      display: inline-flex !important;
      align-items: center !important;
      justify-content: center !important;
      min-width: 22px !important;
      height: 22px !important;
      padding: 0 6px !important;
      border-radius: 999px !important;
      background: var(--dbemby-primary) !important;
      color: var(--dbemby-primary-fg) !important;
      font: 600 11px/1 var(--dbemby-font-mono) !important;
      flex: none !important;
    }
    .dbemby-overlay.is-shrinking {
      pointer-events: none !important;
      background: transparent !important;
      backdrop-filter: none !important;
      -webkit-backdrop-filter: none !important;
      transition: background-color 260ms ease, backdrop-filter 260ms ease !important;
    }
    @media (prefers-reduced-motion: reduce) {
      .dbemby-tray-panel,
      .dbemby-job-card,
      .dbemby-tray-pill,
      .dbemby-job-log-line,
      .dbemby-tray-dot.is-running,
      .dbemby-job-card.is-running .dbemby-job-bar-fill::after {
        animation: none !important;
      }
      .dbemby-job-card.is-fading-out {
        transition: opacity 120ms linear !important;
        transform: none !important;
      }
    }
    .dbemby-select {
      width: 100% !important;
      min-width: 0 !important;
      box-sizing: border-box !important;
      height: 34px !important;
      padding: 0 10px !important;
      border-radius: 8px !important;
      border: 1px solid var(--dbemby-input-border) !important;
      background: var(--dbemby-input-bg) !important;
      color: var(--dbemby-fg-strong) !important;
      font: 400 13px/1.4 var(--dbemby-font-sans) !important;
      box-shadow: var(--dbemby-shadow-xs) !important;
      box-sizing: border-box !important;
      outline: none !important;
      cursor: pointer !important;
    }
    .dbemby-select:focus {
      border-color: var(--dbemby-ring-border) !important;
      box-shadow: 0 0 0 3px var(--dbemby-ring) !important;
    }
    .dbemby-inline-actions {
      display: flex !important;
      align-items: center !important;
      gap: 8px !important;
      flex-wrap: wrap !important;
    }
    .dbemby-result-actions {
      display: flex !important;
      align-items: center !important;
      gap: 8px !important;
      flex-wrap: wrap !important;
      margin-top: 10px !important;
    }
    .dbemby-push-autoplay {
      display: inline-flex !important;
      align-items: center !important;
      gap: 7px !important;
      margin: 2px 0 4px !important;
      font-size: 12.5px !important;
      font-weight: 500 !important;
      color: var(--dbemby-fg) !important;
      cursor: pointer !important;
      user-select: none !important;
    }
    .dbemby-push-autoplay input[type="checkbox"] {
      width: 15px !important;
      height: 15px !important;
      margin: 0 !important;
      accent-color: var(--dbemby-primary) !important;
      cursor: pointer !important;
    }
    .dbemby-play-picker {
      display: flex !important;
      flex-direction: column !important;
      gap: 8px !important;
    }
    .dbemby-play-picker-item {
      display: flex !important;
      align-items: center !important;
      justify-content: space-between !important;
      gap: 10px !important;
      padding: 10px 12px !important;
      border: 1px solid var(--dbemby-border) !important;
      border-radius: 10px !important;
      background: var(--dbemby-surface) !important;
    }
    .dbemby-play-picker-meta {
      min-width: 0 !important;
      display: flex !important;
      flex-direction: column !important;
      gap: 3px !important;
    }
    .dbemby-play-picker-name {
      font: 500 13px/1.35 var(--dbemby-font-mono) !important;
      color: var(--dbemby-fg-strong) !important;
      overflow-wrap: anywhere !important;
    }
    .dbemby-play-picker-sub {
      font-size: 11.5px !important;
      color: var(--dbemby-muted-fg) !important;
    }
    .movie-list .item > .dbemby-card-actions,
    .movies .item > .dbemby-card-actions,
    .grid .item > .dbemby-card-actions {
      padding: 0 8px 8px !important;
      box-sizing: border-box !important;
    }

    /* Dialog Overlay & Popup (StorageUI / coss UI) */
    @keyframes dbemby-fade-in {
      from { opacity: 0; }
      to { opacity: 1; }
    }
    @keyframes dbemby-popup-in {
      from { opacity: 0; transform: translateY(4px) scale(0.985); }
      to { opacity: 1; transform: translateY(0) scale(1); }
    }
    @keyframes dbemby-toast-in {
      from { opacity: 0; transform: translate(-50%, -8px) scale(0.98); }
      to { opacity: 1; transform: translate(-50%, 0) scale(1); }
    }
    @keyframes dbemby-spin {
      to { transform: rotate(360deg); }
    }
    .dbemby-overlay {
      position: fixed !important;
      inset: 0 !important;
      z-index: 2147483001 !important;
      background: var(--dbemby-backdrop) !important;
      backdrop-filter: blur(6px) !important;
      -webkit-backdrop-filter: blur(6px) !important;
      display: flex !important;
      align-items: center !important;
      justify-content: center !important;
      padding: 20px !important;
      box-sizing: border-box !important;
      animation: dbemby-fade-in 160ms ease-out !important;
    }
    .dbemby-modal {
      position: relative !important;
      width: min(560px, 100%) !important;
      max-height: min(88vh, 860px) !important;
      background: var(--dbemby-popover) !important;
      color: var(--dbemby-fg) !important;
      border: 1px solid var(--dbemby-border) !important;
      border-radius: 16px !important;
      box-shadow: var(--dbemby-shadow-modal) !important;
      display: flex !important;
      flex-direction: column !important;
      overflow: hidden !important;
      font: 14px/1.5 var(--dbemby-font-sans) !important;
      -webkit-font-smoothing: antialiased !important;
      text-wrap: pretty !important;
      animation: dbemby-popup-in 180ms cubic-bezier(0.22, 1, 0.36, 1) !important;
    }
    .dbemby-modal.is-wide {
      width: min(860px, 100%) !important;
    }
    .dbemby-modal.is-player-modal {
      width: min(1040px, 100%) !important;
    }
    .dbemby-modal-head {
      display: flex !important;
      align-items: flex-start !important;
      justify-content: space-between !important;
      gap: 12px !important;
      padding: 16px 20px 14px !important;
      border-bottom: 1px solid var(--dbemby-border) !important;
      background: var(--dbemby-popover) !important;
      flex: none !important;
    }
    .dbemby-modal-head-copy {
      min-width: 0 !important;
      flex: 1 1 auto !important;
      display: flex !important;
      flex-direction: column !important;
      gap: 4px !important;
    }
    .dbemby-modal-title-row {
      display: flex !important;
      align-items: center !important;
      gap: 8px !important;
      min-width: 0 !important;
      flex-wrap: wrap !important;
    }
    .dbemby-modal-title {
      font-weight: 600 !important;
      font-size: 16px !important;
      line-height: 1.3 !important;
      letter-spacing: -0.015em !important;
      color: var(--dbemby-fg-strong) !important;
      overflow: hidden !important;
      text-overflow: ellipsis !important;
      white-space: nowrap !important;
    }
    .dbemby-modal-subtitle {
      font-size: 12.5px !important;
      line-height: 1.45 !important;
      color: var(--dbemby-muted-fg) !important;
      overflow-wrap: anywhere !important;
    }
    .dbemby-modal-close {
      appearance: none !important;
      width: 32px !important;
      height: 32px !important;
      flex: none !important;
      display: inline-flex !important;
      align-items: center !important;
      justify-content: center !important;
      border: 1px solid transparent !important;
      border-radius: 8px !important;
      background: transparent !important;
      color: var(--dbemby-muted-fg) !important;
      cursor: pointer !important;
      padding: 0 !important;
      margin: -2px -4px 0 0 !important;
      transition: background-color 140ms ease, color 140ms ease !important;
    }
    .dbemby-modal-close svg {
      width: 17px !important;
      height: 17px !important;
      stroke: currentColor !important;
      stroke-width: 1.9 !important;
      stroke-linecap: round !important;
      fill: none !important;
    }
    .dbemby-modal-close:hover {
      background: var(--dbemby-accent) !important;
      color: var(--dbemby-fg-strong) !important;
    }
    .dbemby-modal-close:focus-visible {
      outline: none !important;
      box-shadow: 0 0 0 2px var(--dbemby-ring) !important;
    }
    .dbemby-modal-body {
      overflow: auto !important;
      padding: 18px 20px !important;
      min-height: 0 !important;
      flex: 1 1 auto !important;
      scrollbar-width: thin !important;
      scrollbar-color: var(--dbemby-border-strong) transparent !important;
    }
    .dbemby-modal-body.is-player {
      padding: 0 !important;
      display: flex !important;
      flex-direction: column !important;
      background: #000 !important;
    }
    .dbemby-modal-foot {
      display: flex !important;
      align-items: center !important;
      justify-content: space-between !important;
      gap: 12px !important;
      flex-wrap: wrap !important;
      padding: 12px 20px !important;
      border-top: 1px solid var(--dbemby-border) !important;
      background: var(--dbemby-surface) !important;
      flex: none !important;
    }
    .dbemby-foot-left {
      display: inline-flex !important;
      align-items: center !important;
      gap: 8px !important;
      flex-wrap: wrap !important;
      min-width: 0 !important;
    }
    .dbemby-foot-right {
      display: inline-flex !important;
      align-items: center !important;
      gap: 8px !important;
      margin-left: auto !important;
      flex-wrap: wrap !important;
    }

    /* Badges & Status Indicators */
    .dbemby-badge {
      display: inline-flex !important;
      align-items: center !important;
      gap: 4px !important;
      height: 20px !important;
      padding: 0 7px !important;
      border-radius: 6px !important;
      border: 1px solid var(--dbemby-border) !important;
      background: var(--dbemby-muted) !important;
      color: var(--dbemby-fg) !important;
      font: 500 11px/1 var(--dbemby-font-sans) !important;
      white-space: nowrap !important;
    }
    .dbemby-badge-mono {
      font-family: var(--dbemby-font-mono) !important;
      font-variant-numeric: tabular-nums !important;
      letter-spacing: -0.01em !important;
    }
    .dbemby-badge.is-ed2k {
      border-color: var(--dbemby-info-border) !important;
      background: var(--dbemby-info-bg) !important;
      color: var(--dbemby-info-fg) !important;
    }
    .dbemby-badge.is-best-pick {
      background: var(--dbemby-warning-bg) !important;
      border-color: var(--dbemby-warning-border) !important;
      color: var(--dbemby-warning-fg) !important;
      font-weight: 600 !important;
    }
    .dbemby-prio-box {
      border: 1px solid var(--dbemby-border) !important;
      border-radius: 10px !important;
      background: var(--dbemby-surface) !important;
      padding: 10px 12px !important;
      display: flex !important;
      flex-direction: column !important;
      gap: 8px !important;
      margin-bottom: 12px !important;
    }
    .dbemby-prio-head {
      display: flex !important;
      align-items: center !important;
      justify-content: space-between !important;
      gap: 8px !important;
      flex-wrap: wrap !important;
    }
    .dbemby-prio-list {
      display: flex !important;
      flex-direction: column !important;
      gap: 6px !important;
    }
    .dbemby-prio-row {
      display: flex !important;
      align-items: center !important;
      gap: 6px !important;
      flex-wrap: wrap !important;
    }
    .dbemby-prio-rank {
      display: inline-flex !important;
      align-items: center !important;
      justify-content: center !important;
      min-width: 24px !important;
      height: 22px !important;
      padding: 0 6px !important;
      border-radius: 999px !important;
      background: var(--dbemby-primary) !important;
      color: var(--dbemby-primary-fg) !important;
      font: 600 11px/1 var(--dbemby-font-mono) !important;
      flex: none !important;
    }
    .dbemby-prio-row .dbemby-select {
      flex: 0 1 208px !important;
      min-width: 192px !important;
      height: 30px !important;
      padding: 0 24px 0 8px !important;
      font-size: 12px !important;
    }
    .dbemby-prio-row .dbemby-input {
      flex: 1 1 110px !important;
      min-width: 90px !important;
      height: 30px !important;
      padding: 0 8px !important;
      font-size: 12px !important;
    }
    .dbemby-prio-acts {
      display: inline-flex !important;
      align-items: center !important;
      gap: 4px !important;
      margin-left: auto !important;
    }
    .dbemby-prio-foot {
      display: flex !important;
      align-items: center !important;
      justify-content: space-between !important;
      gap: 6px !important;
      flex-wrap: wrap !important;
    }
    .dbemby-badge.is-subtle {
      color: var(--dbemby-muted-fg) !important;
    }
    .dbemby-status-pill {
      display: inline-flex !important;
      align-items: center !important;
      gap: 6px !important;
      font-size: 12px !important;
      line-height: 1.3 !important;
      color: var(--dbemby-muted-fg) !important;
    }
    .dbemby-status-pill.is-success { color: var(--dbemby-success-fg) !important; }
    .dbemby-status-pill.is-warning { color: var(--dbemby-warning-fg) !important; }
    .dbemby-status-pill.is-error { color: var(--dbemby-danger-fg) !important; }
    .dbemby-status-pill.is-info { color: var(--dbemby-info-fg) !important; }
    .dbemby-dot {
      width: 7px !important;
      height: 7px !important;
      border-radius: 999px !important;
      background: var(--dbemby-subtle-fg) !important;
      flex: none !important;
    }
    .dbemby-status-pill.is-success .dbemby-dot { background: var(--dbemby-success) !important; }
    .dbemby-status-pill.is-warning .dbemby-dot { background: var(--dbemby-warning) !important; }
    .dbemby-status-pill.is-error .dbemby-dot { background: var(--dbemby-danger) !important; }
    .dbemby-status-pill.is-info .dbemby-dot { background: var(--dbemby-info) !important; }

    /* Buttons (StorageUI / coss UI Tactile Variants) */
    .dbemby-primary-btn,
    .dbemby-link-button,
    .dbemby-ghost-btn {
      appearance: none !important;
      display: inline-flex !important;
      align-items: center !important;
      justify-content: center !important;
      gap: 6px !important;
      height: 32px !important;
      padding: 0 13px !important;
      border-radius: 8px !important;
      font: 500 13px/1 var(--dbemby-font-sans) !important;
      letter-spacing: -0.006em !important;
      cursor: pointer !important;
      text-decoration: none !important;
      white-space: nowrap !important;
      transition: background-color 150ms ease, border-color 150ms ease, color 150ms ease, box-shadow 150ms ease, transform 120ms ease !important;
      outline: none !important;
    }
    .dbemby-primary-btn svg,
    .dbemby-link-button svg,
    .dbemby-ghost-btn svg {
      width: 14px !important;
      height: 14px !important;
      flex: none !important;
      stroke: currentColor !important;
      stroke-width: 1.75 !important;
      stroke-linecap: round !important;
      stroke-linejoin: round !important;
      fill: none !important;
    }
    .dbemby-primary-btn {
      border: 1px solid var(--dbemby-primary) !important;
      background: var(--dbemby-primary) !important;
      color: var(--dbemby-primary-fg) !important;
      box-shadow: var(--dbemby-shadow-xs), inset 0 1px 0 var(--dbemby-inset-highlight) !important;
    }
    .dbemby-primary-btn:hover {
      background: var(--dbemby-primary-hover) !important;
      border-color: var(--dbemby-primary-hover) !important;
      color: var(--dbemby-primary-fg) !important;
    }
    .dbemby-primary-btn:active { transform: scale(0.985) !important; }
    .dbemby-primary-btn:disabled { opacity: 0.55 !important; cursor: not-allowed !important; transform: none !important; }
    .dbemby-link-button {
      border: 1px solid var(--dbemby-input-border) !important;
      background: var(--dbemby-popover) !important;
      color: var(--dbemby-fg) !important;
      box-shadow: var(--dbemby-edge-shadow) !important;
      padding: 0 11px !important;
      font-size: 12.5px !important;
    }
    .dbemby-link-button:hover {
      background: var(--dbemby-surface) !important;
      border-color: var(--dbemby-border-strong) !important;
      color: var(--dbemby-fg-strong) !important;
    }
    .dbemby-link-button:disabled { opacity: 0.55 !important; cursor: not-allowed !important; }
    .dbemby-ghost-btn {
      border: 1px solid transparent !important;
      background: transparent !important;
      color: var(--dbemby-muted-fg) !important;
      padding: 0 10px !important;
      font-size: 12.5px !important;
    }
    .dbemby-ghost-btn:hover {
      background: var(--dbemby-accent) !important;
      color: var(--dbemby-fg-strong) !important;
    }
    .dbemby-primary-btn:focus-visible,
    .dbemby-link-button:focus-visible,
    .dbemby-ghost-btn:focus-visible {
      box-shadow: 0 0 0 2px var(--dbemby-popover), 0 0 0 4px var(--dbemby-ring-border) !important;
    }

    /* Form Controls */
    .dbemby-field {
      display: flex !important;
      flex-direction: column !important;
      gap: 6px !important;
      margin: 0 0 14px !important;
    }
    .dbemby-field:last-child { margin-bottom: 0 !important; }
    .dbemby-field label {
      display: flex !important;
      align-items: center !important;
      justify-content: space-between !important;
      gap: 8px !important;
      margin: 0 !important;
      color: var(--dbemby-fg-strong) !important;
      font-size: 12.5px !important;
      font-weight: 500 !important;
    }
    .dbemby-form-grid {
      display: grid !important;
      grid-template-columns: repeat(2, minmax(0, 1fr)) !important;
      gap: 12px !important;
      margin: 0 0 14px !important;
    }
    .dbemby-form-grid .dbemby-field {
      min-width: 0 !important;
      margin: 0 !important;
    }
    .dbemby-input,
    .dbemby-textarea {
      width: 100% !important;
      box-sizing: border-box !important;
      background: var(--dbemby-input-bg) !important;
      color: var(--dbemby-fg-strong) !important;
      border: 1px solid var(--dbemby-input-border) !important;
      border-radius: 8px !important;
      padding: 7px 10px !important;
      font: 13px/1.45 var(--dbemby-font-sans) !important;
      box-shadow: var(--dbemby-edge-shadow) !important;
      transition: border-color 150ms ease, box-shadow 150ms ease !important;
      outline: none !important;
    }
    .dbemby-input { height: 34px !important; }
    .dbemby-input.is-mono,
    .dbemby-textarea.is-mono {
      font-family: var(--dbemby-font-mono) !important;
      font-size: 12.5px !important;
    }
    .dbemby-input::placeholder,
    .dbemby-textarea::placeholder {
      color: var(--dbemby-subtle-fg) !important;
    }
    .dbemby-input:focus-visible,
    .dbemby-textarea:focus-visible {
      border-color: var(--dbemby-ring-border) !important;
      box-shadow: 0 0 0 3px var(--dbemby-ring) !important;
    }
    .dbemby-textarea {
      min-height: 62px !important;
      resize: vertical !important;
    }
    .dbemby-muted {
      color: var(--dbemby-muted-fg) !important;
      font-size: 12px !important;
      line-height: 1.45 !important;
    }
    .dbemby-section-label {
      display: flex !important;
      align-items: center !important;
      justify-content: space-between !important;
      gap: 8px !important;
      margin: 14px 0 8px !important;
      font-size: 12px !important;
      font-weight: 500 !important;
      color: var(--dbemby-muted-fg) !important;
    }
    .dbemby-settings-divider {
      height: 1px !important;
      margin: 16px 0 14px !important;
      background: var(--dbemby-border) !important;
    }
    .dbemby-settings-section {
      font-size: 11.5px !important;
      font-weight: 600 !important;
      letter-spacing: 0.02em !important;
      color: var(--dbemby-muted-fg) !important;
      margin: 0 0 10px !important;
    }
    .dbemby-check-row {
      display: flex !important;
      align-items: flex-start !important;
      justify-content: space-between !important;
      gap: 12px !important;
      padding: 9px 11px !important;
      border-radius: 9px !important;
      border: 1px solid var(--dbemby-border) !important;
      background: var(--dbemby-surface) !important;
      cursor: pointer !important;
      margin: 8px 0 0 !important;
    }
    .dbemby-check-copy {
      display: flex !important;
      flex-direction: column !important;
      gap: 2px !important;
      min-width: 0 !important;
    }
    .dbemby-check-title {
      font-size: 12.5px !important;
      font-weight: 500 !important;
      color: var(--dbemby-fg-strong) !important;
    }
    .dbemby-check-row input[type="checkbox"] {
      width: 16px !important;
      height: 16px !important;
      margin: 2px 0 0 !important;
      accent-color: var(--dbemby-primary) !important;
      cursor: pointer !important;
      flex: none !important;
    }

    /* 115 Push Modal Layout & Resource Cards */
    .dbemby-push-bar {
      display: grid !important;
      grid-template-columns: 180px 1fr !important;
      gap: 12px !important;
      align-items: end !important;
      padding: 12px 14px !important;
      border-radius: 10px !important;
      border: 1px solid var(--dbemby-border) !important;
      background: var(--dbemby-surface) !important;
      margin-bottom: 14px !important;
    }
    .dbemby-push-bar .dbemby-field { margin: 0 !important; }
    .dbemby-path-preview {
      display: flex !important;
      flex-direction: column !important;
      gap: 4px !important;
      min-width: 0 !important;
    }
    .dbemby-path-preview-label {
      display: flex !important;
      align-items: center !important;
      justify-content: space-between !important;
      gap: 8px !important;
      font-size: 11.5px !important;
      font-weight: 500 !important;
      color: var(--dbemby-muted-fg) !important;
    }
    .dbemby-preheat-hint {
      font-size: 11px !important;
      font-weight: 500 !important;
      color: var(--dbemby-muted-fg) !important;
      white-space: nowrap !important;
    }
    .dbemby-preheat-hint.is-ready { color: var(--dbemby-success-fg) !important; }
    .dbemby-preheat-hint.is-warn { color: var(--dbemby-warning-fg) !important; }
    .dbemby-path-code {
      display: flex !important;
      align-items: center !important;
      min-height: 34px !important;
      padding: 6px 10px !important;
      border-radius: 8px !important;
      border: 1px solid var(--dbemby-border) !important;
      background: var(--dbemby-popover) !important;
      color: var(--dbemby-fg-strong) !important;
      font: 12.5px/1.35 var(--dbemby-font-mono) !important;
      overflow-wrap: anywhere !important;
      box-sizing: border-box !important;
    }
    .dbemby-path-code.is-error {
      border-color: var(--dbemby-danger-border) !important;
      background: var(--dbemby-danger-bg) !important;
      color: var(--dbemby-danger-fg) !important;
    }
    .dbemby-magnet-list {
      display: flex !important;
      flex-direction: column !important;
      gap: 6px !important;
      margin: 0 0 14px !important;
      max-height: 34vh !important;
      overflow: auto !important;
      padding-right: 2px !important;
      scrollbar-width: thin !important;
      scrollbar-color: var(--dbemby-border-strong) transparent !important;
    }
    .dbemby-magnet-row {
      position: relative !important;
      display: flex !important;
      gap: 10px !important;
      align-items: flex-start !important;
      border: 1px solid var(--dbemby-border) !important;
      background: var(--dbemby-popover) !important;
      border-radius: 10px !important;
      padding: 10px 12px !important;
      cursor: pointer !important;
      transition: border-color 140ms ease, background-color 140ms ease, box-shadow 140ms ease !important;
    }
    .dbemby-magnet-row:hover {
      border-color: var(--dbemby-border-strong) !important;
      background: var(--dbemby-surface) !important;
    }
    .dbemby-magnet-row.is-selected,
    .dbemby-magnet-row:has(input:checked) {
      border-color: var(--dbemby-primary) !important;
      background: var(--dbemby-surface) !important;
      box-shadow: 0 0 0 1px var(--dbemby-primary) !important;
    }
    .dbemby-magnet-row input[type="radio"] {
      appearance: none !important;
      -webkit-appearance: none !important;
      width: 15px !important;
      height: 15px !important;
      flex: none !important;
      margin: 2px 0 0 !important;
      border-radius: 999px !important;
      border: 1.5px solid var(--dbemby-border-strong) !important;
      background: var(--dbemby-popover) !important;
      display: grid !important;
      place-content: center !important;
      cursor: pointer !important;
      transition: border-color 140ms ease, background-color 140ms ease !important;
    }
    .dbemby-magnet-row input[type="radio"]::before {
      content: "" !important;
      width: 7px !important;
      height: 7px !important;
      border-radius: 999px !important;
      background: var(--dbemby-primary-fg) !important;
      transform: scale(0) !important;
      transition: transform 140ms cubic-bezier(0.22, 1, 0.36, 1) !important;
    }
    .dbemby-magnet-row input[type="radio"]:checked {
      border-color: var(--dbemby-primary) !important;
      background: var(--dbemby-primary) !important;
    }
    .dbemby-magnet-row input[type="radio"]:checked::before {
      transform: scale(1) !important;
    }
    .dbemby-magnet-main {
      min-width: 0 !important;
      flex: 1 1 auto !important;
      display: flex !important;
      flex-direction: column !important;
      gap: 5px !important;
    }
    .dbemby-magnet-name {
      font-weight: 500 !important;
      font-size: 13px !important;
      line-height: 1.35 !important;
      color: var(--dbemby-fg-strong) !important;
      overflow-wrap: anywhere !important;
    }
    .dbemby-magnet-meta {
      display: flex !important;
      align-items: center !important;
      flex-wrap: wrap !important;
      gap: 6px !important;
      color: var(--dbemby-muted-fg) !important;
      font-size: 11.5px !important;
      font-variant-numeric: tabular-nums !important;
    }
    .dbemby-magnet-meta-text {
      font-family: var(--dbemby-font-mono) !important;
      font-size: 11.5px !important;
      color: var(--dbemby-muted-fg) !important;
    }

    /* Callouts, Logs & Result */
    .dbemby-loading {
      display: flex !important;
      align-items: center !important;
      gap: 10px !important;
      padding: 28px 6px !important;
      color: var(--dbemby-muted-fg) !important;
      font-size: 13px !important;
    }
    .dbemby-spinner {
      width: 16px !important;
      height: 16px !important;
      border: 2px solid var(--dbemby-border-strong) !important;
      border-top-color: var(--dbemby-fg-strong) !important;
      border-radius: 50% !important;
      animation: dbemby-spin 0.75s linear infinite !important;
      flex: none !important;
    }
    .dbemby-error-box {
      border: 1px solid var(--dbemby-danger-border) !important;
      background: var(--dbemby-danger-bg) !important;
      color: var(--dbemby-danger-fg) !important;
      border-radius: 10px !important;
      padding: 10px 12px !important;
      font-size: 12.5px !important;
      line-height: 1.5 !important;
      white-space: pre-wrap !important;
      word-break: break-word !important;
    }
    .dbemby-warning-box {
      margin-top: 10px !important;
      border: 1px solid var(--dbemby-warning-border) !important;
      background: var(--dbemby-warning-bg) !important;
      color: var(--dbemby-warning-fg) !important;
      border-radius: 10px !important;
      padding: 9px 12px !important;
      font-size: 12.5px !important;
      line-height: 1.5 !important;
      white-space: pre-wrap !important;
      word-break: break-word !important;
    }
    .dbemby-community-note {
      margin: 0 0 12px !important;
      padding: 9px 12px !important;
      border: 1px solid var(--dbemby-info-border) !important;
      background: var(--dbemby-info-bg) !important;
      color: var(--dbemby-info-fg) !important;
      border-radius: 10px !important;
      font-size: 12px !important;
      line-height: 1.5 !important;
    }
    /* Segmented Tabs (StorageUI TabsList) & Community Fragment */
    .dbemby-community-bar {
      display: flex !important;
      align-items: center !important;
      justify-content: space-between !important;
      gap: 10px !important;
      flex-wrap: wrap !important;
      margin-bottom: 12px !important;
    }
    .dbemby-tabs {
      display: inline-flex !important;
      align-items: center !important;
      gap: 2px !important;
      padding: 3px !important;
      border-radius: 9px !important;
      background: var(--dbemby-muted) !important;
      border: 1px solid var(--dbemby-border) !important;
      margin: 0 !important;
    }
    .dbemby-tab {
      appearance: none !important;
      height: 28px !important;
      padding: 0 12px !important;
      border: 0 !important;
      border-radius: 6px !important;
      background: transparent !important;
      color: var(--dbemby-muted-fg) !important;
      cursor: pointer !important;
      font: 500 12.5px/1 var(--dbemby-font-sans) !important;
      transition: background-color 150ms ease, color 150ms ease, box-shadow 150ms ease !important;
    }
    .dbemby-tab:hover { color: var(--dbemby-fg-strong) !important; }
    .dbemby-tab.is-active {
      background: var(--dbemby-popover) !important;
      color: var(--dbemby-fg-strong) !important;
      box-shadow: var(--dbemby-shadow-xs) !important;
    }
    .dbemby-community-actions {
      display: inline-flex !important;
      gap: 6px !important;
      align-items: center !important;
      flex-wrap: wrap !important;
    }
    .dbemby-fragment {
      color: var(--dbemby-fg) !important;
      font-size: 13.5px !important;
      line-height: 1.6 !important;
    }
    .dbemby-fragment a {
      color: var(--dbemby-fg-strong) !important;
      text-decoration: underline !important;
      text-decoration-color: var(--dbemby-border-strong) !important;
      text-underline-offset: 3px !important;
    }
    .dbemby-fragment a:hover {
      text-decoration-color: var(--dbemby-fg-strong) !important;
    }
    .dbemby-fragment img {
      max-width: 100% !important;
      height: auto !important;
      border-radius: 8px !important;
    }
    .dbemby-fragment .panel,
    .dbemby-fragment .box,
    .dbemby-fragment .message {
      background: var(--dbemby-surface) !important;
      color: var(--dbemby-fg) !important;
      border: 1px solid var(--dbemby-border) !important;
      border-radius: 10px !important;
      box-shadow: none !important;
    }
    .dbemby-fragment .review-item,
    .dbemby-fragment .list-item {
      color: var(--dbemby-fg) !important;
      border-color: var(--dbemby-border) !important;
    }
    .dbemby-fragment .review-content,
    .dbemby-fragment .content {
      color: var(--dbemby-fg) !important;
    }

    /* Frameless Cinema Video / VR Player */
    .dbemby-overlay.is-frameless {
      background: rgba(0, 0, 0, 0.72) !important;
      backdrop-filter: blur(8px) !important;
      -webkit-backdrop-filter: blur(8px) !important;
      padding: 24px !important;
      align-items: center !important;
    }
    .dbemby-modal.is-frameless {
      width: min(1040px, calc(100vw - 48px)) !important;
      max-height: 90vh !important;
      background: #000 !important;
      border: 0 !important;
      border-radius: 12px !important;
      box-shadow: 0 28px 80px rgba(0, 0, 0, 0.65) !important;
      overflow: hidden !important;
    }
    .dbemby-modal.is-frameless .dbemby-modal-body {
      padding: 0 !important;
      background: #000 !important;
      position: relative !important;
      overflow: hidden !important;
      display: flex !important;
      align-items: center !important;
      justify-content: center !important;
    }
    .dbemby-frameless-video {
      width: 100% !important;
      height: auto !important;
      max-height: 88vh !important;
      aspect-ratio: 16 / 9 !important;
      display: block !important;
      background: #000 !important;
      object-fit: contain !important;
      outline: none !important;
    }
    .dbemby-frameless-video.is-loaded {
      aspect-ratio: auto !important;
    }
    .dbemby-player-mount {
      width: 100% !important;
      height: min(82vh, 720px) !important;
      min-height: 360px !important;
      background: #000 !important;
    }
    .dbemby-player-mount video {
      width: 100% !important;
      height: 100% !important;
      background: #000 !important;
      display: block !important;
    }
    .dbemby-frameless-controls {
      position: absolute !important;
      top: 12px !important;
      right: 12px !important;
      z-index: 10 !important;
      display: inline-flex !important;
      align-items: center !important;
      gap: 6px !important;
      opacity: 0.42 !important;
      transition: opacity 160ms ease !important;
    }
    .dbemby-modal.is-frameless:hover .dbemby-frameless-controls,
    .dbemby-frameless-controls:focus-within {
      opacity: 1 !important;
    }
    .dbemby-frameless-close {
      appearance: none !important;
      width: 30px !important;
      height: 30px !important;
      padding: 0 !important;
      margin: 0 !important;
      display: inline-flex !important;
      align-items: center !important;
      justify-content: center !important;
      border-radius: 8px !important;
      border: 1px solid rgba(255, 255, 255, 0.14) !important;
      background: rgba(17, 17, 17, 0.68) !important;
      color: #f5f5f5 !important;
      backdrop-filter: blur(8px) !important;
      -webkit-backdrop-filter: blur(8px) !important;
      cursor: pointer !important;
      transition: background-color 140ms ease, border-color 140ms ease !important;
    }
    .dbemby-frameless-close:hover {
      background: rgba(38, 38, 38, 0.88) !important;
      border-color: rgba(255, 255, 255, 0.28) !important;
      color: #ffffff !important;
    }
    .dbemby-frameless-select {
      height: 30px !important;
      padding: 0 10px !important;
      border-radius: 8px !important;
      border: 1px solid rgba(255, 255, 255, 0.14) !important;
      background: rgba(17, 17, 17, 0.68) !important;
      color: #f5f5f5 !important;
      backdrop-filter: blur(8px) !important;
      -webkit-backdrop-filter: blur(8px) !important;
      font: 500 12px/1 var(--dbemby-font-sans) !important;
      cursor: pointer !important;
      outline: none !important;
    }
    .dbemby-frameless-select option {
      background: #171717 !important;
      color: #f5f5f5 !important;
    }
    .dbemby-frameless-alert {
      position: absolute !important;
      top: 12px !important;
      left: 12px !important;
      right: 60px !important;
      z-index: 10 !important;
      max-width: fit-content !important;
      padding: 7px 12px !important;
      border-radius: 8px !important;
      border: 1px solid rgba(255, 255, 255, 0.14) !important;
      background: rgba(17, 17, 17, 0.78) !important;
      color: #f5f5f5 !important;
      backdrop-filter: blur(8px) !important;
      -webkit-backdrop-filter: blur(8px) !important;
      font: 500 12px/1.4 var(--dbemby-font-sans) !important;
      pointer-events: none !important;
    }
    .dbemby-frameless-alert.is-error {
      border-color: rgba(239, 68, 68, 0.45) !important;
      color: #fecaca !important;
    }
    .dbemby-frameless-alert[hidden] {
      display: none !important;
    }

    /* Toast (StorageUI top-center Sonner style) */
    .dbemby-toast {
      position: fixed !important;
      top: 20px !important;
      left: 50% !important;
      transform: translateX(-50%) !important;
      z-index: 2147483002 !important;
      display: inline-flex !important;
      align-items: center !important;
      gap: 8px !important;
      background: var(--dbemby-popover) !important;
      color: var(--dbemby-fg-strong) !important;
      border: 1px solid var(--dbemby-border) !important;
      border-radius: 10px !important;
      padding: 9px 14px !important;
      font: 500 13px/1.35 var(--dbemby-font-sans) !important;
      box-shadow: var(--dbemby-shadow-dock) !important;
      max-width: min(520px, calc(100vw - 32px)) !important;
      animation: dbemby-toast-in 180ms cubic-bezier(0.22, 1, 0.36, 1) !important;
    }
    .dbemby-toast::before {
      content: "" !important;
      width: 7px !important;
      height: 7px !important;
      border-radius: 999px !important;
      background: var(--dbemby-success) !important;
      flex: none !important;
    }
    .dbemby-toast.is-error {
      border-color: var(--dbemby-danger-border) !important;
      color: var(--dbemby-danger-fg) !important;
    }
    .dbemby-toast.is-error::before {
      background: var(--dbemby-danger) !important;
    }
    .dbemby-toast[hidden],
    .dbemby-log[hidden],
    .dbemby-result[hidden],
    .dbemby-error-box[hidden],
    .dbemby-warning-box[hidden] {
      display: none !important;
    }

    @media (prefers-reduced-motion: reduce) {
      .dbemby-overlay,
      .dbemby-modal,
      .dbemby-toast,
      .dbemby-fab,
      .dbemby-card-btn,
      .dbemby-primary-btn,
      .dbemby-link-button,
      .dbemby-magnet-row {
        animation: none !important;
        transition: none !important;
      }
    }
    @media (max-width: 680px) {
      #dbemby-dock {
        flex-direction: row !important;
        min-width: 0 !important;
        right: 10px !important;
        left: 10px !important;
        bottom: 10px !important;
        justify-content: space-between !important;
        flex-wrap: nowrap !important;
        overflow-x: auto !important;
      }
      #dbemby-dock .dbemby-fab,
      #dbemby-dock .dbemby-fab.is-ghost {
        width: auto !important;
        justify-content: center !important;
      }
      #dbemby-dock .dbemby-dock-sep {
        width: 1px !important;
        height: 20px !important;
        margin: 0 2px !important;
      }
      #dbemby-push-tray.has-detail-dock {
        right: 12px !important;
        bottom: 68px !important;
      }
      .dbemby-fab { padding: 0 9px !important; font-size: 12px !important; gap: 4px !important; }
      .dbemby-overlay { padding: 0 !important; align-items: flex-end !important; }
      .dbemby-modal {
        width: 100% !important;
        max-height: 92vh !important;
        border-radius: 16px 16px 0 0 !important;
        border-bottom: 0 !important;
        border-left: 0 !important;
        border-right: 0 !important;
      }
      .dbemby-modal-head,
      .dbemby-modal-body,
      .dbemby-modal-foot { padding-left: 14px !important; padding-right: 14px !important; }
      .dbemby-push-bar,
      .dbemby-form-grid { grid-template-columns: 1fr !important; }
      .dbemby-overlay.is-frameless {
        padding: 12px !important;
        align-items: center !important;
      }
      .dbemby-modal.is-frameless {
        width: 100% !important;
        border-radius: 12px !important;
        border: 0 !important;
      }
      .dbemby-player-mount { height: 56vh !important; min-height: 240px !important; }
      .dbemby-agg-toolbar { flex-direction: column !important; align-items: stretch !important; }
      .dbemby-agg-search { max-width: none !important; }
    }

    /* Native Magnet Row Inline Push Card */
    .dbemby-mag-host {
      flex-wrap: wrap !important;
    }
    .dbemby-mag-bar {
      width: 100% !important;
      flex: 0 0 100% !important;
      display: flex !important;
      align-items: center !important;
      justify-content: space-between !important;
      gap: 8px !important;
      flex-wrap: wrap !important;
      margin-top: 8px !important;
      padding-top: 8px !important;
      border-top: 1px dashed var(--dbemby-border) !important;
      font-family: var(--dbemby-font-sans) !important;
      -webkit-font-smoothing: antialiased !important;
    }
    .dbemby-mag-bar-left {
      display: inline-flex !important;
      align-items: center !important;
      gap: 6px !important;
      flex-wrap: wrap !important;
    }
    .dbemby-mag-bar-right {
      display: inline-flex !important;
      align-items: center !important;
      gap: 6px !important;
      margin-left: auto !important;
    }
    .dbemby-mag-act {
      appearance: none !important;
      display: inline-flex !important;
      align-items: center !important;
      justify-content: center !important;
      gap: 5px !important;
      height: 26px !important;
      padding: 0 9px !important;
      border-radius: 7px !important;
      border: 1px solid var(--dbemby-input-border) !important;
      background: var(--dbemby-popover) !important;
      color: var(--dbemby-fg) !important;
      font: 500 12px/1 var(--dbemby-font-sans) !important;
      cursor: pointer !important;
      white-space: nowrap !important;
      box-shadow: var(--dbemby-edge-shadow) !important;
      transition: background-color 140ms ease, border-color 140ms ease, color 140ms ease, transform 110ms ease !important;
    }
    .dbemby-mag-act svg {
      width: 13px !important;
      height: 13px !important;
      flex: none !important;
      stroke: currentColor !important;
      stroke-width: 1.85 !important;
      stroke-linecap: round !important;
      stroke-linejoin: round !important;
      fill: none !important;
    }
    .dbemby-mag-act:hover {
      background: var(--dbemby-surface-elevated) !important;
      border-color: var(--dbemby-border-strong) !important;
      color: var(--dbemby-fg-strong) !important;
    }
    .dbemby-mag-act:active { transform: scale(0.97) !important; }
    .dbemby-mag-act:disabled { opacity: 0.5 !important; cursor: not-allowed !important; }
    .dbemby-mag-act.is-primary {
      background: var(--dbemby-primary) !important;
      border-color: var(--dbemby-primary) !important;
      color: var(--dbemby-primary-fg) !important;
      box-shadow: var(--dbemby-shadow-xs), inset 0 1px 0 var(--dbemby-inset-highlight) !important;
    }
    .dbemby-mag-act.is-primary:hover {
      background: var(--dbemby-primary-hover) !important;
      border-color: var(--dbemby-primary-hover) !important;
      color: var(--dbemby-primary-fg) !important;
    }
    .dbemby-mag-act.is-emby {
      background: rgba(82, 181, 75, 0.12) !important;
      border-color: rgba(82, 181, 75, 0.42) !important;
      color: #2f8b28 !important;
    }
    .dbemby-mag-act.is-emby:hover {
      background: #52b54b !important;
      border-color: #52b54b !important;
      color: #ffffff !important;
    }
    .dbemby-mag-act.is-ghost {
      border-color: transparent !important;
      background: transparent !important;
      box-shadow: none !important;
      color: var(--dbemby-muted-fg) !important;
      padding: 0 7px !important;
    }
    .dbemby-mag-act.is-ghost:hover {
      background: var(--dbemby-accent) !important;
      color: var(--dbemby-fg-strong) !important;
    }
    .dbemby-mag-act.is-copied {
      border-color: var(--dbemby-success-border) !important;
      background: var(--dbemby-success-bg) !important;
      color: var(--dbemby-success-fg) !important;
    }
    .dbemby-mag-dest {
      font: 400 11px/1.2 var(--dbemby-font-mono) !important;
      color: var(--dbemby-subtle-fg) !important;
      white-space: nowrap !important;
      max-width: 240px !important;
      overflow: hidden !important;
      text-overflow: ellipsis !important;
    }

    /* 6-Site Magnet Aggregator Panel (Detail Page) */
    #dbemby-agg-panel {
      margin: 14px 0 18px !important;
      border: 1px solid var(--dbemby-border) !important;
      border-radius: 12px !important;
      background: var(--dbemby-popover) !important;
      color: var(--dbemby-fg) !important;
      box-shadow: var(--dbemby-shadow-xs) !important;
      overflow: hidden !important;
      font-family: var(--dbemby-font-sans) !important;
      -webkit-font-smoothing: antialiased !important;
    }
    .dbemby-agg-head {
      display: flex !important;
      align-items: center !important;
      justify-content: space-between !important;
      gap: 8px !important;
      flex-wrap: wrap !important;
      padding: 8px 12px !important;
      background: var(--dbemby-surface) !important;
      border-bottom: 1px solid var(--dbemby-border) !important;
    }
    #dbemby-agg-panel.is-collapsed .dbemby-agg-head {
      border-bottom-color: transparent !important;
    }
    .dbemby-agg-head-left {
      display: inline-flex !important;
      align-items: center !important;
      gap: 7px !important;
      flex-wrap: wrap !important;
      min-width: 0 !important;
    }
    .dbemby-agg-title {
      font: 600 13px/1.2 var(--dbemby-font-sans) !important;
      color: var(--dbemby-fg-strong) !important;
      letter-spacing: -0.01em !important;
    }
    .dbemby-agg-stat {
      font: 400 11.5px/1.2 var(--dbemby-font-mono) !important;
      color: var(--dbemby-muted-fg) !important;
    }
    .dbemby-agg-head-right {
      display: inline-flex !important;
      align-items: center !important;
      gap: 5px !important;
      flex-wrap: wrap !important;
      margin-left: auto !important;
    }
    .dbemby-agg-body {
      padding: 8px 10px 10px !important;
      display: flex !important;
      flex-direction: column !important;
      gap: 7px !important;
    }
    .dbemby-agg-body[hidden] {
      display: none !important;
    }
    .dbemby-agg-sites {
      display: flex !important;
      align-items: center !important;
      gap: 5px !important;
      flex-wrap: wrap !important;
    }
    .dbemby-agg-site-pill {
      appearance: none !important;
      display: inline-flex !important;
      align-items: center !important;
      gap: 4px !important;
      height: 21px !important;
      padding: 0 7px !important;
      border-radius: 999px !important;
      border: 1px solid var(--dbemby-border) !important;
      background: var(--dbemby-surface) !important;
      color: var(--dbemby-muted-fg) !important;
      font: 500 11px/1 var(--dbemby-font-sans) !important;
      cursor: pointer !important;
      transition: background-color 140ms ease, border-color 140ms ease, color 140ms ease !important;
    }
    .dbemby-agg-site-pill:hover {
      border-color: var(--dbemby-border-strong) !important;
      color: var(--dbemby-fg-strong) !important;
    }
    .dbemby-agg-site-pill.is-active {
      background: var(--dbemby-primary) !important;
      border-color: var(--dbemby-primary) !important;
      color: var(--dbemby-primary-fg) !important;
    }
    .dbemby-agg-site-dot {
      width: 6px !important;
      height: 6px !important;
      border-radius: 999px !important;
      background: var(--dbemby-subtle-fg) !important;
      flex: none !important;
    }
    .dbemby-agg-site-pill.is-ok .dbemby-agg-site-dot { background: var(--dbemby-success) !important; }
    .dbemby-agg-site-pill.is-loading .dbemby-agg-site-dot {
      background: var(--dbemby-info) !important;
      animation: dbemby-dot-breathe 1.1s ease-in-out infinite !important;
    }
    .dbemby-agg-site-pill.is-error .dbemby-agg-site-dot { background: var(--dbemby-danger) !important; }
    .dbemby-agg-site-pill.is-partial .dbemby-agg-site-dot { background: var(--dbemby-warning) !important; }
    .dbemby-agg-site-pill.is-active .dbemby-agg-site-dot { background: var(--dbemby-primary-fg) !important; }
    .dbemby-agg-site-cnt {
      font-family: var(--dbemby-font-mono) !important;
      font-size: 11px !important;
      opacity: 0.85 !important;
    }
    .dbemby-agg-toolbar {
      display: flex !important;
      align-items: center !important;
      justify-content: space-between !important;
      gap: 8px !important;
      flex-wrap: wrap !important;
    }
    .dbemby-agg-controls {
      display: inline-flex !important;
      align-items: center !important;
      gap: 6px !important;
      flex-wrap: wrap !important;
    }
    .dbemby-agg-chip {
      appearance: none !important;
      height: 23px !important;
      padding: 0 8px !important;
      border-radius: 6px !important;
      border: 1px solid var(--dbemby-border) !important;
      background: var(--dbemby-popover) !important;
      color: var(--dbemby-muted-fg) !important;
      font: 500 11px/1 var(--dbemby-font-sans) !important;
      cursor: pointer !important;
      transition: background-color 140ms ease, border-color 140ms ease, color 140ms ease !important;
    }
    .dbemby-agg-chip:hover {
      border-color: var(--dbemby-border-strong) !important;
      color: var(--dbemby-fg-strong) !important;
    }
    .dbemby-agg-chip.is-active {
      background: var(--dbemby-primary) !important;
      border-color: var(--dbemby-primary) !important;
      color: var(--dbemby-primary-fg) !important;
    }
    .dbemby-agg-search {
      height: 24px !important;
      max-width: 190px !important;
      padding: 0 8px !important;
      font-size: 11.5px !important;
    }
    .dbemby-agg-list {
      display: flex !important;
      flex-direction: column !important;
      gap: 0 !important;
      border: 1px solid var(--dbemby-border) !important;
      border-radius: 9px !important;
      background: var(--dbemby-popover) !important;
      max-height: 660px !important;
      overflow-y: auto !important;
      scrollbar-width: thin !important;
      scrollbar-color: var(--dbemby-border-strong) transparent !important;
    }
    .dbemby-agg-item {
      border: 0 !important;
      border-bottom: 1px solid var(--dbemby-border) !important;
      border-radius: 0 !important;
      background: transparent !important;
      padding: 6px 10px !important;
      display: flex !important;
      flex-direction: row !important;
      align-items: center !important;
      justify-content: space-between !important;
      gap: 10px !important;
      transition: background-color 120ms ease !important;
    }
    .dbemby-agg-item:last-child {
      border-bottom: 0 !important;
    }
    .dbemby-agg-item:hover {
      background: var(--dbemby-surface) !important;
    }
    .dbemby-agg-main {
      flex: 1 1 auto !important;
      min-width: 0 !important;
      display: flex !important;
      flex-direction: column !important;
      gap: 3px !important;
    }
    .dbemby-agg-item-title {
      font: 500 12.5px/1.3 var(--dbemby-font-sans) !important;
      color: var(--dbemby-fg-strong) !important;
      white-space: nowrap !important;
      overflow: hidden !important;
      text-overflow: ellipsis !important;
    }
    .dbemby-agg-item-meta {
      display: flex !important;
      align-items: center !important;
      gap: 4px !important;
      flex-wrap: wrap !important;
      font-size: 11px !important;
      line-height: 1.2 !important;
      color: var(--dbemby-muted-fg) !important;
    }
    .dbemby-agg-item-meta .dbemby-badge {
      height: 17px !important;
      padding: 0 5px !important;
      font-size: 10px !important;
      border-radius: 4px !important;
    }
    .dbemby-agg-item-meta .dbemby-magnet-meta-text {
      font-size: 11px !important;
    }
    .dbemby-agg-src {
      display: inline-flex !important;
      align-items: center !important;
      height: 17px !important;
      padding: 0 5px !important;
      border-radius: 4px !important;
      border: 1px solid var(--dbemby-info-border) !important;
      background: var(--dbemby-info-bg) !important;
      color: var(--dbemby-info-fg) !important;
      font: 500 10px/1 var(--dbemby-font-sans) !important;
      text-decoration: none !important;
    }
    .dbemby-agg-src.is-native {
      border-color: var(--dbemby-success-border) !important;
      background: var(--dbemby-success-bg) !important;
      color: var(--dbemby-success-fg) !important;
    }
    .dbemby-agg-actions {
      display: inline-flex !important;
      align-items: center !important;
      gap: 4px !important;
      flex: none !important;
    }
    .dbemby-agg-actions .dbemby-mag-act {
      height: 24px !important;
      padding: 0 8px !important;
      font-size: 11.5px !important;
      border-radius: 6px !important;
      gap: 4px !important;
    }
    .dbemby-agg-actions .dbemby-mag-act svg {
      width: 12px !important;
      height: 12px !important;
    }
    .dbemby-agg-actions .dbemby-mag-act.is-icon-only {
      width: 24px !important;
      padding: 0 !important;
    }
    @media (max-width: 760px) {
      .dbemby-agg-item {
        flex-direction: column !important;
        align-items: stretch !important;
        gap: 6px !important;
      }
      .dbemby-agg-item-title {
        white-space: normal !important;
      }
      .dbemby-agg-actions {
        justify-content: flex-start !important;
      }
    }
    .dbemby-agg-empty {
      padding: 16px 8px !important;
      text-align: center !important;
      font-size: 12.5px !important;
      color: var(--dbemby-muted-fg) !important;
    }

    /* Customizable JavDB List Card Grid & Floating Layout Popover */
    html.dbemby-list-layout body > section.section > .container,
    html.dbemby-list-layout body > section > div.container {
      width: var(--dbemby-page-width, 94%) !important;
      max-width: none !important;
      margin-left: auto !important;
      margin-right: auto !important;
      box-sizing: border-box !important;
    }
    html.dbemby-list-layout .movie-list:not(#recommend-container),
    html.dbemby-list-layout .movies,
    html.dbemby-list-layout .grid {
      display: grid !important;
      grid-template-columns: repeat(var(--dbemby-card-columns, 4), minmax(0, 1fr)) !important;
      gap: 16px 12px !important;
      align-items: stretch !important;
      width: 100% !important;
      box-sizing: border-box !important;
    }
    @media (max-width: 1080px) {
      html.dbemby-list-layout .movie-list:not(#recommend-container),
      html.dbemby-list-layout .movies,
      html.dbemby-list-layout .grid {
        grid-template-columns: repeat(min(var(--dbemby-card-columns, 4), 3), minmax(0, 1fr)) !important;
      }
    }
    @media (max-width: 680px) {
      html.dbemby-list-layout .movie-list:not(#recommend-container),
      html.dbemby-list-layout .movies,
      html.dbemby-list-layout .grid {
        grid-template-columns: repeat(min(var(--dbemby-card-columns, 4), 2), minmax(0, 1fr)) !important;
        gap: 10px 8px !important;
      }
    }
    html.dbemby-list-layout .movie-list:not(#recommend-container) > .item,
    html.dbemby-list-layout .movies > .item,
    html.dbemby-list-layout .grid > .item {
      width: auto !important;
      min-width: 0 !important;
      margin: 0 !important;
      height: 100% !important;
      display: flex !important;
      flex-direction: column !important;
    }
    html.dbemby-list-layout .movie-list:not(#recommend-container) > .item > a.box,
    html.dbemby-list-layout .movies > .item > a.box,
    html.dbemby-list-layout .grid > .item > a.box {
      display: flex !important;
      flex-direction: column !important;
      flex: 1 1 auto !important;
      height: 100% !important;
      width: 100% !important;
      padding: 0 0 8px 0 !important;
      margin: 0 !important;
      overflow: hidden !important;
      border-radius: 10px !important;
      box-sizing: border-box !important;
    }
    html.dbemby-list-layout .movie-list:not(#recommend-container) > .item .cover,
    html.dbemby-list-layout .movies > .item .cover,
    html.dbemby-list-layout .grid > .item .cover {
      width: 100% !important;
      height: auto !important;
      aspect-ratio: 800 / 538 !important;
      overflow: hidden !important;
      position: relative !important;
      margin: 0 !important;
      padding: 0 !important;
      flex: none !important;
    }
    html.dbemby-list-layout.dbemby-list-portrait .movie-list:not(#recommend-container) > .item .cover,
    html.dbemby-list-layout.dbemby-list-portrait .movies > .item .cover,
    html.dbemby-list-layout.dbemby-list-portrait .grid > .item .cover {
      aspect-ratio: 380 / 538 !important;
    }
    html.dbemby-list-layout .movie-list:not(#recommend-container) > .item .cover img,
    html.dbemby-list-layout .movies > .item .cover img,
    html.dbemby-list-layout .grid > .item .cover img {
      width: 100% !important;
      height: 100% !important;
      max-width: none !important;
      max-height: none !important;
      object-fit: cover !important;
      object-position: center center !important;
      display: block !important;
      transition: transform 220ms ease !important;
    }
    html.dbemby-list-layout.dbemby-list-portrait .movie-list:not(#recommend-container) > .item .cover img,
    html.dbemby-list-layout.dbemby-list-portrait .movies > .item .cover img,
    html.dbemby-list-layout.dbemby-list-portrait .grid > .item .cover img {
      object-position: right center !important;
    }
    html.dbemby-list-layout .movie-list:not(#recommend-container) > .item:hover .cover img,
    html.dbemby-list-layout .movies > .item:hover .cover img,
    html.dbemby-list-layout .grid > .item:hover .cover img {
      transform: scale(1.03) !important;
    }
    html.dbemby-list-layout .movie-list:not(#recommend-container) > .item .video-title,
    html.dbemby-list-layout .movies > .item .video-title,
    html.dbemby-list-layout .grid > .item .video-title {
      white-space: normal !important;
      word-break: break-word !important;
      overflow-wrap: anywhere !important;
      display: -webkit-box !important;
      -webkit-box-orient: vertical !important;
      -webkit-line-clamp: var(--dbemby-card-title-lines, 3) !important;
      line-clamp: var(--dbemby-card-title-lines, 3) !important;
      overflow: hidden !important;
      text-overflow: ellipsis !important;
      height: auto !important;
      max-height: none !important;
      padding: 8px 10px 4px !important;
      margin: 0 !important;
      font-size: 14px !important;
      line-height: 1.48 !important;
    }
    html.dbemby-list-layout.dbemby-list-title-full .movie-list:not(#recommend-container) > .item .video-title,
    html.dbemby-list-layout.dbemby-list-title-full .movies > .item .video-title,
    html.dbemby-list-layout.dbemby-list-title-full .grid > .item .video-title {
      display: block !important;
      -webkit-line-clamp: unset !important;
      line-clamp: unset !important;
      overflow: visible !important;
    }
    html.dbemby-list-layout .movie-list:not(#recommend-container) > .item .score,
    html.dbemby-list-layout .movie-list:not(#recommend-container) > .item .meta,
    html.dbemby-list-layout .movies > .item .score,
    html.dbemby-list-layout .movies > .item .meta,
    html.dbemby-list-layout .grid > .item .score,
    html.dbemby-list-layout .grid > .item .meta {
      padding: 2px 10px !important;
      margin: 0 !important;
    }
    html.dbemby-list-layout .movie-list:not(#recommend-container) > .item .tags,
    html.dbemby-list-layout .movies > .item .tags,
    html.dbemby-list-layout .grid > .item .tags {
      padding: 6px 10px 0 !important;
      margin: auto 0 0 !important;
      display: flex !important;
      flex-wrap: wrap !important;
      align-items: center !important;
      gap: 4px !important;
    }

    #dbemby-list-dock {
      position: fixed !important;
      right: 20px !important;
      bottom: 20px !important;
      z-index: 2147482998 !important;
      display: inline-flex !important;
      align-items: center !important;
      gap: 4px !important;
      padding: 6px !important;
      background: var(--dbemby-popover-glass) !important;
      color: var(--dbemby-fg) !important;
      border: 1px solid var(--dbemby-border) !important;
      border-radius: 15px !important;
      box-shadow: var(--dbemby-shadow-dock) !important;
      backdrop-filter: blur(14px) saturate(150%) !important;
      -webkit-backdrop-filter: blur(14px) saturate(150%) !important;
      font-family: var(--dbemby-font-sans) !important;
      -webkit-font-smoothing: antialiased !important;
    }
    #dbemby-layout-popover {
      position: fixed !important;
      right: 20px !important;
      bottom: 76px !important;
      z-index: 2147483000 !important;
      width: 312px !important;
      max-width: calc(100vw - 32px) !important;
      background: var(--dbemby-popover-glass) !important;
      color: var(--dbemby-fg) !important;
      border: 1px solid var(--dbemby-border-strong) !important;
      border-radius: 14px !important;
      box-shadow: var(--dbemby-shadow-modal) !important;
      backdrop-filter: blur(16px) saturate(160%) !important;
      -webkit-backdrop-filter: blur(16px) saturate(160%) !important;
      padding: 13px 14px !important;
      display: flex !important;
      flex-direction: column !important;
      gap: 11px !important;
      font-family: var(--dbemby-font-sans) !important;
      -webkit-font-smoothing: antialiased !important;
      animation: dbemby-popup-in 160ms cubic-bezier(0.22, 1, 0.36, 1) !important;
    }
    #dbemby-layout-popover[hidden] {
      display: none !important;
    }
    .dbemby-lp-head {
      display: flex !important;
      align-items: center !important;
      justify-content: space-between !important;
      gap: 8px !important;
      padding-bottom: 9px !important;
      border-bottom: 1px solid var(--dbemby-border) !important;
    }
    .dbemby-lp-title {
      font: 600 13.5px/1.2 var(--dbemby-font-sans) !important;
      color: var(--dbemby-fg-strong) !important;
    }
    .dbemby-lp-head-actions {
      display: inline-flex !important;
      align-items: center !important;
      gap: 8px !important;
    }
    .dbemby-lp-switch {
      display: inline-flex !important;
      align-items: center !important;
      gap: 5px !important;
      font-size: 12px !important;
      font-weight: 500 !important;
      color: var(--dbemby-fg) !important;
      cursor: pointer !important;
      user-select: none !important;
    }
    .dbemby-lp-switch input[type="checkbox"] {
      width: 15px !important;
      height: 15px !important;
      margin: 0 !important;
      accent-color: var(--dbemby-primary) !important;
      cursor: pointer !important;
    }
    .dbemby-lp-row {
      display: flex !important;
      flex-direction: column !important;
      gap: 6px !important;
    }
    .dbemby-lp-row.is-disabled {
      opacity: 0.45 !important;
      pointer-events: none !important;
    }
    .dbemby-lp-label {
      display: flex !important;
      align-items: center !important;
      justify-content: space-between !important;
      gap: 8px !important;
      font-size: 12px !important;
      font-weight: 500 !important;
      color: var(--dbemby-fg) !important;
    }
    .dbemby-lp-val {
      font: 600 12px/1 var(--dbemby-font-mono) !important;
      color: var(--dbemby-fg-strong) !important;
    }
    .dbemby-lp-range {
      width: 100% !important;
      margin: 0 !important;
      accent-color: var(--dbemby-primary) !important;
      cursor: pointer !important;
    }
    .dbemby-lp-seg {
      display: grid !important;
      grid-auto-flow: column !important;
      grid-auto-columns: 1fr !important;
      gap: 3px !important;
      padding: 3px !important;
      border-radius: 8px !important;
      background: var(--dbemby-muted) !important;
      border: 1px solid var(--dbemby-border) !important;
    }
    .dbemby-lp-seg-btn {
      appearance: none !important;
      height: 26px !important;
      padding: 0 6px !important;
      border: 0 !important;
      border-radius: 6px !important;
      background: transparent !important;
      color: var(--dbemby-muted-fg) !important;
      font: 500 12px/1 var(--dbemby-font-sans) !important;
      cursor: pointer !important;
      transition: background-color 140ms ease, color 140ms ease, box-shadow 140ms ease !important;
    }
    .dbemby-lp-seg-btn:hover { color: var(--dbemby-fg-strong) !important; }
    .dbemby-lp-seg-btn.is-active {
      background: var(--dbemby-popover) !important;
      color: var(--dbemby-fg-strong) !important;
      box-shadow: var(--dbemby-shadow-xs) !important;
    }

    .dbemby-native-magnets-hidden {
      display: none !important;
    }

    /* Hide JavDB list card score row */
    html.dbemby-hide-score .movie-list .item .score,
    html.dbemby-hide-score .movies .item .score,
    html.dbemby-hide-score .grid .item .score {
      display: none !important;
    }

    /* Prominent "已入库" Cover Corner Badge */
    .movie-list .item,
    .movies .item,
    .grid .item {
      contain: layout style;
    }
    .dbemby-rel-host {
      position: relative !important;
    }
    .movie-list .item .cover,
    .movies .item .cover,
    .grid .item .cover,
    .column-video-cover {
      position: relative !important;
    }
    .dbemby-lib-badge {
      position: absolute !important;
      top: 8px !important;
      right: 8px !important;
      z-index: 8 !important;
      display: inline-flex !important;
      align-items: center !important;
      gap: 4px !important;
      height: 24px !important;
      padding: 0 9px 0 7px !important;
      border-radius: 999px !important;
      border: 1px solid rgba(255, 255, 255, 0.3) !important;
      background: rgba(16, 185, 129, 0.95) !important;
      color: #ffffff !important;
      font: 600 11.5px/1 var(--dbemby-font-sans) !important;
      letter-spacing: 0.01em !important;
      box-shadow: 0 3px 10px rgba(0, 0, 0, 0.24) !important;
      cursor: pointer !important;
      user-select: none !important;
      transition: transform 140ms ease, background-color 140ms ease !important;
    }
    .dbemby-lib-badge:hover {
      background: #059669 !important;
      transform: scale(1.04) !important;
    }
    .dbemby-lib-badge svg {
      width: 13px !important;
      height: 13px !important;
      flex: none !important;
      stroke: currentColor !important;
      stroke-width: 2.6 !important;
      stroke-linecap: round !important;
      stroke-linejoin: round !important;
      fill: none !important;
    }

    /* Title Translation (Detail Page & List Cards) */
    .dbemby-trans-btn {
      appearance: none !important;
      display: inline-flex !important;
      align-items: center !important;
      justify-content: center !important;
      gap: 4px !important;
      height: 24px !important;
      padding: 0 8px !important;
      margin-left: 8px !important;
      vertical-align: middle !important;
      border-radius: 6px !important;
      border: 1px solid var(--dbemby-input-border) !important;
      background: var(--dbemby-surface) !important;
      color: var(--dbemby-fg) !important;
      font: 500 11.5px/1 var(--dbemby-font-sans) !important;
      cursor: pointer !important;
      transition: background-color 140ms ease, border-color 140ms ease, color 140ms ease !important;
    }
    .dbemby-trans-btn svg {
      width: 13px !important;
      height: 13px !important;
      stroke: currentColor !important;
      stroke-width: 1.85 !important;
      stroke-linecap: round !important;
      stroke-linejoin: round !important;
      fill: none !important;
    }
    .dbemby-trans-btn:hover {
      border-color: var(--dbemby-border-strong) !important;
      background: var(--dbemby-popover) !important;
      color: var(--dbemby-fg-strong) !important;
    }
    .dbemby-trans-btn.is-active {
      background: var(--dbemby-primary) !important;
      border-color: var(--dbemby-primary) !important;
      color: var(--dbemby-primary-fg) !important;
    }
    .dbemby-trans-btn:disabled {
      opacity: 0.55 !important;
      cursor: wait !important;
    }
    .dbemby-title-trans {
      display: flex !important;
      flex-direction: column !important;
      gap: 8px !important;
      margin: 6px 0 12px !important;
      padding: 9px 12px !important;
      border-radius: 8px !important;
      border: 1px solid var(--dbemby-border) !important;
      border-left: 3px solid var(--dbemby-primary) !important;
      background: var(--dbemby-surface) !important;
      color: var(--dbemby-fg-strong) !important;
      font: 500 14px/1.48 var(--dbemby-font-sans) !important;
    }
    .dbemby-title-trans-main {
      display: flex !important;
      align-items: flex-start !important;
      justify-content: space-between !important;
      gap: 10px !important;
    }
    .dbemby-word-glosses {
      display: flex !important;
      align-items: center !important;
      flex-wrap: wrap !important;
      gap: 6px !important;
      padding-top: 7px !important;
      border-top: 1px dashed var(--dbemby-border) !important;
    }
    .dbemby-word-glosses[hidden] {
      display: none !important;
    }
    .dbemby-word-chip {
      display: inline-flex !important;
      align-items: center !important;
      gap: 5px !important;
      padding: 3px 8px !important;
      border-radius: 6px !important;
      border: 1px solid var(--dbemby-border) !important;
      background: var(--dbemby-popover) !important;
      font: 400 12px/1.3 var(--dbemby-font-sans) !important;
      color: var(--dbemby-muted-fg) !important;
    }
    .dbemby-word-chip.is-picked {
      border-color: var(--dbemby-primary) !important;
      background: var(--dbemby-surface-elevated) !important;
    }
    .dbemby-word-jp {
      font-weight: 600 !important;
      color: var(--dbemby-fg-strong) !important;
    }
    .dbemby-word-sep {
      opacity: 0.45 !important;
      font-size: 11px !important;
    }
    .dbemby-word-zh {
      color: var(--dbemby-fg) !important;
    }
    .dbemby-title-trans[hidden] {
      display: none !important;
    }
    .dbemby-title-trans-text {
      flex: 1 1 auto !important;
      min-width: 0 !important;
      overflow-wrap: anywhere !important;
    }
    .dbemby-title-trans.is-error .dbemby-title-trans-text {
      color: var(--dbemby-danger-fg) !important;
      font-weight: 400 !important;
      font-size: 12.5px !important;
    }
    .dbemby-title-trans-meta {
      display: inline-flex !important;
      align-items: center !important;
      gap: 6px !important;
      flex: none !important;
      margin-top: 1px !important;
    }
    .dbemby-card-btn-trans {
      font: 600 11.5px/1 var(--dbemby-font-sans) !important;
      width: 28px !important;
      min-width: 28px !important;
      height: 28px !important;
      border: 1px solid transparent !important;
      border-radius: 7px !important;
    }
    .dbemby-card-btn-trans.is-translated {
      color: var(--dbemby-fg-strong) !important;
      background: var(--dbemby-muted-strong) !important;
      border-color: var(--dbemby-border-strong) !important;
      opacity: 1 !important;
    }
    .dbemby-orig-title-span[hidden],
    .dbemby-card-trans-span[hidden] {
      display: none !important;
    }

    /* ---- v1.3.0: List filter hidden states, Favorite Actor Badge, HD Cover Hover Preview ---- */
    .dbemby-card-hidden-lib,
    .dbemby-card-hidden-blocked {
      display: none !important;
    }
    .movie-list .item.dbemby-card-has-fav > a.box,
    .movies .item.dbemby-card-has-fav > a.box,
    .grid .item.dbemby-card-has-fav > a.box {
      box-shadow: 0 0 0 1.5px rgba(245, 158, 11, 0.55), 0 6px 18px rgba(245, 158, 11, 0.12) !important;
    }
    .dbemby-fav-actor-badge {
      position: absolute !important;
      top: 8px !important;
      left: 8px !important;
      z-index: 6 !important;
      display: inline-flex !important;
      align-items: center !important;
      gap: 4px !important;
      max-width: calc(100% - 92px) !important;
      padding: 3px 8px !important;
      border-radius: 999px !important;
      background: rgba(180, 83, 9, 0.93) !important;
      color: #fffbeb !important;
      border: 1px solid rgba(253, 230, 138, 0.48) !important;
      box-shadow: 0 3px 10px rgba(0, 0, 0, 0.22) !important;
      font: 600 11px/1.15 var(--dbemby-font-sans) !important;
      white-space: nowrap !important;
      overflow: hidden !important;
      text-overflow: ellipsis !important;
      pointer-events: none !important;
    }
    .dbemby-fav-actor-badge svg {
      width: 11px !important;
      height: 11px !important;
      fill: #fde68a !important;
      stroke: none !important;
      flex: none !important;
    }
    .dbemby-cover-hover-preview {
      position: fixed !important;
      left: 0 !important;
      top: 0 !important;
      z-index: 2147483640 !important;
      pointer-events: none !important;
      will-change: transform !important;
      max-width: min(560px, 46vw) !important;
      background: var(--dbemby-popover) !important;
      border: 1px solid var(--dbemby-border-strong) !important;
      border-radius: 12px !important;
      box-shadow: 0 22px 56px rgba(0, 0, 0, 0.34), 0 4px 12px rgba(0, 0, 0, 0.14) !important;
      overflow: hidden !important;
      transition: opacity 0.12s ease !important;
    }
    .dbemby-cover-hover-preview[hidden] {
      display: none !important;
    }
    .dbemby-cover-hover-preview img {
      display: block !important;
      width: 100% !important;
      max-height: min(460px, 76vh) !important;
      object-fit: contain !important;
      background: #0a0a0a !important;
    }
    .dbemby-cover-hover-caption {
      display: flex !important;
      align-items: center !important;
      gap: 8px !important;
      padding: 7px 11px !important;
      font: 500 12px/1.35 var(--dbemby-font-sans) !important;
      color: var(--dbemby-fg) !important;
      border-top: 1px solid var(--dbemby-border) !important;
      background: var(--dbemby-surface) !important;
    }
    .dbemby-cover-hover-code {
      font: 600 11.5px/1 var(--dbemby-font-mono) !important;
      color: var(--dbemby-fg-strong) !important;
      flex: none !important;
    }
    .dbemby-cover-hover-title {
      overflow: hidden !important;
      text-overflow: ellipsis !important;
      white-space: nowrap !important;
      color: var(--dbemby-muted-fg) !important;
      flex: 1 1 auto !important;
      min-width: 0 !important;
    }
    .dbemby-lp-toggles {
      display: flex !important;
      flex-direction: column !important;
      gap: 7px !important;
      padding-top: 8px !important;
      border-top: 1px solid var(--dbemby-border) !important;
    }
    .dbemby-lp-toggle-row {
      display: flex !important;
      align-items: center !important;
      justify-content: space-between !important;
      gap: 10px !important;
      font: 400 12px/1.3 var(--dbemby-font-sans) !important;
      color: var(--dbemby-fg) !important;
    }
    .dbemby-lp-actors-foot {
      display: flex !important;
      align-items: center !important;
      justify-content: space-between !important;
      gap: 8px !important;
      padding-top: 8px !important;
      border-top: 1px solid var(--dbemby-border) !important;
      font: 400 11.5px/1.3 var(--dbemby-font-sans) !important;
      color: var(--dbemby-muted-fg) !important;
    }
    .dbemby-lp-actors-foot a {
      color: var(--dbemby-fg-strong) !important;
      text-decoration: underline !important;
      text-underline-offset: 2px !important;
    }

    /* ---- v1.3.0: Detail Actress Quick Profile Strip & Popover Card ---- */
    .dbemby-actor-strip {
      display: flex !important;
      flex-wrap: wrap !important;
      gap: 7px !important;
      margin-top: 8px !important;
      padding-top: 8px !important;
      border-top: 1px dashed var(--dbemby-border) !important;
      width: 100% !important;
    }
    .dbemby-actor-chip {
      display: inline-flex !important;
      align-items: center !important;
      gap: 7px !important;
      padding: 4px 9px 4px 5px !important;
      border-radius: 999px !important;
      border: 1px solid var(--dbemby-border) !important;
      background: var(--dbemby-surface) !important;
      color: var(--dbemby-fg) !important;
      font: 400 12px/1.2 var(--dbemby-font-sans) !important;
      cursor: pointer !important;
      transition: border-color 0.14s ease, background 0.14s ease, transform 0.12s ease !important;
    }
    .dbemby-actor-chip:hover {
      border-color: var(--dbemby-border-strong) !important;
      background: var(--dbemby-muted) !important;
      transform: translateY(-1px) !important;
    }
    .dbemby-actor-chip.is-favorite {
      border-color: var(--dbemby-warning-border) !important;
      background: var(--dbemby-warning-bg) !important;
      color: var(--dbemby-warning-fg) !important;
    }
    .dbemby-actor-chip.is-blocked {
      opacity: 0.62 !important;
      text-decoration: line-through !important;
      border-color: var(--dbemby-danger-border) !important;
      background: var(--dbemby-danger-bg) !important;
      color: var(--dbemby-danger-fg) !important;
    }
    .dbemby-actor-avatar-sm {
      width: 24px !important;
      height: 24px !important;
      border-radius: 50% !important;
      object-fit: cover !important;
      background: var(--dbemby-muted-strong) !important;
      flex: none !important;
    }
    .dbemby-actor-avatar-fallback {
      width: 24px !important;
      height: 24px !important;
      border-radius: 50% !important;
      display: inline-flex !important;
      align-items: center !important;
      justify-content: center !important;
      background: var(--dbemby-muted-strong) !important;
      color: var(--dbemby-muted-fg) !important;
      font: 600 11px/1 var(--dbemby-font-sans) !important;
      flex: none !important;
    }
    .dbemby-actor-chip-name {
      font-weight: 600 !important;
      color: var(--dbemby-fg-strong) !important;
    }
    .dbemby-actor-chip.is-favorite .dbemby-actor-chip-name {
      color: var(--dbemby-warning-fg) !important;
    }
    .dbemby-actor-chip-meta {
      font-size: 11px !important;
      color: var(--dbemby-muted-fg) !important;
    }
    .dbemby-actor-link-fav {
      color: var(--dbemby-warning-fg) !important;
      font-weight: 600 !important;
    }
    .dbemby-actor-link-blocked {
      opacity: 0.55 !important;
      text-decoration: line-through !important;
    }
    .dbemby-actor-popover {
      position: fixed !important;
      z-index: 2147483641 !important;
      width: min(350px, calc(100vw - 24px)) !important;
      background: var(--dbemby-popover) !important;
      color: var(--dbemby-fg) !important;
      border: 1px solid var(--dbemby-border-strong) !important;
      border-radius: 13px !important;
      box-shadow: var(--dbemby-shadow-modal) !important;
      padding: 13px !important;
      font-family: var(--dbemby-font-sans) !important;
    }
    .dbemby-actor-popover[hidden] {
      display: none !important;
    }
    .dbemby-ap-top {
      display: flex !important;
      align-items: flex-start !important;
      gap: 12px !important;
    }
    .dbemby-ap-avatar {
      width: 68px !important;
      height: 68px !important;
      border-radius: 10px !important;
      object-fit: cover !important;
      border: 1px solid var(--dbemby-border) !important;
      background: var(--dbemby-surface) !important;
      flex: none !important;
    }
    .dbemby-ap-info {
      flex: 1 1 auto !important;
      min-width: 0 !important;
    }
    .dbemby-ap-head {
      display: flex !important;
      align-items: center !important;
      justify-content: space-between !important;
      gap: 6px !important;
      margin-bottom: 4px !important;
    }
    .dbemby-ap-name {
      font: 600 14.5px/1.25 var(--dbemby-font-sans) !important;
      color: var(--dbemby-fg-strong) !important;
      overflow: hidden !important;
      text-overflow: ellipsis !important;
      white-space: nowrap !important;
    }
    .dbemby-ap-close {
      background: transparent !important;
      border: 0 !important;
      color: var(--dbemby-muted-fg) !important;
      cursor: pointer !important;
      width: 24px !important;
      height: 24px !important;
      border-radius: 6px !important;
      display: inline-flex !important;
      align-items: center !important;
      justify-content: center !important;
      flex: none !important;
    }
    .dbemby-ap-close:hover {
      background: var(--dbemby-muted) !important;
      color: var(--dbemby-fg-strong) !important;
    }
    .dbemby-ap-close svg {
      width: 14px !important;
      height: 14px !important;
      fill: none !important;
      stroke: currentColor !important;
      stroke-width: 2 !important;
    }
    .dbemby-ap-grid {
      display: grid !important;
      grid-template-columns: auto 1fr !important;
      gap: 3px 10px !important;
      margin-top: 8px !important;
      font: 400 12px/1.45 var(--dbemby-font-sans) !important;
    }
    .dbemby-ap-k {
      color: var(--dbemby-muted-fg) !important;
      white-space: nowrap !important;
    }
    .dbemby-ap-v {
      color: var(--dbemby-fg-strong) !important;
      overflow-wrap: anywhere !important;
    }
    .dbemby-ap-actions {
      display: flex !important;
      align-items: center !important;
      flex-wrap: wrap !important;
      gap: 6px !important;
      margin-top: 11px !important;
      padding-top: 9px !important;
      border-top: 1px solid var(--dbemby-border) !important;
    }
    .dbemby-ap-btn {
      display: inline-flex !important;
      align-items: center !important;
      gap: 5px !important;
      height: 28px !important;
      padding: 0 10px !important;
      border-radius: 7px !important;
      border: 1px solid var(--dbemby-border) !important;
      background: var(--dbemby-surface) !important;
      color: var(--dbemby-fg) !important;
      font: 500 12px/1 var(--dbemby-font-sans) !important;
      cursor: pointer !important;
      text-decoration: none !important;
    }
    .dbemby-ap-btn:hover {
      background: var(--dbemby-muted) !important;
      border-color: var(--dbemby-border-strong) !important;
    }
    .dbemby-ap-btn.is-fav-on {
      background: var(--dbemby-warning-bg) !important;
      border-color: var(--dbemby-warning-border) !important;
      color: var(--dbemby-warning-fg) !important;
    }
    .dbemby-ap-btn.is-blk-on {
      background: var(--dbemby-danger-bg) !important;
      border-color: var(--dbemby-danger-border) !important;
      color: var(--dbemby-danger-fg) !important;
    }
    .dbemby-ap-btn svg {
      width: 13px !important;
      height: 13px !important;
      fill: none !important;
      stroke: currentColor !important;
      stroke-width: 1.9 !important;
    }

    /* ---- v1.3.0: External Subtitles Modal ---- */
    .dbemby-sub-meta {
      display: flex !important;
      align-items: center !important;
      justify-content: space-between !important;
      flex-wrap: wrap !important;
      gap: 8px !important;
      padding: 9px 12px !important;
      border: 1px solid var(--dbemby-border) !important;
      border-radius: 9px !important;
      background: var(--dbemby-surface) !important;
      margin-bottom: 10px !important;
      font: 400 12px/1.4 var(--dbemby-font-sans) !important;
    }
    .dbemby-sub-path {
      font-family: var(--dbemby-font-mono) !important;
      font-size: 11.5px !important;
      color: var(--dbemby-fg-strong) !important;
    }
    .dbemby-sub-list {
      display: flex !important;
      flex-direction: column !important;
      border: 1px solid var(--dbemby-border) !important;
      border-radius: 9px !important;
      overflow: hidden !important;
      background: var(--dbemby-bg) !important;
    }
    .dbemby-sub-row {
      border-bottom: 1px solid var(--dbemby-border) !important;
      padding: 8px 11px !important;
    }
    .dbemby-sub-row:last-child {
      border-bottom: 0 !important;
    }
    .dbemby-sub-row-main {
      display: flex !important;
      align-items: center !important;
      justify-content: space-between !important;
      gap: 10px !important;
    }
    .dbemby-sub-row-info {
      flex: 1 1 auto !important;
      min-width: 0 !important;
      display: flex !important;
      flex-direction: column !important;
      gap: 4px !important;
    }
    .dbemby-sub-name {
      font: 500 12.5px/1.35 var(--dbemby-font-sans) !important;
      color: var(--dbemby-fg-strong) !important;
      overflow: hidden !important;
      text-overflow: ellipsis !important;
      white-space: nowrap !important;
    }
    .dbemby-sub-tags {
      display: flex !important;
      align-items: center !important;
      flex-wrap: wrap !important;
      gap: 5px !important;
    }
    .dbemby-sub-pill {
      display: inline-flex !important;
      align-items: center !important;
      padding: 1px 6px !important;
      border-radius: 999px !important;
      font: 500 10.5px/1.4 var(--dbemby-font-sans) !important;
      border: 1px solid var(--dbemby-border) !important;
      background: var(--dbemby-surface) !important;
      color: var(--dbemby-muted-fg) !important;
    }
    .dbemby-sub-pill.is-zh {
      background: var(--dbemby-success-bg) !important;
      border-color: var(--dbemby-success-border) !important;
      color: var(--dbemby-success-fg) !important;
    }
    .dbemby-sub-pill.is-src {
      background: var(--dbemby-info-bg) !important;
      border-color: var(--dbemby-info-border) !important;
      color: var(--dbemby-info-fg) !important;
    }
    .dbemby-sub-row-acts {
      display: inline-flex !important;
      align-items: center !important;
      gap: 6px !important;
      flex: none !important;
    }
    .dbemby-sub-preview-box {
      margin-top: 8px !important;
      padding: 8px 10px !important;
      border-radius: 7px !important;
      border: 1px solid var(--dbemby-border) !important;
      background: var(--dbemby-code-bg) !important;
      color: var(--dbemby-code-fg) !important;
      font: 400 11px/1.45 var(--dbemby-font-mono) !important;
      max-height: 220px !important;
      overflow: auto !important;
      white-space: pre-wrap !important;
      word-break: break-word !important;
    }

    /* ---- v1.5.0: Unify JavDB Detail Reviews (#reviews) & Lists (#lists) with Magnet Aggregator Surface ---- */
    .tabs.no-bottom {
      margin-bottom: 10px !important;
      border-bottom: 1px solid var(--dbemby-border) !important;
    }
    .tabs.no-bottom ul {
      border-bottom-color: var(--dbemby-border) !important;
      gap: 4px !important;
    }
    .tabs.no-bottom li a {
      border: 1px solid transparent !important;
      border-bottom: 2px solid transparent !important;
      border-radius: 8px 8px 0 0 !important;
      color: var(--dbemby-muted-fg) !important;
      font-weight: 500 !important;
      transition: color 0.14s ease, background 0.14s ease, border-color 0.14s ease !important;
    }
    .tabs.no-bottom li a:hover {
      color: var(--dbemby-fg-strong) !important;
      background: var(--dbemby-muted) !important;
    }
    .tabs.no-bottom li.is-active a {
      color: var(--dbemby-fg-strong) !important;
      background: var(--dbemby-popover) !important;
      border-color: var(--dbemby-border) !important;
      border-bottom-color: var(--dbemby-popover) !important;
      font-weight: 600 !important;
    }
    #reviews article.message.video-panel,
    #lists article.message.video-panel,
    #reviews .message.video-panel,
    #lists .message.video-panel {
      margin: 14px 0 18px !important;
      border: 1px solid var(--dbemby-border) !important;
      border-radius: 12px !important;
      background: var(--dbemby-popover) !important;
      color: var(--dbemby-fg) !important;
      box-shadow: var(--dbemby-shadow-xs) !important;
      overflow: hidden !important;
      font-family: var(--dbemby-font-sans) !important;
      -webkit-font-smoothing: antialiased !important;
    }
    #reviews .message-header,
    #lists .message-header {
      background: var(--dbemby-surface) !important;
      color: var(--dbemby-fg-strong) !important;
      border-bottom: 1px solid var(--dbemby-border) !important;
      padding: 9px 14px !important;
      border-radius: 0 !important;
    }
    #reviews .message-body,
    #lists .message-body {
      background: transparent !important;
      color: var(--dbemby-fg) !important;
      border: 0 !important;
      padding: 12px 14px !important;
    }
    #reviews .review-item,
    #reviews .comment-item,
    #lists .box,
    #lists .list-item {
      background: var(--dbemby-surface) !important;
      color: var(--dbemby-fg) !important;
      border: 1px solid var(--dbemby-border) !important;
      border-radius: 9px !important;
      box-shadow: none !important;
      margin-bottom: 9px !important;
      padding: 10px 12px !important;
      transition: border-color 0.14s ease, background 0.14s ease !important;
    }
    #reviews .review-item:hover,
    #lists .box:hover,
    #lists .list-item:hover {
      border-color: var(--dbemby-border-strong) !important;
      background: var(--dbemby-popover) !important;
    }
    #reviews .review-item .content,
    #reviews .review-content,
    #lists .title,
    #lists a {
      color: var(--dbemby-fg-strong) !important;
    }
    #reviews .time,
    #reviews .review-meta,
    #lists .subtitle,
    #lists .meta {
      color: var(--dbemby-muted-fg) !important;
    }

    /* ---- v1.5.3: JavDB List Page Full-Bleed Immersive Pure-Image Wall Mode ---- */
    html.dbemby-immersive,
    html.dbemby-immersive.has-navbar-fixed-top,
    html.dbemby-immersive body {
      padding-top: 0 !important;
      margin-top: 0 !important;
      overflow-x: hidden !important;
    }
    html.dbemby-immersive header,
    html.dbemby-immersive nav.navbar,
    html.dbemby-immersive #search-bar-container,
    html.dbemby-immersive #recommend-container,
    html.dbemby-immersive .main-tabs-wrap,
    html.dbemby-immersive .sub-header,
    html.dbemby-immersive .announcement,
    html.dbemby-immersive .notification,
    html.dbemby-immersive .filter-box,
    html.dbemby-immersive .actors-filter,
    html.dbemby-immersive .section-title,
    html.dbemby-immersive .breadcrumb,
    html.dbemby-immersive .hero,
    html.dbemby-immersive .tabs,
    html.dbemby-immersive .message:not(.dbemby-keep),
    html.dbemby-immersive .ad-banner,
    html.dbemby-immersive .video-list-header,
    html.dbemby-immersive .section > .container > .title,
    html.dbemby-immersive .section > .container > .subtitle,
    html.dbemby-immersive .section > .container > .columns:not(:has(.movie-list, .movies, .grid)),
    html.dbemby-immersive .section > .container > h1,
    html.dbemby-immersive .section > .container > h2,
    html.dbemby-immersive .section > .container > h3,
    html.dbemby-immersive .section > .container > p,
    html.dbemby-immersive .section > .container > .level,
    html.dbemby-immersive .section > .container > .tags:not(.actor-tags),
    html.dbemby-immersive footer,
    html.dbemby-immersive .footer {
      display: none !important;
    }

    /* v1.5.7: Collapsible Filter Panels (#tags, .actor-tags, .box.actor-filter, maker/series .tabs) in normal & immersive modes */
    html:not(.dbemby-immersive) #dbemby-tags-collapse-bar.is-immersive-only {
      display: none !important;
    }
    html.dbemby-immersive #dbemby-tags-collapse-bar {
      margin: 0 0 6px 0 !important;
      padding: 6px 10px !important;
      background: var(--dbemby-popover-glass) !important;
      backdrop-filter: blur(16px) saturate(160%) !important;
      -webkit-backdrop-filter: blur(16px) saturate(160%) !important;
    }
    html.dbemby-immersive #tags,
    html.dbemby-immersive .section > .container > .actor-tags.tags {
      display: block !important;
      margin: 0 0 8px 0 !important;
      padding: 8px 12px !important;
      border-radius: 12px !important;
      background: var(--dbemby-popover-glass) !important;
      border: 1px solid var(--dbemby-border) !important;
      backdrop-filter: blur(18px) saturate(160%) !important;
      -webkit-backdrop-filter: blur(18px) saturate(160%) !important;
      box-shadow: var(--dbemby-shadow-xs) !important;
      max-height: 44vh !important;
      overflow-y: auto !important;
    }
    html.dbemby-immersive .section > .container > .actor-tags.tags .content {
      margin: 0 !important;
    }
    html.dbemby-immersive #tags dt.tag-category {
      padding: 4px 0 !important;
      border-bottom-color: var(--dbemby-border) !important;
    }
    html.dbemby-tags-collapsed #tags,
    html.dbemby-immersive.dbemby-tags-collapsed #tags,
    html.dbemby-tags-collapsed .section > .container > .actor-tags.tags,
    html.dbemby-immersive.dbemby-tags-collapsed .section > .container > .actor-tags.tags {
      display: none !important;
    }
    /* Actors directory (/actors/censored etc.) collapsible slider filter */
    html.dbemby-actor-dir-managed .actor-filter-toolbar {
      display: none !important;
    }
    html.dbemby-actor-dir-managed.dbemby-actor-filter-collapsed .box.actor-filter {
      display: none !important;
    }
    html.dbemby-actor-dir-managed:not(.dbemby-actor-filter-collapsed) .box.actor-filter {
      display: block !important;
    }
    .dbemby-tcb-tabs {
      display: none !important;
      align-items: center !important;
      gap: 2px !important;
      padding: 2px !important;
      border-radius: 8px !important;
      background: var(--dbemby-muted) !important;
      border: 1px solid var(--dbemby-border) !important;
    }
    html.dbemby-immersive .dbemby-tcb-tabs {
      display: inline-flex !important;
    }
    .dbemby-tcb-tab {
      display: inline-flex !important;
      align-items: center !important;
      justify-content: center !important;
      height: 22px !important;
      padding: 0 8px !important;
      border-radius: 6px !important;
      font: 500 11.5px/1 var(--dbemby-font-sans) !important;
      color: var(--dbemby-muted-fg) !important;
      text-decoration: none !important;
      white-space: nowrap !important;
      transition: background 0.15s ease, color 0.15s ease !important;
    }
    .dbemby-tcb-tab:hover {
      color: var(--dbemby-fg-strong) !important;
      background: var(--dbemby-accent) !important;
    }
    .dbemby-tcb-tab.is-active {
      background: var(--dbemby-primary) !important;
      color: var(--dbemby-primary-fg) !important;
    }
    #dbemby-tags-collapse-bar {
      display: flex !important;
      align-items: center !important;
      justify-content: space-between !important;
      flex-wrap: wrap !important;
      gap: 8px 12px !important;
      margin: 0 0 12px 0 !important;
      padding: 8px 12px !important;
      border-radius: 10px !important;
      background: var(--dbemby-surface) !important;
      border: 1px solid var(--dbemby-border) !important;
      color: var(--dbemby-fg) !important;
      font-family: var(--dbemby-font-sans) !important;
      box-shadow: var(--dbemby-shadow-xs) !important;
    }
    .dbemby-tcb-left {
      display: flex !important;
      align-items: center !important;
      flex-wrap: wrap !important;
      gap: 6px 8px !important;
      min-width: 0 !important;
      flex: 1 1 auto !important;
    }
    .dbemby-tcb-title {
      display: inline-flex !important;
      align-items: center !important;
      gap: 5px !important;
      font: 600 12.5px/1 var(--dbemby-font-sans) !important;
      color: var(--dbemby-fg-strong) !important;
      white-space: nowrap !important;
    }
    .dbemby-tcb-title svg {
      width: 14px !important;
      height: 14px !important;
      stroke: currentColor !important;
      fill: none !important;
      stroke-width: 2 !important;
      stroke-linecap: round !important;
      stroke-linejoin: round !important;
      opacity: 0.78 !important;
    }
    .dbemby-tcb-muted {
      font: 400 12px/1 var(--dbemby-font-sans) !important;
      color: var(--dbemby-muted-fg) !important;
    }
    .dbemby-tcb-chip {
      display: inline-flex !important;
      align-items: center !important;
      gap: 5px !important;
      height: 24px !important;
      padding: 0 6px 0 9px !important;
      border-radius: 999px !important;
      background: var(--dbemby-primary) !important;
      color: var(--dbemby-primary-fg) !important;
      font: 500 11.5px/1 var(--dbemby-font-sans) !important;
      white-space: nowrap !important;
    }
    .dbemby-tcb-chip-cat {
      opacity: 0.72 !important;
      font-weight: 400 !important;
    }
    .dbemby-tcb-chip-del {
      appearance: none !important;
      width: 16px !important;
      height: 16px !important;
      padding: 0 !important;
      border: 0 !important;
      border-radius: 999px !important;
      background: rgba(128, 128, 128, 0.28) !important;
      color: inherit !important;
      font: 600 12px/1 var(--dbemby-font-sans) !important;
      display: inline-flex !important;
      align-items: center !important;
      justify-content: center !important;
      cursor: pointer !important;
      transition: background 0.15s ease !important;
    }
    .dbemby-tcb-chip-del:hover {
      background: rgba(128, 128, 128, 0.48) !important;
    }
    .dbemby-tcb-right {
      display: inline-flex !important;
      align-items: center !important;
      gap: 6px !important;
      flex: none !important;
    }
    .dbemby-tcb-btn {
      appearance: none !important;
      display: inline-flex !important;
      align-items: center !important;
      justify-content: center !important;
      gap: 5px !important;
      height: 28px !important;
      padding: 0 10px !important;
      border-radius: 8px !important;
      border: 1px solid var(--dbemby-border-strong) !important;
      background: var(--dbemby-popover) !important;
      color: var(--dbemby-fg-strong) !important;
      font: 500 12px/1 var(--dbemby-font-sans) !important;
      text-decoration: none !important;
      cursor: pointer !important;
      white-space: nowrap !important;
      transition: background 0.15s ease, border-color 0.15s ease, color 0.15s ease !important;
    }
    .dbemby-tcb-btn:hover {
      background: var(--dbemby-accent) !important;
      border-color: var(--dbemby-border-strong) !important;
      color: var(--dbemby-fg-strong) !important;
    }
    .dbemby-tcb-btn.is-ghost {
      border-color: transparent !important;
      background: transparent !important;
      color: var(--dbemby-muted-fg) !important;
    }
    .dbemby-tcb-btn.is-ghost:hover {
      background: var(--dbemby-muted) !important;
      color: var(--dbemby-fg-strong) !important;
    }
    .dbemby-tcb-btn svg {
      width: 13px !important;
      height: 13px !important;
      fill: none !important;
      stroke: currentColor !important;
      stroke-width: 2.2 !important;
      stroke-linecap: round !important;
      stroke-linejoin: round !important;
      transition: transform 0.2s cubic-bezier(0.22, 1, 0.36, 1) !important;
    }
    html.dbemby-tags-collapsed .dbemby-tcb-toggle svg,
    html.dbemby-actor-filter-collapsed .dbemby-tcb-toggle svg {
      transform: rotate(180deg) !important;
    }
    html.dbemby-immersive .section {
      padding: 6px 8px 12px !important;
      margin: 0 !important;
      background: transparent !important;
    }
    html.dbemby-immersive .section > .container,
    html.dbemby-immersive .container {
      max-width: 100% !important;
      width: 100% !important;
      padding: 0 !important;
      margin: 0 !important;
    }
    /* Bottom-hover slide-up drawer: full unclipped filter/sort toolbar (upper tier) */
    html.dbemby-immersive .section > .container > .toolbar {
      position: fixed !important;
      left: 50% !important;
      bottom: 74px !important;
      z-index: 2147483001 !important;
      margin: 0 !important;
      padding: 6px 10px !important;
      width: max-content !important;
      max-width: calc(100vw - 28px) !important;
      display: flex !important;
      align-items: center !important;
      justify-content: center !important;
      flex-wrap: wrap !important;
      gap: 6px 10px !important;
      border-radius: 18px !important;
      background: var(--dbemby-popover-glass) !important;
      border: 1px solid var(--dbemby-border) !important;
      backdrop-filter: blur(18px) saturate(165%) !important;
      -webkit-backdrop-filter: blur(18px) saturate(165%) !important;
      box-shadow: var(--dbemby-shadow-dock) !important;
      transform: translateX(-50%) translateY(calc(100% + 96px)) !important;
      opacity: 0 !important;
      pointer-events: none !important;
      transition: transform 0.28s cubic-bezier(0.22, 1, 0.36, 1), opacity 0.2s ease !important;
    }
    html.dbemby-immersive.dbemby-imm-dock-open .section > .container > .toolbar {
      transform: translateX(-50%) translateY(0) !important;
      opacity: 1 !important;
      pointer-events: auto !important;
      transition-delay: 25ms !important;
    }
    html.dbemby-immersive .section > .container > .toolbar .button-group,
    html.dbemby-immersive .section > .container > .toolbar .buttons {
      display: inline-flex !important;
      flex-wrap: wrap !important;
      align-items: center !important;
      justify-content: center !important;
      gap: 3px !important;
      margin: 0 !important;
    }
    html.dbemby-immersive .section > .container > .toolbar .button-group + .button-group {
      padding-left: 8px !important;
      border-left: 1px solid var(--dbemby-border) !important;
    }
    /* Hide view toggle (大封面/小封面) — must stay AFTER .button-group rule with higher specificity */
    html.dbemby-immersive .section > .container > .toolbar .button-group.toolbar-view,
    html.dbemby-immersive .section > .container > .toolbar .toolbar-view {
      display: none !important;
    }
    html.dbemby-immersive .section > .container > .toolbar .button-group.toolbar-view + .button-group {
      padding-left: 0 !important;
      border-left: 0 !important;
    }
    html.dbemby-immersive .section > .container > .toolbar .button,
    html.dbemby-immersive .section > .container > .toolbar a.button {
      height: 27px !important;
      padding: 0 9px !important;
      margin: 0 !important;
      border-radius: 999px !important;
      border: 1px solid transparent !important;
      background: transparent !important;
      color: var(--dbemby-muted-fg) !important;
      font: 500 11.5px/1 var(--dbemby-font-sans) !important;
      white-space: nowrap !important;
      box-shadow: none !important;
    }
    html.dbemby-immersive .section > .container > .toolbar .button:hover,
    html.dbemby-immersive .section > .container > .toolbar a.button:hover {
      background: var(--dbemby-muted) !important;
      color: var(--dbemby-fg-strong) !important;
    }
    html.dbemby-immersive .section > .container > .toolbar .button.is-info,
    html.dbemby-immersive .section > .container > .toolbar .button.is-selected,
    html.dbemby-immersive .section > .container > .toolbar .button.is-active {
      background: var(--dbemby-primary) !important;
      color: var(--dbemby-primary-fg) !important;
      border-color: var(--dbemby-primary) !important;
    }
    html.dbemby-immersive .movie-list:not(#recommend-container),
    html.dbemby-immersive .movies,
    html.dbemby-immersive .grid {
      display: grid !important;
      grid-template-columns: repeat(var(--dbemby-card-columns, 4), minmax(0, 1fr)) !important;
      gap: 6px !important;
      margin: 0 !important;
      padding: 0 !important;
      width: 100% !important;
    }
    html.dbemby-immersive .movie-list .item,
    html.dbemby-immersive .movies .item,
    html.dbemby-immersive .grid .item {
      position: relative !important;
      width: auto !important;
      max-width: none !important;
      flex: none !important;
      margin: 0 !important;
      padding: 0 !important;
      border-radius: 8px !important;
      overflow: hidden !important;
      background: var(--dbemby-surface) !important;
      border: 1px solid var(--dbemby-border) !important;
      transition: transform 0.22s cubic-bezier(0.22, 1, 0.36, 1), border-color 0.2s ease, box-shadow 0.22s ease !important;
    }
    html.dbemby-immersive .movie-list .item:hover,
    html.dbemby-immersive .movies .item:hover,
    html.dbemby-immersive .grid .item:hover {
      z-index: 8 !important;
      transform: translateY(-2px) scale(1.018) !important;
      border-color: var(--dbemby-border-strong) !important;
      box-shadow: 0 14px 34px rgba(0, 0, 0, 0.24) !important;
    }
    html.dbemby-immersive .movie-list .item > a.box,
    html.dbemby-immersive .movies .item > a.box,
    html.dbemby-immersive .grid .item > a.box {
      display: block !important;
      position: relative !important;
      padding: 0 !important;
      margin: 0 !important;
      border: 0 !important;
      border-radius: 0 !important;
      background: transparent !important;
      box-shadow: none !important;
      overflow: hidden !important;
      height: 100% !important;
    }
    html.dbemby-immersive .movie-list .item .cover,
    html.dbemby-immersive .movies .item .cover,
    html.dbemby-immersive .grid .item .cover {
      margin: 0 !important;
      padding: 0 !important;
      width: 100% !important;
      height: auto !important;
      aspect-ratio: 16 / 10.6 !important;
      background: var(--dbemby-surface) !important;
      border-radius: 0 !important;
      overflow: hidden !important;
    }
    html.dbemby-immersive.dbemby-list-portrait .movie-list .item .cover,
    html.dbemby-immersive.dbemby-list-portrait .movies .item .cover,
    html.dbemby-immersive.dbemby-list-portrait .grid .item .cover {
      aspect-ratio: 2 / 2.85 !important;
    }
    html.dbemby-immersive .movie-list .item .cover img,
    html.dbemby-immersive .movies .item .cover img,
    html.dbemby-immersive .grid .item .cover img {
      width: 100% !important;
      height: 100% !important;
      object-fit: cover !important;
      display: block !important;
      transition: transform 0.3s ease !important;
    }
    html.dbemby-immersive .movie-list .item:hover .cover img,
    html.dbemby-immersive .movies .item:hover .cover img,
    html.dbemby-immersive .grid .item:hover .cover img {
      transform: scale(1.04) !important;
    }
    /* Pure image wall: strip ALL text, code, title, score, native cover overlays & tags */
    html.dbemby-immersive .movie-list:not(#recommend-container) > .item .video-title,
    html.dbemby-immersive .movie-list .item .video-title,
    html.dbemby-immersive .movies .item .video-title,
    html.dbemby-immersive .grid .item .video-title,
    html.dbemby-immersive .movie-list:not(#recommend-container) > .item .score,
    html.dbemby-immersive .movie-list .item .score,
    html.dbemby-immersive .movies .item .score,
    html.dbemby-immersive .grid .item .score,
    html.dbemby-immersive .movie-list:not(#recommend-container) > .item .meta,
    html.dbemby-immersive .movie-list .item .meta,
    html.dbemby-immersive .movies .item .meta,
    html.dbemby-immersive .grid .item .meta,
    html.dbemby-immersive .movie-list .item .uid,
    html.dbemby-immersive .movie-list .item .cover > :not(img):not(.dbemby-lib-badge):not(.dbemby-fav-actor-badge),
    html.dbemby-immersive .movies .item .cover > :not(img):not(.dbemby-lib-badge):not(.dbemby-fav-actor-badge),
    html.dbemby-immersive .grid .item .cover > :not(img):not(.dbemby-lib-badge):not(.dbemby-fav-actor-badge),
    html.dbemby-immersive .movie-list:not(#recommend-container) > .item .tags > :not(.dbemby-card-actions),
    html.dbemby-immersive .movie-list .item .tags > :not(.dbemby-card-actions),
    html.dbemby-immersive .movies .item .tags > :not(.dbemby-card-actions),
    html.dbemby-immersive .grid .item .tags > :not(.dbemby-card-actions) {
      display: none !important;
    }
    /* Slide-up floating action bar from bottom on hover (icons only, zero code/title text) */
    html.dbemby-immersive .movie-list .item .tags,
    html.dbemby-immersive .movies .item .tags,
    html.dbemby-immersive .grid .item .tags {
      position: absolute !important;
      left: 0 !important;
      right: 0 !important;
      bottom: 0 !important;
      z-index: 12 !important;
      margin: 0 !important;
      padding: 20px 8px 8px !important;
      background: linear-gradient(to top, rgba(0, 0, 0, 0.82) 0%, rgba(0, 0, 0, 0.44) 64%, transparent 100%) !important;
      display: flex !important;
      align-items: center !important;
      justify-content: center !important;
      transform: translateY(104%) !important;
      opacity: 0 !important;
      pointer-events: none !important;
      transition: transform 0.24s cubic-bezier(0.22, 1, 0.36, 1), opacity 0.2s ease !important;
    }
    html.dbemby-immersive .movie-list .item:hover .tags,
    html.dbemby-immersive .movies .item:hover .tags,
    html.dbemby-immersive .grid .item:hover .tags,
    html.dbemby-immersive .movie-list .item:focus-within .tags,
    html.dbemby-immersive .movies .item:focus-within .tags,
    html.dbemby-immersive .grid .item:focus-within .tags {
      transform: translateY(0) !important;
      opacity: 1 !important;
      pointer-events: auto !important;
    }
    html.dbemby-immersive .dbemby-card-actions {
      width: auto !important;
      display: inline-flex !important;
      align-items: center !important;
      justify-content: center !important;
      gap: 6px !important;
      margin: 0 !important;
    }
    html.dbemby-immersive .dbemby-card-actions .dbemby-card-btn {
      background: rgba(18, 18, 18, 0.78) !important;
      border: 1px solid rgba(255, 255, 255, 0.28) !important;
      color: #ffffff !important;
      opacity: 1 !important;
    }
    html.dbemby-immersive .dbemby-card-actions .dbemby-card-btn:hover {
      background: rgba(255, 255, 255, 0.34) !important;
      border-color: rgba(255, 255, 255, 0.62) !important;
      color: #ffffff !important;
    }
    html.dbemby-immersive .dbemby-card-actions .dbemby-card-btn.is-in-library {
      background: rgba(16, 185, 129, 0.88) !important;
      border-color: rgba(167, 243, 208, 0.72) !important;
      color: #ffffff !important;
    }
    /* Bottom-hover slide-up drawer: pagination pill (bottom-center) & list dock (bottom-right) */
    html.dbemby-immersive nav.pagination {
      position: fixed !important;
      left: 50% !important;
      bottom: 14px !important;
      z-index: 2147483000 !important;
      margin: 0 !important;
      padding: 5px 10px !important;
      border-radius: 999px !important;
      background: var(--dbemby-popover-glass) !important;
      border: 1px solid var(--dbemby-border) !important;
      backdrop-filter: blur(18px) saturate(165%) !important;
      -webkit-backdrop-filter: blur(18px) saturate(165%) !important;
      box-shadow: var(--dbemby-shadow-dock) !important;
      transform: translateX(-50%) translateY(calc(100% + 32px)) !important;
      opacity: 0 !important;
      pointer-events: none !important;
      transition: transform 0.28s cubic-bezier(0.22, 1, 0.36, 1), opacity 0.2s ease !important;
    }
    html.dbemby-immersive.dbemby-imm-dock-open nav.pagination {
      transform: translateX(-50%) translateY(0) !important;
      opacity: 1 !important;
      pointer-events: auto !important;
    }
    html.dbemby-immersive nav.pagination a {
      color: var(--dbemby-fg) !important;
      border-color: var(--dbemby-border) !important;
      background: transparent !important;
      height: 26px !important;
      min-width: 26px !important;
      font-size: 12px !important;
    }
    html.dbemby-immersive nav.pagination a:hover {
      background: var(--dbemby-muted) !important;
      border-color: var(--dbemby-border-strong) !important;
    }
    html.dbemby-immersive nav.pagination a.is-current {
      background: var(--dbemby-primary) !important;
      color: var(--dbemby-primary-fg) !important;
      border-color: var(--dbemby-primary) !important;
    }
    html.dbemby-immersive #dbemby-list-dock {
      right: 14px !important;
      bottom: 14px !important;
      z-index: 2147483002 !important;
      transform: translateY(calc(100% + 32px)) !important;
      opacity: 0 !important;
      pointer-events: none !important;
      transition: transform 0.28s cubic-bezier(0.22, 1, 0.36, 1), opacity 0.2s ease !important;
    }
    html.dbemby-immersive.dbemby-imm-dock-open #dbemby-list-dock {
      transform: translateY(0) !important;
      opacity: 1 !important;
      pointer-events: auto !important;
    }
    html:not(.dbemby-immersive) #dbemby-list-dock {
      transition: transform 0.28s cubic-bezier(0.22, 1, 0.36, 1), opacity 0.2s ease !important;
    }
    html:not(.dbemby-immersive).dbemby-list-dock-collapsed #dbemby-list-dock {
      transform: translateY(calc(100% + 36px)) !important;
      opacity: 0 !important;
      pointer-events: none !important;
    }
    html:not(.dbemby-immersive).dbemby-list-dock-collapsed #dbemby-push-tray.has-list-dock {
      bottom: 20px !important;
      transition: bottom 0.26s cubic-bezier(0.22, 1, 0.36, 1) !important;
    }
    html.dbemby-immersive #dbemby-layout-popover {
      right: 14px !important;
      bottom: 68px !important;
      z-index: 2147483006 !important;
    }
    html.dbemby-immersive #dbemby-push-tray.has-list-dock {
      bottom: 18px !important;
      transition: bottom 0.26s cubic-bezier(0.22, 1, 0.36, 1) !important;
    }
    html.dbemby-immersive.dbemby-imm-dock-open #dbemby-push-tray.has-list-dock {
      bottom: 72px !important;
    }
    /* Ultra-subtle iOS home-indicator hint along bottom center when controls are tucked away */
    #dbemby-imm-bottom-hint {
      position: fixed !important;
      left: 50% !important;
      bottom: 5px !important;
      transform: translateX(-50%) translateY(0) !important;
      z-index: 2147482997 !important;
      width: 56px !important;
      height: 4px !important;
      border-radius: 999px !important;
      background: rgba(128, 128, 128, 0.38) !important;
      box-shadow: 0 1px 4px rgba(0, 0, 0, 0.14), inset 0 0.5px 0 rgba(255, 255, 255, 0.45) !important;
      backdrop-filter: blur(8px) !important;
      -webkit-backdrop-filter: blur(8px) !important;
      opacity: 0 !important;
      pointer-events: none !important;
      transition: opacity 0.22s ease, transform 0.22s cubic-bezier(0.22, 1, 0.36, 1) !important;
    }
    html.dbemby-immersive #dbemby-imm-bottom-hint {
      opacity: 0.65 !important;
    }
    html.dbemby-immersive.dbemby-imm-dock-open #dbemby-imm-bottom-hint {
      opacity: 0 !important;
      transform: translateX(-50%) translateY(8px) !important;
    }
    /* Right-middle iOS Liquid Glass vertical Prev/Next pager (persistent in both normal & immersive modes) */
    #dbemby-imm-pager {
      position: fixed !important;
      right: 16px !important;
      top: 50% !important;
      transform: translateY(-50%) !important;
      z-index: 2147483003 !important;
      display: flex !important;
      flex-direction: column !important;
      align-items: center !important;
      gap: 4px !important;
      padding: 7px 5px !important;
      border-radius: 999px !important;
      background: linear-gradient(160deg, rgba(255, 255, 255, 0.74) 0%, rgba(246, 247, 250, 0.56) 100%) !important;
      border: 1px solid rgba(255, 255, 255, 0.82) !important;
      box-shadow: 0 10px 30px rgba(0, 0, 0, 0.22), 0 2px 6px rgba(0, 0, 0, 0.12), inset 0 1px 1.5px rgba(255, 255, 255, 0.95), inset 0 -1px 1px rgba(0, 0, 0, 0.06) !important;
      backdrop-filter: blur(24px) saturate(185%) !important;
      -webkit-backdrop-filter: blur(24px) saturate(185%) !important;
      color: rgba(17, 24, 39, 0.92) !important;
      opacity: 0.88 !important;
      transition: opacity 0.22s ease, transform 0.24s cubic-bezier(0.22, 1, 0.36, 1), box-shadow 0.22s ease, background 0.22s ease !important;
      user-select: none !important;
      -webkit-user-select: none !important;
      font-family: var(--dbemby-font-sans) !important;
    }
    #dbemby-imm-pager:hover {
      opacity: 1 !important;
      transform: translateY(-50%) scale(1.04) !important;
      box-shadow: 0 14px 36px rgba(0, 0, 0, 0.26), 0 2px 8px rgba(0, 0, 0, 0.14), inset 0 1px 1.5px rgba(255, 255, 255, 0.98), inset 0 -1px 1px rgba(0, 0, 0, 0.08) !important;
    }
    html[data-theme="dark"] #dbemby-imm-pager {
      background: linear-gradient(160deg, rgba(38, 40, 48, 0.72) 0%, rgba(20, 22, 26, 0.58) 100%) !important;
      border-color: rgba(255, 255, 255, 0.28) !important;
      box-shadow: 0 12px 34px rgba(0, 0, 0, 0.5), inset 0 1px 1px rgba(255, 255, 255, 0.3), inset 0 -1px 1px rgba(0, 0, 0, 0.36) !important;
      color: rgba(255, 255, 255, 0.95) !important;
    }
    @media (prefers-color-scheme: dark) {
      html:not([data-theme="light"]) #dbemby-imm-pager {
        background: linear-gradient(160deg, rgba(38, 40, 48, 0.72) 0%, rgba(20, 22, 26, 0.58) 100%) !important;
        border-color: rgba(255, 255, 255, 0.28) !important;
        box-shadow: 0 12px 34px rgba(0, 0, 0, 0.5), inset 0 1px 1px rgba(255, 255, 255, 0.3), inset 0 -1px 1px rgba(0, 0, 0, 0.36) !important;
        color: rgba(255, 255, 255, 0.95) !important;
      }
    }
    .dbemby-imm-pager-btn {
      width: 36px !important;
      height: 36px !important;
      border-radius: 999px !important;
      display: inline-flex !important;
      align-items: center !important;
      justify-content: center !important;
      color: inherit !important;
      text-decoration: none !important;
      cursor: pointer !important;
      background: transparent !important;
      border: 1px solid transparent !important;
      transition: background 0.18s ease, border-color 0.18s ease, box-shadow 0.18s ease, opacity 0.18s ease !important;
      outline: none !important;
    }
    .dbemby-imm-pager-btn svg {
      width: 19px !important;
      height: 19px !important;
      fill: none !important;
      stroke: currentColor !important;
      stroke-width: 2.35 !important;
      stroke-linecap: round !important;
      stroke-linejoin: round !important;
      transition: transform 0.18s cubic-bezier(0.22, 1, 0.36, 1) !important;
    }
    .dbemby-imm-pager-btn:hover {
      background: rgba(255, 255, 255, 0.56) !important;
      border-color: rgba(255, 255, 255, 0.72) !important;
      box-shadow: 0 2px 8px rgba(0, 0, 0, 0.08) !important;
      color: inherit !important;
    }
    html[data-theme="dark"] .dbemby-imm-pager-btn:hover {
      background: rgba(255, 255, 255, 0.16) !important;
      border-color: rgba(255, 255, 255, 0.24) !important;
      box-shadow: 0 2px 10px rgba(0, 0, 0, 0.28) !important;
    }
    @media (prefers-color-scheme: dark) {
      html:not([data-theme="light"]) .dbemby-imm-pager-btn:hover {
        background: rgba(255, 255, 255, 0.16) !important;
        border-color: rgba(255, 255, 255, 0.24) !important;
        box-shadow: 0 2px 10px rgba(0, 0, 0, 0.28) !important;
      }
    }
    .dbemby-imm-pager-btn.is-prev:hover svg {
      transform: translateY(-1.5px) !important;
    }
    .dbemby-imm-pager-btn.is-next:hover svg {
      transform: translateY(1.5px) !important;
    }
    .dbemby-imm-pager-btn:active {
      transform: scale(0.92) !important;
    }
    .dbemby-imm-pager-btn.is-disabled {
      opacity: 0.26 !important;
      pointer-events: none !important;
      cursor: default !important;
    }
    .dbemby-imm-pager-sep {
      width: 18px !important;
      height: 1px !important;
      background: currentColor !important;
      opacity: 0.14 !important;
      flex: none !important;
    }
    .dbemby-imm-pager-num {
      appearance: none !important;
      min-width: 28px !important;
      height: 22px !important;
      padding: 0 5px !important;
      border-radius: 999px !important;
      border: 0 !important;
      background: transparent !important;
      color: inherit !important;
      opacity: 0.86 !important;
      font: 600 11px/1 var(--dbemby-font-mono) !important;
      font-variant-numeric: tabular-nums !important;
      letter-spacing: -0.02em !important;
      display: inline-flex !important;
      align-items: center !important;
      justify-content: center !important;
      cursor: pointer !important;
      transition: opacity 0.16s ease, background 0.18s ease, color 0.18s ease, transform 0.14s ease !important;
    }
    .dbemby-imm-pager-num:hover {
      opacity: 1 !important;
      background: rgba(128, 128, 128, 0.18) !important;
    }
    .dbemby-imm-pager-num:active {
      transform: scale(0.92) !important;
    }
    html.dbemby-immersive .dbemby-imm-pager-num {
      background: rgba(17, 24, 39, 0.86) !important;
      color: #ffffff !important;
      opacity: 1 !important;
    }
    html.dbemby-immersive .dbemby-imm-pager-num:hover {
      background: rgba(17, 24, 39, 0.96) !important;
      color: #ffffff !important;
    }
    html[data-theme="dark"].dbemby-immersive .dbemby-imm-pager-num {
      background: rgba(255, 255, 255, 0.92) !important;
      color: #111827 !important;
    }
    @media (prefers-color-scheme: dark) {
      html:not([data-theme="light"]).dbemby-immersive .dbemby-imm-pager-num {
        background: rgba(255, 255, 255, 0.92) !important;
        color: #111827 !important;
      }
    }
    html.dbemby-immersive .dbemby-cover-hover-preview {
      max-width: min(680px, 52vw) !important;
    }
    html.dbemby-immersive .dbemby-cover-hover-preview img {
      max-height: min(540px, 82vh) !important;
    }
  `;
  let stylesInjected = false;
  let activeModal = null;
  let activePlayer = null;
  let activeFlatVideo = null;
  let activeHlsPlayer = null;
  let toastTimer = null;

  function injectStyles() {
    if (stylesInjected) return;
    stylesInjected = true;
    if (typeof GM_addStyle === "function") {
      GM_addStyle(STYLE_TEXT);
    } else {
      const style = document.createElement("style");
      style.textContent = STYLE_TEXT;
      document.head.appendChild(style);
    }
  }

  function showToast(message, kind = "info") {
    injectStyles();
    let toast = document.getElementById("dbemby-toast");
    if (!toast) {
      toast = document.createElement("div");
      toast.id = "dbemby-toast";
      toast.className = "dbemby-toast";
      document.body.appendChild(toast);
    }
    toast.className = `dbemby-toast${kind === "error" ? " is-error" : ""}`;
    toast.textContent = String(message || "");
    toast.hidden = false;
    clearTimeout(toastTimer);
    toastTimer = setTimeout(() => {
      if (toast) toast.hidden = true;
    }, 3800);
  }

  function openModal(title, { wide = false, player = false, frameless = false, badge = "", subtitle = "", withFooter = false, onClose = null } = {}) {
    injectStyles();
    if (activeModal) activeModal.close();
    const overlay = document.createElement("div");
    overlay.className = `dbemby-overlay${frameless ? " is-frameless" : ""}`;
    const panel = document.createElement("div");
    panel.className = `dbemby-modal${wide ? " is-wide" : ""}${player ? " is-player-modal" : ""}${frameless ? " is-frameless" : ""}`;
    let titleEl = null;
    let badgeEl = null;
    let subtitleEl = null;
    let floatingControls = null;
    const closeButton = document.createElement("button");
    closeButton.type = "button";
    closeButton.className = frameless ? "dbemby-modal-close dbemby-frameless-close" : "dbemby-modal-close";
    closeButton.setAttribute("aria-label", "关闭");
    closeButton.innerHTML = UI_ICONS.close;
    const body = document.createElement("div");
    body.className = "dbemby-modal-body";
    if (frameless) {
      floatingControls = document.createElement("div");
      floatingControls.className = "dbemby-frameless-controls";
      floatingControls.append(closeButton);
      panel.append(body, floatingControls);
    } else {
      const head = document.createElement("div");
      head.className = "dbemby-modal-head";
      const headCopy = document.createElement("div");
      headCopy.className = "dbemby-modal-head-copy";
      const titleRow = document.createElement("div");
      titleRow.className = "dbemby-modal-title-row";
      titleEl = document.createElement("div");
      titleEl.className = "dbemby-modal-title";
      titleEl.textContent = title;
      titleRow.append(titleEl);
      if (badge) {
        badgeEl = document.createElement("span");
        badgeEl.className = "dbemby-badge dbemby-badge-mono";
        badgeEl.textContent = badge;
        titleRow.append(badgeEl);
      }
      headCopy.append(titleRow);
      if (subtitle) {
        subtitleEl = document.createElement("div");
        subtitleEl.className = "dbemby-modal-subtitle";
        subtitleEl.textContent = subtitle;
        headCopy.append(subtitleEl);
      }
      head.append(headCopy, closeButton);
      panel.append(head, body);
    }
    let footer = null;
    if (withFooter && !frameless) {
      footer = document.createElement("div");
      footer.className = "dbemby-modal-foot";
      panel.append(footer);
    }
    overlay.append(panel);
    document.body.append(overlay);

    let closed = false;
    const modal = {
      overlay,
      panel,
      body,
      footer,
      floatingControls,
      titleEl,
      badgeEl,
      subtitleEl,
      isClosed() {
        return closed;
      },
      close() {
        if (closed) return;
        closed = true;
        document.removeEventListener("keydown", onKeydown, true);
        overlay.remove();
        if (activeModal === modal) activeModal = null;
        try {
          if (typeof onClose === "function") onClose();
        } catch (_) {
          // ignore
        }
      },
      shrinkToRight(targetEl = null) {
        if (closed) return;
        closed = true;
        document.removeEventListener("keydown", onKeydown, true);
        if (activeModal === modal) activeModal = null;
        try {
          if (typeof onClose === "function") onClose();
        } catch (_) {
          // ignore
        }
        const rect = panel.getBoundingClientRect();
        let targetX = window.innerWidth - 180;
        let targetY = window.innerHeight - 160;
        if (targetEl && targetEl.isConnected) {
          const tr = targetEl.getBoundingClientRect();
          if (tr.width > 0 && tr.height > 0) {
            targetX = tr.left + tr.width / 2;
            targetY = tr.top + Math.min(tr.height / 2, 120);
          }
        }
        const dx = Math.round(targetX - (rect.left + rect.width / 2));
        const dy = Math.round(targetY - (rect.top + rect.height / 2));
        overlay.classList.add("is-shrinking");
        panel.style.animation = "none";
        panel.style.willChange = "transform, opacity";
        panel.style.transition = "transform 300ms cubic-bezier(0.22, 1, 0.36, 1), opacity 250ms ease, border-radius 300ms ease";
        requestAnimationFrame(() => {
          panel.style.transform = `translate(${dx}px, ${dy}px) scale(0.24)`;
          panel.style.opacity = "0";
          panel.style.borderRadius = "28px";
        });
        setTimeout(() => overlay.remove(), 310);
      },
    };
    function onKeydown(event) {
      if (event.key === "Escape") modal.close();
    }
    overlay.addEventListener("click", (event) => {
      if (event.target === overlay) modal.close();
    });
    closeButton.addEventListener("click", () => modal.close());
    document.addEventListener("keydown", onKeydown, true);
    activeModal = modal;
    return modal;
  }

  function disposeActivePlayer() {
    if (activeHlsPlayer) {
      try { activeHlsPlayer.destroy(); } catch (_) { /* ignore */ }
      activeHlsPlayer = null;
    }
    if (activeFlatVideo) {
      try {
        activeFlatVideo.pause();
        activeFlatVideo.removeAttribute("src");
        activeFlatVideo.load();
      } catch (_) {
        // ignore cleanup errors
      }
      activeFlatVideo = null;
    }
    if (activePlayer) {
      try { activePlayer.dispose(); } catch (_) { /* ignore */ }
      activePlayer = null;
    }
  }

  function formatMediaTime(value) {
    const seconds = Number(value);
    if (!Number.isFinite(seconds) || seconds < 0) return "0:00";
    const total = Math.floor(seconds);
    const minutes = Math.floor(total / 60);
    const rest = String(total % 60).padStart(2, "0");
    return `${minutes}:${rest}`;
  }

  function mediaErrorText(video) {
    const code = video?.error?.code || 0;
    const messages = {
      1: "加载被中止",
      2: "网络错误",
      3: "视频解码失败",
      4: "格式或编码不受支持，或地区/令牌限制",
    };
    return messages[code] || "未知媒体错误";
  }

  function openLoadingModal(title, message) {
    const modal = openModal(title);
    const box = document.createElement("div");
    box.className = "dbemby-loading";
    const spinner = document.createElement("span");
    spinner.className = "dbemby-spinner";
    const text = document.createElement("span");
    text.textContent = message;
    box.append(spinner, text);
    modal.body.append(box);
    return modal;
  }

  function openFlatPlayer(info) {
    let video = null;
    const modal = openModal("", {
      frameless: true,
      onClose: () => {
        disposeActivePlayer();
        if (activeFlatVideo === video) activeFlatVideo = null;
      },
    });
    const alert = document.createElement("div");
    alert.className = "dbemby-frameless-alert";
    alert.hidden = true;
    const showAlert = (message, isError = false) => {
      alert.textContent = message;
      alert.classList.toggle("is-error", isError);
      alert.hidden = false;
    };
    video = document.createElement("video");
    video.className = "dbemby-frameless-video";
    video.controls = true;
    video.autoplay = true;
    video.playsInline = true;
    video.preload = "auto";
    video.setAttribute("playsinline", "");
    video.addEventListener("loadedmetadata", () => {
      video.classList.add("is-loaded");
    });
    video.addEventListener("playing", () => {
      alert.hidden = true;
    });
    video.addEventListener("error", () => {
      showAlert(`视频加载失败：${mediaErrorText(video)}`, true);
    });
    video.addEventListener("canplay", () => {
      const playing = video.play();
      if (playing && typeof playing.catch === "function") {
        playing.catch((error) => {
          if (error?.name === "NotAllowedError") {
            showAlert("浏览器阻止了自动播放，请点击画面播放");
          }
        });
      }
    }, { once: true });
    const isHlsUrl = /\.m3u8(?:$|[?#])/i.test(String(info.url || ""));
    const HlsCtor = (typeof Hls !== "undefined" && Hls)
      || (typeof unsafeWindow !== "undefined" && unsafeWindow && unsafeWindow.Hls);
    if (isHlsUrl && !video.canPlayType("application/vnd.apple.mpegurl") && HlsCtor && typeof HlsCtor.isSupported === "function" && HlsCtor.isSupported()) {
      const hls = new HlsCtor();
      hls.loadSource(info.url);
      hls.attachMedia(video);
      activeHlsPlayer = hls;
    } else {
      video.src = info.url;
    }
    modal.body.append(video, alert);
    activeFlatVideo = video;
  }

  function openVrPlayer(info) {
    let vrPlayer = null;
    const modal = openModal("", {
      frameless: true,
      onClose: () => {
        disposeActivePlayer();
      },
    });
    const projection = document.createElement("select");
    projection.className = "dbemby-frameless-select";
    projection.setAttribute("aria-label", "投影方式");
    const options = [
      ["180-sbs", "180° SBS"],
      ["360-sbs", "360° SBS"],
      ["360-tb", "360° 上下"],
      ["180-mono", "180° 单目"],
      ["360-mono", "360° 单目"],
      ["flat-sbs-half", "平面 SBS 半宽"],
      ["flat-2d", "平面 2D"],
    ];
    for (const [value, label] of options) {
      const option = document.createElement("option");
      option.value = value;
      option.textContent = label;
      projection.append(option);
    }
    projection.value = "180-sbs";
    modal.floatingControls.prepend(projection);

    const alert = document.createElement("div");
    alert.className = "dbemby-frameless-alert";
    alert.hidden = true;
    const showAlert = (message, isError = false) => {
      alert.textContent = message;
      alert.classList.toggle("is-error", isError);
      alert.hidden = false;
    };

    const mount = document.createElement("div");
    mount.className = "dbemby-player-mount";
    modal.body.append(mount, alert);

    const lib = (typeof ThreeVrPlayer !== "undefined" && ThreeVrPlayer)
      || (typeof unsafeWindow !== "undefined" && unsafeWindow.ThreeVrPlayer);
    const Player = lib && lib.Player;
    if (typeof Player !== "function") {
      showAlert("VR 播放器组件未加载，已退回普通播放", true);
      projection.hidden = true;
      const video = document.createElement("video");
      video.className = "dbemby-frameless-video";
      video.controls = true;
      video.autoplay = true;
      video.playsInline = true;
      video.addEventListener("loadedmetadata", () => video.classList.add("is-loaded"));
      video.src = info.url;
      mount.replaceWith(video);
      activeFlatVideo = video;
      return;
    }
    try {
      const player = new Player(mount, {
        src: info.url,
        projection: "180-sbs",
        autoDetect: false,
        controls: true,
        vrButton: true,
        offerSession: true,
        nativeFallback: true,
        crossOrigin: "anonymous",
        persistSettings: false,
        fov: 70,
      });
      vrPlayer = player;
      activePlayer = player;
      projection.addEventListener("change", () => {
        try {
          player.setProjection(projection.value);
          alert.hidden = true;
        } catch (error) {
          showAlert(`投影切换失败：${error.message || error}`, true);
        }
      });
      player.on("ready", () => {
        alert.hidden = true;
        const video = player.video;
        if (video) {
          video.addEventListener("playing", () => { alert.hidden = true; });
          video.addEventListener("error", () => {
            showAlert(`播放错误：${mediaErrorText(video)}`, true);
          });
        }
      });
      player.on("fallback", () => {
        showAlert("WebGL 纹理受限，已退回普通 2D 播放", true);
      });
      player.on("error", (event) => {
        const message = event?.message || event?.error?.message || "视频加载失败";
        showAlert(`播放错误：${message}`, true);
      });
    } catch (error) {
      showAlert(`VR 播放器初始化失败：${error.message || error}`, true);
    }
  }

  function extractJavdbPreviewFromDoc(doc, baseUrl = location.origin) {
    if (!doc) return null;
    const rawCandidates = [];
    const pushAttr = (el, attr) => {
      const val = el && typeof el.getAttribute === "function" ? String(el.getAttribute(attr) || "").trim() : "";
      if (val) rawCandidates.push(val);
    };
    doc.querySelectorAll("#preview-video source[src], video.video-js source[src], .preview-video-container source[src], video source[src]").forEach((el) => pushAttr(el, "src"));
    doc.querySelectorAll("#preview-video[src], video.video-js[src], .preview-video-container video[src]").forEach((el) => pushAttr(el, "src"));
    doc.querySelectorAll("[data-preview-url], [data-video-url]").forEach((el) => {
      pushAttr(el, "data-preview-url");
      pushAttr(el, "data-video-url");
    });
    for (let raw of rawCandidates) {
      if (!raw || /^(?:blob|data|javascript):/i.test(raw)) continue;
      if (raw.startsWith("//")) raw = `${location.protocol || "https:"}${raw}`;
      let resolved = raw;
      try {
        resolved = new URL(raw, baseUrl).href;
      } catch (_) {
        continue;
      }
      if (/^https?:\/\//i.test(resolved)) {
        return {
          url: resolved,
          isHLS: /\.m3u8(?:$|[?#])/i.test(resolved),
        };
      }
    }
    return null;
  }

  async function resolveJavdbNativePreview(code, movieId = "") {
    const pageMovieId = getMovieId();
    const targetMovieId = String(movieId || pageMovieId || "").trim();
    let found = null;
    if (pageMovieId && (!targetMovieId || targetMovieId === pageMovieId)) {
      found = extractJavdbPreviewFromDoc(document, location.origin);
    }
    if (!found && targetMovieId) {
      const cachedCard = cardMagnetsCache.get(targetMovieId);
      if (cachedCard && cachedCard.nativePreview && cachedCard.nativePreview.url && Date.now() - cachedCard.at < 300000) {
        found = cachedCard.nativePreview;
      } else if (cardMagnetsInflight.has(targetMovieId)) {
        try {
          const inflightEntry = await cardMagnetsInflight.get(targetMovieId);
          if (inflightEntry && inflightEntry.nativePreview && inflightEntry.nativePreview.url) {
            found = inflightEntry.nativePreview;
          }
        } catch (_) {}
      }
    }
    if (!found && targetMovieId) {
      try {
        const pageUrl = `${location.origin}/v/${encodeURIComponent(targetMovieId)}`;
        const resp = await gmRequest({
          method: "GET",
          url: pageUrl,
          headers: { Accept: "text/html,application/xhtml+xml" },
          withCredentials: true,
          timeout: 12000,
        });
        if (resp.status >= 200 && resp.status < 300 && resp.responseText) {
          const doc = new DOMParser().parseFromString(resp.responseText, "text/html");
          found = extractJavdbPreviewFromDoc(doc, resp.finalUrl || pageUrl);
        }
      } catch (_) {
        // ignore native fetch error
      }
    }
    if (!found || !found.url) return null;
    return {
      code,
      contentId: targetMovieId || code,
      contentType: "TWO_DIMENSION",
      field: "javdb.native",
      rawUrl: found.url,
      url: found.url,
      proxiedVideo: false,
      isVR: /_vr[a-z0-9]*\.mp4(?:$|[?#])/i.test(found.url) || isVrMedia(code),
      source: "javdb",
    };
  }

  let trailerRequestSeq = 0;

  async function openTrailer(context = {}) {
    const requestedCode = typeof context === "string" ? context : context && context.code;
    const requestedMovieId = typeof context === "object" && context && context.movieId ? String(context.movieId) : "";
    const code = requestedCode || getPageCode();
    if (!code) {
      showToast("没有识别到当前作品的番号", "error");
      return;
    }
    // Full background prewarm on trailer playback (120ms stagger so trailer video gets first socket priority):
    // warms 115 folder + Emby MTT scrape + JavDB magnets/hints + 4-site magnet aggregation + optimal magnet lock!
    const prewarmMovieId = requestedMovieId || (codesEquivalent(getPageCode(), code) ? getMovieId() : "");
    setTimeout(() => {
      triggerFullWorkPrewarm({ code, movieId: prewarmMovieId, reason: "trailer" });
    }, 120);
    const myReq = ++trailerRequestSeq;
    const loading = openLoadingModal("预告片", `正在查询 ${code} 的预告片…`);
    const isStale = () => myReq !== trailerRequestSeq || loading.isClosed();
    try {
      const info = await resolveFanzaTrailer(code);
      if (isStale()) return;
      loading.close();
      if (info.isVR) openVrPlayer(info);
      else openFlatPlayer(info);
    } catch (error) {
      if (isStale()) return;
      const nativeInfo = await resolveJavdbNativePreview(code, requestedMovieId).catch(() => null);
      if (isStale()) return;
      if (nativeInfo && nativeInfo.url) {
        loading.close();
        if (nativeInfo.isVR) openVrPlayer(nativeInfo);
        else openFlatPlayer(nativeInfo);
        return;
      }
      loading.close();
      const modal = openModal("预告片", { badge: code });
      const box = document.createElement("div");
      box.className = "dbemby-error-box";
      if (error && error.data && error.data.noSample) {
        box.textContent = `${code} 在 FANZA 官方页面暂无预告视频（仅含预览图），JavDB 站内也未提供试看视频。`;
      } else {
        box.textContent = `${error.message || String(error)}（JavDB 站内也未提供试看视频）`;
      }
      modal.body.append(box);
    }
  }

  // ---------------------------------------------------------------------------
  // JavDB native reviews / related lists
  // ---------------------------------------------------------------------------
  function isSafeHttpOrRelativeUrl(raw, { allowRelative = true } = {}) {
    const cleaned = String(raw || "").replace(/[\u0000-\u0020\u007f]+/g, "").trim();
    if (!cleaned) return false;
    if (/^https?:\/\//i.test(cleaned)) return true;
    if (!allowRelative) return false;
    if (cleaned.startsWith("//")) return true;
    if (cleaned.startsWith("/") || cleaned.startsWith("./") || cleaned.startsWith("../") || cleaned.startsWith("#") || cleaned.startsWith("?")) return true;
    // Allow plain relative paths that contain no scheme prefix before first slash
    const colon = cleaned.indexOf(":");
    const slash = cleaned.indexOf("/");
    return colon === -1 || (slash !== -1 && slash < colon);
  }

  function sanitizeFragment(html) {
    const doc = new DOMParser().parseFromString(String(html || ""), "text/html");
    doc.querySelectorAll("script, style, link, meta, form, button, input, textarea, select, iframe, object, embed, svg, math, area, base, template, noscript").forEach((node) => node.remove());
    for (const element of doc.querySelectorAll("*")) {
      for (const attr of [...element.attributes]) {
        const name = attr.name.toLowerCase();
        if (name.startsWith("on") || name === "srcdoc" || name === "formaction" || name === "action" || name === "xlink:href") {
          element.removeAttribute(attr.name);
          continue;
        }
        if ((name === "href" || name === "src") && !isSafeHttpOrRelativeUrl(attr.value, { allowRelative: true })) {
          element.removeAttribute(attr.name);
        }
      }
      if (element.tagName.toUpperCase() === "IMG") {
        const lazy = element.getAttribute("data-src") || element.getAttribute("data-original") || element.getAttribute("data-lazy-src");
        if (lazy && !element.getAttribute("src") && isSafeHttpOrRelativeUrl(lazy, { allowRelative: true })) {
          element.setAttribute("src", lazy);
        }
      }
      if (element.tagName.toUpperCase() === "A" && element.getAttribute("href")) {
        element.setAttribute("target", "_blank");
        element.setAttribute("rel", "noopener noreferrer");
      }
    }
    return doc.body.innerHTML;
  }

  async function fetchJavdbFragment(movieId, tab) {
    const path = tab === "reviews"
      ? `/v/${encodeURIComponent(movieId)}/reviews/lastest`
      : `/v/${encodeURIComponent(movieId)}/lists/related`;
    const response = await gmRequest({
      method: "GET",
      url: `${location.origin}${path}`,
      headers: {
        Accept: "text/html,application/xhtml+xml",
        "X-Requested-With": "XMLHttpRequest",
      },
      withCredentials: true,
      timeout: 20000,
    });
    if (response.status < 200 || response.status >= 300) {
      throw new Error(`JavDB 返回 HTTP ${response.status}`);
    }
    const html = response.responseText || "";
    let pathname = "";
    try {
      pathname = new URL(response.finalUrl || `${location.origin}${path}`, location.origin).pathname;
    } catch (_) {
      pathname = "";
    }
    if (
      /^\/login(?:\/|$)/i.test(pathname)
      || /<form[^>]+action="\/login"/i.test(html)
      || /短評請.{0,120}登入|請先登入|Sign in to see reviews/i.test(html)
    ) {
      return { loginRequired: true, html };
    }
    const trimmed = String(html || "").trim();
    if (
      tab === "lists"
      && (/^need_vip$/i.test(trimmed) || /"need_vip"|need_vip|需要\s*VIP|需要\s*會員/i.test(trimmed))
    ) {
      return { loginRequired: false, needVip: true, html, note: "JavDB 网页端相关清单接口返回 need_vip。" };
    }
    return { loginRequired: false, html };
  }

  function renderedRelatedListsHtml(root = document.getElementById("lists")) {
    if (!root) return "";
    const items = root.querySelector(".javdb-api-related, .javdb-api-tab-items .javdb-api-related, .javdb-api-tab-empty, .list-item, a[href*='/lists/']");
    if (!items) return "";
    const text = String(root.textContent || "").trim();
    if (!text || /^need_vip$/i.test(text) || /读取中|加载中|正在读取/.test(text)) return "";
    const container = root.querySelector(".javdb-api-tab-items") || root.querySelector(".list-items") || root;
    return container.innerHTML;
  }

  function oldPluginSiteApi() {
    try {
      const win = typeof unsafeWindow !== "undefined" && unsafeWindow ? unsafeWindow : (typeof window !== "undefined" ? window : null);
      const api = win && win.__LAOSIJI_SITE_JAVDB__;
      return api && typeof api._loadApiMovieTab === "function" ? api : null;
    } catch (_) {
      return null;
    }
  }

  async function loadRelatedListsViaOldPlugin(movieId, onDetailPage) {
    const site = oldPluginSiteApi();
    if (!site) return { html: "", error: "没有检测到 JAV老司机-新 的运行时接口" };
    let temporaryTab = null;
    let temporaryLists = null;
    let root = document.getElementById("lists");
    if (!onDetailPage || !root) {
      if (!root) {
        temporaryLists = document.createElement("div");
        temporaryLists.id = "lists";
        temporaryLists.hidden = true;
        temporaryLists.style.display = "none";
        document.body.append(temporaryLists);
        root = temporaryLists;
      }
      temporaryTab = document.createElement("a");
      temporaryTab.className = "list-tab";
      temporaryTab.dataset.url = `/v/${encodeURIComponent(movieId)}/lists/related`;
      temporaryTab.href = "javascript:;";
      temporaryTab.hidden = true;
      temporaryTab.style.display = "none";
      document.body.append(temporaryTab);
    }
    try {
      await Promise.resolve(site._loadApiMovieTab(movieId, "lists"));
      const deadline = Date.now() + 2500;
      while (true) {
        const html = renderedRelatedListsHtml(root);
        if (html) return { html, error: "" };
        if (Date.now() >= deadline) break;
        await sleep(120);
      }
      return { html: "", error: "JAV老司机插件没有返回清单内容" };
    } catch (error) {
      return { html: "", error: error.message || String(error) };
    } finally {
      if (temporaryTab) temporaryTab.remove();
      if (temporaryLists) temporaryLists.remove();
    }
  }

  async function resolveRelatedListsFallback({ movieId = "", onDetailPage = false } = {}) {
    if (!movieId) movieId = getMovieId();
    if (onDetailPage) {
      const existing = renderedRelatedListsHtml();
      if (existing) {
        return {
          loginRequired: false,
          needVip: false,
          html: existing,
        };
      }
    }
    const viaPlugin = await loadRelatedListsViaOldPlugin(movieId, onDetailPage);
    if (viaPlugin.html) {
      return {
        loginRequired: false,
        needVip: false,
        html: viaPlugin.html,
      };
    }
    // 旧版本插件可能没有暴露运行时接口，但会接管已初始化的清单标签页。
    // 只有确认原生点击事件已被插件移除时才触发，避免进入 /plans 订阅页。
    if (onDetailPage) {
      const tab = document.querySelector('[data-movie-tab-target="listTab"] a.list-tab, a.list-tab');
      if (tab && tab.dataset.laosijiApiTab === "lists" && !tab.hasAttribute("data-action")) {
        try { tab.click(); } catch (_) { /* ignore */ }
        const deadline = Date.now() + 8000;
        while (Date.now() < deadline) {
          await sleep(300);
          const html = renderedRelatedListsHtml();
          if (html) {
            return {
              loginRequired: false,
              needVip: false,
              html,
            };
          }
        }
      }
    }
    return {
      loginRequired: false,
      needVip: true,
      html: "",
      pluginUnavailable: true,
      detail: viaPlugin.error || "",
    };
  }

  function openCommunity(initialTab = "reviews", context = {}) {
    const contextMovieId = context && context.movieId ? String(context.movieId) : "";
    const movieId = contextMovieId || getMovieId();
    if (!movieId) {
      showToast("当前不是 JavDB 作品页", "error");
      return;
    }
    const contextCode = context && context.code ? String(context.code) : "";
    const modal = openModal("JavDB 社区", {
      wide: true,
      badge: contextCode,
    });
    const bar = document.createElement("div");
    bar.className = "dbemby-community-bar";
    const tabs = document.createElement("div");
    tabs.className = "dbemby-tabs";
    const tabButtons = {};
    for (const [key, label] of [["reviews", "短评"], ["lists", "相关清单"]]) {
      const button = document.createElement("button");
      button.type = "button";
      button.className = "dbemby-tab";
      button.textContent = label;
      button.addEventListener("click", () => load(key));
      tabButtons[key] = button;
      tabs.append(button);
    }
    const actions = document.createElement("div");
    actions.className = "dbemby-community-actions";
    const refresh = document.createElement("button");
    refresh.type = "button";
    refresh.className = "dbemby-link-button";
    refresh.innerHTML = `${UI_ICONS.refresh}<span>刷新</span>`;
    const openPage = document.createElement("a");
    openPage.className = "dbemby-link-button";
    openPage.href = `${location.origin}/v/${encodeURIComponent(movieId)}`;
    openPage.target = "_blank";
    openPage.rel = "noopener noreferrer";
    openPage.innerHTML = `<span>在 JavDB 打开</span>${UI_ICONS.external}`;
    actions.append(refresh, openPage);
    bar.append(tabs, actions);
    const content = document.createElement("div");
    content.className = "dbemby-fragment";
    modal.body.append(bar, content);
    const cache = new Map();
    let currentTab = "";
    let requestId = 0;

    async function load(tab, force = false) {
      currentTab = tab;
      for (const [key, button] of Object.entries(tabButtons)) {
        button.classList.toggle("is-active", key === tab);
      }
      if (!force && cache.has(tab)) {
        render(cache.get(tab));
        return;
      }
      const myRequest = ++requestId;
      content.innerHTML = "";
      const loading = document.createElement("div");
      loading.className = "dbemby-loading";
      loading.innerHTML = '<span class="dbemby-spinner"></span><span>正在读取…</span>';
      content.append(loading);
      try {
        let result = await fetchJavdbFragment(movieId, tab);
        if (tab === "lists" && result.needVip) {
          result = await resolveRelatedListsFallback({ movieId, onDetailPage: getMovieId() === movieId });
        }
        if (myRequest !== requestId) return;
        cache.set(tab, result);
        render(result);
      } catch (error) {
        if (myRequest !== requestId) return;
        content.innerHTML = "";
        const box = document.createElement("div");
        box.className = "dbemby-error-box";
        box.textContent = error.message || String(error);
        content.append(box);
      }
    }

    function render(result) {
      content.innerHTML = "";
      let noteEl = null;
      if (result.note) {
        noteEl = document.createElement("div");
        noteEl.className = "dbemby-community-note";
        noteEl.textContent = result.note;
      }
      if (result.loginRequired) {
        const box = document.createElement("div");
        box.className = "dbemby-error-box";
        box.textContent = "需要登录 JavDB 才能查看这项内容。请先在 JavDB 登录，然后点击“刷新”。";
        const link = document.createElement("a");
        link.href = `${location.origin}/login`;
        link.target = "_blank";
        link.rel = "noopener noreferrer";
        link.textContent = "打开 JavDB 登录页 ↗";
        link.style.display = "inline-block";
        link.style.marginTop = "10px";
        box.append(link);
        content.append(box);
        if (noteEl) content.prepend(noteEl);
        return;
      }
      if (result.needVip && !result.html) {
        const box = document.createElement("div");
        box.className = "dbemby-error-box";
        box.textContent = "当前无法读取相关清单：JavDB 网页端需要 VIP，且没有检测到可用的 JAV老司机-新 插件运行时。启用该插件并刷新后，再点击上方的“刷新”。";
        content.append(box);
        if (noteEl) content.prepend(noteEl);
        return;
      }
      const sanitized = sanitizeFragment(result.html);
      if (!sanitized.trim()) {
        const empty = document.createElement("div");
        empty.className = "dbemby-muted";
        empty.textContent = "暂无内容。";
        content.append(empty);
        if (noteEl) content.prepend(noteEl);
        return;
      }
      content.innerHTML = sanitized;
      if (noteEl) content.prepend(noteEl);
    }

    refresh.addEventListener("click", () => load(currentTab || initialTab, true));
    load(initialTab || "reviews");
  }

  // ---------------------------------------------------------------------------
  // Settings (local browser preferences; server & trailer DB settings live in /admin)
  // ---------------------------------------------------------------------------
  function openSettingsModal() {
    const config = getConfig();
    const modal = openModal("JavDB 助手设置", {
      withFooter: true,
    });
    const form = document.createElement("div");

    function field(labelText, input, hintText = "") {
      const wrapper = document.createElement("div");
      wrapper.className = "dbemby-field";
      const label = document.createElement("label");
      label.textContent = labelText;
      wrapper.append(label, input);
      if (hintText) {
        const hint = document.createElement("div");
        hint.className = "dbemby-muted";
        hint.textContent = hintText;
        wrapper.append(hint);
      }
      return wrapper;
    }

    function checkRow(titleText, hintText, checked) {
      const label = document.createElement("label");
      label.className = "dbemby-check-row";
      const copy = document.createElement("div");
      copy.className = "dbemby-check-copy";
      const title = document.createElement("span");
      title.className = "dbemby-check-title";
      title.textContent = titleText;
      copy.append(title);
      if (hintText) {
        const hint = document.createElement("span");
        hint.className = "dbemby-muted";
        hint.textContent = hintText;
        copy.append(hint);
      }
      const input = document.createElement("input");
      input.type = "checkbox";
      input.checked = Boolean(checked);
      label.append(copy, input);
      return { row: label, input };
    }

    const srvSection = document.createElement("div");
    srvSection.className = "dbemby-settings-section";
    srvSection.textContent = "服务端连接";

    const serverUrlInput = document.createElement("input");
    serverUrlInput.className = "dbemby-input is-mono";
    serverUrlInput.value = config.serverUrl;
    serverUrlInput.placeholder = "http://192.168.1.164:11513";

    const tokenInput = document.createElement("input");
    tokenInput.className = "dbemby-input is-mono";
    tokenInput.type = "password";
    tokenInput.value = config.token;
    tokenInput.autocomplete = "off";
    tokenInput.placeholder = "DBEMBY_API_TOKEN";

    const prefDivider = document.createElement("div");
    prefDivider.className = "dbemby-settings-divider";

    const prefSection = document.createElement("div");
    prefSection.className = "dbemby-settings-section";
    prefSection.textContent = "播放器与交互";

    const playerGrid = document.createElement("div");
    playerGrid.className = "dbemby-form-grid";

    const playerSchemeSelect = document.createElement("select");
    playerSchemeSelect.className = "dbemby-select";
    for (const [val, label] of [
      ["mpv", "MPV (mpv://)"],
      ["mpv-handler", "MPV (mpv-handler://)"],
      ["potplayer", "PotPlayer (potplayer://)"],
      ["vlc", "VLC (vlc://)"],
      ["copy", "仅复制 302 短链"],
    ]) {
      const opt = document.createElement("option");
      opt.value = val;
      opt.textContent = label;
      if (config.playerScheme === val) opt.selected = true;
      playerSchemeSelect.append(opt);
    }

    const vrPlayerSchemeSelect = document.createElement("select");
    vrPlayerSchemeSelect.className = "dbemby-select";
    for (const [val, label] of [
      ["", "跟随服务端 / 2D 播放器"],
      ["potplayer", "PotPlayer (potplayer://)"],
      ["mpv", "MPV (mpv://)"],
      ["mpv-handler", "MPV (mpv-handler://)"],
      ["vlc", "VLC (vlc://)"],
      ["copy", "仅复制 302 短链"],
    ]) {
      const opt = document.createElement("option");
      opt.value = val;
      opt.textContent = label;
      if (config.vrPlayerScheme === val) opt.selected = true;
      vrPlayerSchemeSelect.append(opt);
    }

    playerGrid.append(
      field("2D 播放器", playerSchemeSelect),
      field("VR / 3D 播放器", vrPlayerSchemeSelect),
    );

    const behaviorGrid = document.createElement("div");
    behaviorGrid.className = "dbemby-form-grid";

    const missingBehaviorSelect = document.createElement("select");
    missingBehaviorSelect.className = "dbemby-select";
    for (const [val, label] of [
      ["manual", "手动挑选（弹窗按优先级预选最优）"],
      ["auto", "自动优选（预热锁定最优，点击马上推）"],
    ]) {
      const opt = document.createElement("option");
      opt.value = val;
      opt.textContent = label;
      if (config.playMissingBehavior === val) opt.selected = true;
      missingBehaviorSelect.append(opt);
    }

    const embyAutoPlaySelect = document.createElement("select");
    embyAutoPlaySelect.className = "dbemby-select";
    for (const [val, label] of [
      ["", `跟随服务端（当前：${serverRuntimeMeta.embyAutoPlay ? "开启" : "关闭"}）`],
      ["on", "开启（115 落地即播 + 并发入库 Emby）"],
      ["off", "关闭（仅静默入库 115 + Emby）"],
    ]) {
      const opt = document.createElement("option");
      opt.value = val;
      opt.textContent = label;
      if (config.embyAutoPlay === val) opt.selected = true;
      embyAutoPlaySelect.append(opt);
    }

    behaviorGrid.append(
      field("一键入库选种模式", missingBehaviorSelect),
      field("入库 Emby 时自动起播", embyAutoPlaySelect),
    );

    const extraGrid = document.createElement("div");
    extraGrid.className = "dbemby-form-grid";

    const translateModeSelect = document.createElement("select");
    translateModeSelect.className = "dbemby-select";
    const srvTransLabel = serverRuntimeMeta.translateMode === "auto"
      ? "自动"
      : serverRuntimeMeta.translateMode === "off"
        ? "关闭"
        : "点击";
    for (const [val, label] of [
      ["", `跟随服务端（当前：${srvTransLabel} · ${serverRuntimeMeta.translateProvider === "openai" ? "OpenAI" : "Google"}）`],
      ["auto", "自动翻译（详情 + 列表视口）"],
      ["click", "点击翻译（按需点击「译」）"],
      ["off", "关闭翻译"],
    ]) {
      const opt = document.createElement("option");
      opt.value = val;
      opt.textContent = label;
      if (config.translateMode === val) opt.selected = true;
      translateModeSelect.append(opt);
    }

    const magnetAutoSelect = document.createElement("select");
    magnetAutoSelect.className = "dbemby-select";
    for (const [val, label] of [
      ["", `跟随服务端（当前：${serverRuntimeMeta.magnetAutoSearch ? "自动" : "手动"}）`],
      ["on", "进入详情页自动聚合 4 站"],
      ["off", "手动点击「聚合 4 站搜索」"],
    ]) {
      const opt = document.createElement("option");
      opt.value = val;
      opt.textContent = label;
      if (config.magnetAutoSearch === val) opt.selected = true;
      magnetAutoSelect.append(opt);
    }

    extraGrid.append(
      field("标题翻译模式", translateModeSelect),
      field("磁力聚合搜索", magnetAutoSelect),
    );

    const prioDraft = getEffectiveMagnetPriorityRules().map((r) => ({ type: r.type, value: r.value || "" }));
    let prioDirty = false;
    const prioBox = document.createElement("div");
    prioBox.className = "dbemby-prio-box";
    const prioHead = document.createElement("div");
    prioHead.className = "dbemby-prio-head";
    const prioTitle = document.createElement("span");
    prioTitle.className = "dbemby-check-title";
    prioTitle.textContent = "磁力自动优选优先级（服务端同步）";
    const prioSub = document.createElement("span");
    prioSub.className = "dbemby-muted";
    prioSub.textContent = "按顺序逐级筛选，同分进下一级";
    prioHead.append(prioTitle, prioSub);

    const prioListEl = document.createElement("div");
    prioListEl.className = "dbemby-prio-list";

    const renderPrioEditor = () => {
      prioListEl.innerHTML = "";
      if (!prioDraft.length) {
        const empty = document.createElement("div");
        empty.className = "dbemby-muted";
        empty.textContent = "当前无自定义规则（将按页面原顺序选取首个有效视频）。";
        prioListEl.append(empty);
        return;
      }
      prioDraft.forEach((rule, idx) => {
        const row = document.createElement("div");
        row.className = "dbemby-prio-row";
        const rank = document.createElement("span");
        rank.className = "dbemby-prio-rank";
        rank.textContent = `#${idx + 1}`;
        const sel = document.createElement("select");
        sel.className = "dbemby-select";
        for (const [val, label] of MAGNET_PRIORITY_RULE_OPTIONS) {
          const opt = document.createElement("option");
          opt.value = val;
          opt.textContent = label;
          if (rule.type === val) opt.selected = true;
          sel.append(opt);
        }
        const kw = document.createElement("input");
        kw.className = "dbemby-input is-mono";
        kw.value = rule.value || "";
        kw.placeholder = rule.type === "exclude_keyword" ? "避开词，逗号分隔" : "如 LTX（不区分大小写）";
        kw.hidden = rule.type !== "keyword" && rule.type !== "exclude_keyword";
        sel.addEventListener("change", () => {
          prioDirty = true;
          prioDraft[idx].type = sel.value;
          const needsKw = sel.value === "keyword" || sel.value === "exclude_keyword";
          if (!needsKw) prioDraft[idx].value = "";
          kw.hidden = !needsKw;
          if (needsKw) kw.focus();
        });
        kw.addEventListener("input", () => {
          prioDirty = true;
          prioDraft[idx].value = kw.value;
        });

        const acts = document.createElement("div");
        acts.className = "dbemby-prio-acts";
        const upBtn = document.createElement("button");
        upBtn.type = "button";
        upBtn.className = "dbemby-mag-act is-ghost";
        upBtn.textContent = "↑";
        upBtn.disabled = idx === 0;
        upBtn.addEventListener("click", () => {
          if (idx <= 0) return;
          prioDirty = true;
          const tmp = prioDraft[idx - 1];
          prioDraft[idx - 1] = prioDraft[idx];
          prioDraft[idx] = tmp;
          renderPrioEditor();
        });
        const downBtn = document.createElement("button");
        downBtn.type = "button";
        downBtn.className = "dbemby-mag-act is-ghost";
        downBtn.textContent = "↓";
        downBtn.disabled = idx === prioDraft.length - 1;
        downBtn.addEventListener("click", () => {
          if (idx >= prioDraft.length - 1) return;
          prioDirty = true;
          const tmp = prioDraft[idx + 1];
          prioDraft[idx + 1] = prioDraft[idx];
          prioDraft[idx] = tmp;
          renderPrioEditor();
        });
        const delBtn = document.createElement("button");
        delBtn.type = "button";
        delBtn.className = "dbemby-mag-act is-ghost";
        delBtn.textContent = "✕";
        delBtn.addEventListener("click", () => {
          prioDirty = true;
          prioDraft.splice(idx, 1);
          renderPrioEditor();
        });
        acts.append(upBtn, downBtn, delBtn);
        row.append(rank, sel, kw, acts);
        prioListEl.append(row);
      });
    };
    renderPrioEditor();

    const prioFoot = document.createElement("div");
    prioFoot.className = "dbemby-prio-foot";
    const prioPresets = document.createElement("div");
    prioPresets.className = "dbemby-inline-actions";
    for (const [label, preset] of [
      ["LTX → 体积大", [{ type: "keyword", value: "LTX" }, { type: "size_desc", value: "" }]],
      ["LTX → 中字 → 体积大", [{ type: "keyword", value: "LTX" }, { type: "subtitle", value: "" }, { type: "size_desc", value: "" }]],
      ["中字 → 高清 → 体积大", [{ type: "subtitle", value: "" }, { type: "hd", value: "" }, { type: "size_desc", value: "" }]],
    ]) {
      const pBtn = document.createElement("button");
      pBtn.type = "button";
      pBtn.className = "dbemby-mag-act is-ghost";
      pBtn.textContent = label;
      pBtn.addEventListener("click", () => {
        prioDirty = true;
        prioDraft.splice(0, prioDraft.length, ...preset.map((r) => ({ ...r })));
        renderPrioEditor();
      });
      prioPresets.append(pBtn);
    }
    const addPrioBtn = document.createElement("button");
    addPrioBtn.type = "button";
    addPrioBtn.className = "dbemby-mag-act";
    addPrioBtn.textContent = "+ 添加规则";
    addPrioBtn.addEventListener("click", () => {
      if (prioDraft.length >= 12) return;
      prioDirty = true;
      prioDraft.push({ type: "keyword", value: "" });
      renderPrioEditor();
    });
    prioFoot.append(prioPresets, addPrioBtn);
    prioBox.append(prioHead, prioListEl, prioFoot);

    const multiWindowToggle = checkRow(
      "多窗口打开播放器",
      "播放 A 时再点 B，打开新窗口同时播放（支持 MPV / PotPlayer）",
      config.playerMultiWindow,
    );

    const prefetchToggle = checkRow(
      "预加载预告片",
      "进入详情页或悬停预告按钮时静默预取",
      config.trailerPrefetch,
    );

    form.append(
      srvSection,
      field("服务端地址", serverUrlInput),
      field("API Token", tokenInput),
      prefDivider,
      prefSection,
      playerGrid,
      behaviorGrid,
      extraGrid,
      prioBox,
      multiWindowToggle.row,
      prefetchToggle.row,
    );
    modal.body.append(form);

    const footLeft = document.createElement("div");
    footLeft.className = "dbemby-foot-left";
    const status = document.createElement("span");
    status.className = `dbemby-status-pill${config.token ? " is-success" : " is-warning"}`;
    const statusDot = document.createElement("span");
    statusDot.className = "dbemby-dot";
    const statusText = document.createElement("span");
    statusText.textContent = config.token ? "Token 已配置" : "尚未配置 Token";
    status.append(statusDot, statusText);
    footLeft.append(status);

    const setStatus = (text, kind = "") => {
      status.className = `dbemby-status-pill${kind ? ` is-${kind}` : ""}`;
      statusText.textContent = text;
    };

    const footRight = document.createElement("div");
    footRight.className = "dbemby-foot-right";
    const adminBtn = document.createElement("a");
    adminBtn.className = "dbemby-link-button";
    adminBtn.target = "_blank";
    adminBtn.rel = "noopener noreferrer";
    adminBtn.textContent = "服务端控制台 ↗";
    const syncAdminHref = () => {
      const base = normalizeServerUrl(serverUrlInput.value || config.serverUrl);
      adminBtn.href = base ? `${base}/admin` : "#";
    };
    syncAdminHref();
    serverUrlInput.addEventListener("input", syncAdminHref);

    const testBtn = document.createElement("button");
    testBtn.type = "button";
    testBtn.className = "dbemby-link-button";
    testBtn.textContent = "测试连接";
    const close = document.createElement("button");
    close.type = "button";
    close.className = "dbemby-ghost-btn";
    close.textContent = "关闭";
    const save = document.createElement("button");
    save.type = "button";
    save.className = "dbemby-primary-btn";
    save.textContent = "保存";
    footRight.append(adminBtn, testBtn, close, save);
    modal.footer.append(footLeft, footRight);

    save.addEventListener("click", async () => {
      if (prioDirty) {
        for (const r of prioDraft) {
          if ((r.type === "keyword" || r.type === "exclude_keyword") && !String(r.value || "").trim()) {
            setStatus("请为关键词优先级填写内容，或删除空白规则", "warning");
            return;
          }
        }
      }
      saveConfig({
        serverUrl: serverUrlInput.value,
        token: tokenInput.value,
        playerScheme: playerSchemeSelect.value,
        vrPlayerScheme: vrPlayerSchemeSelect.value,
        playerMultiWindow: multiWindowToggle.input.checked,
        playMissingBehavior: missingBehaviorSelect.value,
        embyAutoPlay: embyAutoPlaySelect.value,
        trailerPrefetch: prefetchToggle.input.checked,
        translateMode: translateModeSelect.value,
        magnetAutoSearch: magnetAutoSelect.value,
      });
      const nextBase = normalizeServerUrl(serverUrlInput.value);
      const nextToken = String(tokenInput.value || "").trim();
      if (prioDirty) {
        const cleanRules = normalizeMagnetPriorityRules(prioDraft, []);
        serverRuntimeMeta.magnetPriorityRules = cleanRules;
        try { GM_setValue("dbemby_server_magnet_prio_rules", cleanRules); } catch (_) {}
        if (nextBase && nextToken) {
          try {
            const res = await dbembyServerJson(nextBase, nextToken, "/api/settings", {
              method: "PUT",
              body: { magnetPriorityRules: cleanRules },
              timeout: 8000,
            });
            if (res && res.settings && Array.isArray(res.settings.magnetPriorityRules)) {
              serverRuntimeMeta.magnetPriorityRules = normalizeMagnetPriorityRules(res.settings.magnetPriorityRules, []);
              try { GM_setValue("dbemby_server_magnet_prio_rules", serverRuntimeMeta.magnetPriorityRules); } catch (_) {}
            }
          } catch (err) {
            showToast(`磁力规则同步服务端失败：${err.message || err}`, "error");
          }
        }
        prioDirty = false;
      }
      clearTrailerRuntimeCache();
      clearPlayIndexCache();
      abortServerLongPoll();
      activeServerBaseUrl = "";
      serverJobsRev = 0;
      refreshServerMeta(serverUrlInput.value, { force: true }).catch(() => {});
      if (nextBase && nextToken) {
        syncServerJobsOnce(nextBase).then((st) => {
          if (st && (st.hasRunningOrQueued || st.hasSuspended)) ensureServerJobsWatch(nextBase, st);
        }).catch(() => {});
      }
      reRankPrewarmedWorks();
      refreshDetailPrewarmBestMagnet();
      if (aggPanelState && typeof aggPanelState.renderAggList === "function") aggPanelState.renderAggList();
      refreshCurrentPagePlayIndicators(true);
      refreshTrackedEmbyButtonTitles();
      syncTitleTranslations(true);
      setStatus("已保存", "success");
      showToast("设置已保存");
    });
    close.addEventListener("click", () => modal.close());
    testBtn.addEventListener("click", async () => {
      testBtn.disabled = true;
      setStatus("正在连接 dbemby-115…", "info");
      try {
        const res = await testServerConnection(serverUrlInput.value, tokenInput.value);
        const tCount = res.trailerStats ? (res.trailerStats.items || 0) : 0;
        const loginNote = res.loggedIn ? "115 已登录" : "115 未登录";
        setStatus(`连接正常（${loginNote} · ${res.codes ?? 0} 部正片 · ${tCount} 部预告 · ${res.elapsedMs}ms）`, res.loggedIn ? "success" : "warning");
      } catch (error) {
        setStatus(`连接失败：${error.message || error}`, "error");
      } finally {
        testBtn.disabled = false;
      }
    });
  }

  // ---------------------------------------------------------------------------
  // 115 push modal
  // ---------------------------------------------------------------------------
  function extractMagnetsFromDocument(root = document) {
    const rows = [...root.querySelectorAll("#magnets-content .item")];
    const seen = new Set();
    const magnets = [];
    let index = 0;
    for (const row of rows) {
      const copyButton = row.querySelector(".copy-to-clipboard[data-clipboard-text]");
      const anchor = row.querySelector('a[href^="magnet:"], a[href^="ed2k://"]');
      const candidates = [
        copyButton?.getAttribute("data-clipboard-text") || "",
        anchor?.getAttribute("href") || "",
      ];
      const url = candidates.map((value) => String(value || "").trim()).find((value) => isExtractableDownloadUrl(value)) || "";
      if (!url || seen.has(url)) continue;
      seen.add(url);
      index += 1;
      const type = /^ed2k:\/\//i.test(url) ? "ed2k" : "magnet";
      const name = row.querySelector(".name")?.textContent?.trim() || anchor?.textContent?.trim() || linkName(url) || `链接 ${index}`;
      const meta = row.querySelector(".meta")?.textContent?.trim() || "";
      const dataSize = Number(row.getAttribute("data-size"));
      const size = meta || (Number.isFinite(dataSize) && dataSize > 0 ? `${dataSize} MB` : "");
      const files = row.getAttribute("data-files") || "";
      const date = row.querySelector(".date")?.textContent?.trim() || row.getAttribute("data-date") || "";
      const tags = [...row.querySelectorAll(".tags .tag")].map((tag) => tag.textContent.trim()).filter(Boolean);
      if (type === "ed2k" && !tags.some((tag) => /^ed2k$/i.test(tag))) tags.unshift("ED2K");
      const rank = Number(row.getAttribute("data-rank"));
      magnets.push({ url, type, name, size, files, date, tags, rank: Number.isFinite(rank) ? rank : index });
    }
    magnets.sort((a, b) => a.rank - b.rank);
    return magnets;
  }

  function getMagnets() {
    return extractMagnetsFromDocument(document);
  }

  const cardMagnetsCache = new Map();
  const cardMagnetsInflight = new Map();

  async function loadMagnetsForCard(movieId) {
    const key = String(movieId || "");
    if (!key) throw new Error("缺少影片 ID");
    const cached = cardMagnetsCache.get(key);
    if (cached && Date.now() - cached.at < 300000) return cached;
    if (cardMagnetsInflight.has(key)) return cardMagnetsInflight.get(key);
    const reqPromise = (async () => {
      const url = `${location.origin}/v/${encodeURIComponent(key)}`;
      const response = await gmRequest({
        method: "GET",
        url,
        headers: {
          Accept: "text/html,application/xhtml+xml",
        },
        withCredentials: true,
        timeout: 20000,
      });
      if (response.status < 200 || response.status >= 300) {
        throw new Error(`读取作品页失败：HTTP ${response.status}`);
      }
      let pathname = "";
      try {
        pathname = new URL(response.finalUrl || url, location.origin).pathname;
      } catch (_) {
        pathname = "";
      }
      if (/^\/login(?:\/|$)/i.test(pathname)) {
        throw new Error("需要登录 JavDB 才能读取磁力链接");
      }
      const doc = new DOMParser().parseFromString(response.responseText || "", "text/html");
      const entry = {
        magnets: extractMagnetsFromDocument(doc),
        hints: extractDetailPageHints(doc),
        nativePreview: extractJavdbPreviewFromDoc(doc, response.finalUrl || url),
        at: Date.now(),
      };
      if (entry.magnets.length > 0 || entry.hints || entry.nativePreview) {
        cardMagnetsCache.set(key, entry);
        if (cardMagnetsCache.size > 100) {
          cardMagnetsCache.delete(cardMagnetsCache.keys().next().value);
        }
      }
      return entry;
    })().finally(() => {
      cardMagnetsInflight.delete(key);
    });
    cardMagnetsInflight.set(key, reqPromise);
    return reqPromise;
  }

  function mergedItemsToModalMagnets(merged) {
    return (Array.isArray(merged) ? merged : []).map((m) => ({
      url: m.maglink,
      type: m.isEd2k ? "ed2k" : "magnet",
      name: m.title,
      size: m.size,
      sizeBytes: m.sizeBytes,
      files: m.files,
      date: m.date,
      dateMs: m.dateMs,
      tags: m.tags,
      hasNative: m.hasNative,
      sourceCount: m.sourceCount,
      sources: m.sources,
    }));
  }

  function getDetailModalMagnets(code = "") {
    const targetCode = code || getPageCode();
    if (
      getMovieId()
      && aggPanelState
      && (!targetCode || codesEquivalent(aggPanelState.code, targetCode))
      && typeof aggPanelState.getMerged === "function"
    ) {
      return mergedItemsToModalMagnets(aggPanelState.getMerged());
    }
    return getMagnets();
  }

  function open115Modal(options = {}) {
    const context = options && options.context ? options.context : null;
    const code = (context && context.code) || getPageCode();
    if (!code) {
      showToast("没有识别到当前作品的番号", "error");
      return;
    }
    const config = getConfig();
    const magnets = Array.isArray(options.magnets) ? options.magnets : getDetailModalMagnets(code);
    const modal = openModal("115 离线推送", {
      wide: true,
      badge: code,
      withFooter: true,
    });
    let noticeEl = null;
    if (options.notice) {
      noticeEl = document.createElement("div");
      noticeEl.className = "dbemby-warning-box";
      noticeEl.style.marginTop = "0";
      noticeEl.style.marginBottom = "12px";
      noticeEl.textContent = options.notice;
    }

    const pushBar = document.createElement("div");
    pushBar.className = "dbemby-push-bar";
    const codeField = document.createElement("div");
    codeField.className = "dbemby-field";
    const codeLabel = document.createElement("label");
    codeLabel.textContent = "归档番号";
    const codeInput = document.createElement("input");
    codeInput.className = "dbemby-input is-mono";
    codeInput.type = "text";
    codeInput.value = code;
    codeInput.spellcheck = false;
    codeField.append(codeLabel, codeInput);

    const pathWrap = document.createElement("div");
    pathWrap.className = "dbemby-path-preview";
    const pathLabel = document.createElement("div");
    pathLabel.className = "dbemby-path-preview-label";
    const pathLabelText = document.createElement("span");
    pathLabelText.textContent = "直落归档路径";
    const preheatHint = document.createElement("span");
    preheatHint.className = "dbemby-preheat-hint";
    pathLabel.append(pathLabelText, preheatHint);
    const pathCode = document.createElement("div");
    pathCode.className = "dbemby-path-code";
    pathWrap.append(pathLabel, pathCode);
    pushBar.append(codeField, pathWrap);

    let thresholdBadgeRef = null;
    let autoPlayTextRef = null;
    const refreshIntro = () => {
      let targetCode = code;
      try {
        targetCode = normalizeCodeInput(codeInput.value.trim() || code);
      } catch (error) {
        pathCode.classList.add("is-error");
        pathCode.textContent = `番号无效：${error.message || error}`;
        preheatHint.textContent = "";
        return;
      }
      pathCode.classList.remove("is-error");
      pathCode.textContent = targetDirFor(serverRuntimeMeta.root, targetCode);
      if (modal.badgeEl) modal.badgeEl.textContent = targetCode;
      if (thresholdBadgeRef) thresholdBadgeRef.textContent = `阈值 ${serverRuntimeMeta.minSizeMb} MB`;
      if (autoPlayTextRef) {
        const liveLabel = getPlayerLabelFor(targetCode, null, "", getConfig());
        autoPlayTextRef.textContent = `归档拿到 pickcode 后立即入库并用 ${liveLabel} 自动起播`;
      }
    };
    preheatHint.className = `dbemby-preheat-hint${config.serverUrl && config.token ? " is-ready" : ""}`;
    preheatHint.textContent = config.serverUrl && config.token ? "dbemby-115 服务端就绪 · 一键直推" : "请先配置服务端地址与 Token";
    refreshIntro();
    codeInput.addEventListener("input", refreshIntro);
    if (config.serverUrl) {
      refreshServerMeta(config.serverUrl).then(() => {
        if (pathCode.isConnected) refreshIntro();
      }).catch(() => {});
    }

    const listHeader = document.createElement("div");
    listHeader.className = "dbemby-section-label";
    const listTitle = document.createElement("span");
    listTitle.textContent = "可用资源";
    const listHeaderRight = document.createElement("div");
    listHeaderRight.className = "dbemby-inline-actions";
    const modalAggBtn = document.createElement("button");
    modalAggBtn.type = "button";
    modalAggBtn.className = "dbemby-mag-act";
    modalAggBtn.innerHTML = `${UI_ICONS.search}<span>聚合 4 站搜索</span>`;
    const listCount = document.createElement("span");
    listCount.className = "dbemby-badge dbemby-badge-mono is-subtle";
    listCount.textContent = `${magnets.length} 条`;
    listHeaderRight.append(modalAggBtn, listCount);
    listHeader.append(listTitle, listHeaderRight);

    const list = document.createElement("div");
    list.className = "dbemby-magnet-list";
    const rowElements = [];
    const seenKeys = new Set();
    let selectedValue = "";
    const syncSelectedRow = () => {
      for (const { label, radio } of rowElements) {
        label.classList.toggle("is-selected", radio.checked);
      }
    };
    const appendModalMagnetRow = (magnet, selectByDefault = false) => {
      const key = magnetHashOf(magnet.url) || `url:${String(magnet.url || "").toLowerCase()}`;
      if (!magnet.url || seenKeys.has(key)) return false;
      seenKeys.add(key);
      const label = document.createElement("label");
      label.className = "dbemby-magnet-row";
      const radio = document.createElement("input");
      radio.type = "radio";
      radio.name = "dbemby-magnet";
      radio.value = magnet.url;
      if (selectByDefault) {
        radio.checked = true;
        selectedValue = magnet.url;
        label.classList.add("is-selected");
      }
      radio.addEventListener("change", () => {
        selectedValue = radio.value;
        syncSelectedRow();
      });
      rowElements.push({ label, radio });
      const main = document.createElement("div");
      main.className = "dbemby-magnet-main";
      const name = document.createElement("div");
      name.className = "dbemby-magnet-name";
      name.textContent = magnet.name;
      const meta = document.createElement("div");
      meta.className = "dbemby-magnet-meta";
      if (magnet._bestPick) {
        const bestEl = document.createElement("span");
        bestEl.className = "dbemby-badge is-best-pick";
        bestEl.textContent = "★ 优选";
        if (magnet._bestSummary) bestEl.title = `按自定义优先级自动预选（${magnet._bestSummary}）`;
        meta.append(bestEl);
      }
      const tags = Array.isArray(magnet.tags) ? magnet.tags : [];
      const hasProtocolTag = tags.some((tag) => /^(ed2k|magnet)$/i.test(tag));
      if (!hasProtocolTag) {
        const protoBadge = document.createElement("span");
        protoBadge.className = `dbemby-badge dbemby-badge-mono${magnet.type === "ed2k" ? " is-ed2k" : " is-subtle"}`;
        protoBadge.textContent = magnet.type === "ed2k" ? "ED2K" : "Magnet";
        meta.append(protoBadge);
      }
      if (Array.isArray(magnet.sources)) {
        for (const src of magnet.sources) {
          const sEl = document.createElement("span");
          sEl.className = `dbemby-agg-src${src.key === "javdb" ? " is-native" : ""}`;
          sEl.textContent = src.label || src.key;
          meta.append(sEl);
        }
      }
      for (const tag of tags) {
        const tagEl = document.createElement("span");
        tagEl.className = `dbemby-badge${/^ed2k$/i.test(tag) ? " dbemby-badge-mono is-ed2k" : ""}`;
        tagEl.textContent = tag;
        meta.append(tagEl);
      }
      const filesText = magnet.files && !/文件/.test(magnet.size || "") ? `${magnet.files} 个文件` : "";
      const infoParts = [magnet.size, filesText, magnet.date].filter(Boolean);
      if (infoParts.length) {
        const textEl = document.createElement("span");
        textEl.className = "dbemby-magnet-meta-text";
        textEl.textContent = infoParts.join(" · ");
        meta.append(textEl);
      }
      main.append(name, meta);
      label.append(radio, main);
      list.append(label);
      return true;
    };

    if (magnets.length) {
      const ranked = rankMagnetCandidates(magnets);
      ranked.forEach((entry, rankIdx) => {
        const m = { ...entry.raw };
        if (!m.url && entry.url) m.url = entry.url;
        if (!m.name && entry.name) m.name = entry.name;
        if (rankIdx === 0) {
          m._bestPick = true;
          m._bestSummary = entry.matchSummary || "";
        }
        appendModalMagnetRow(m, rankIdx === 0);
      });
    } else {
      const empty = document.createElement("div");
      empty.className = "dbemby-error-box";
      empty.textContent = "未识别到原生磁力或 ED2K 链接，可点击右上角「聚合 4 站搜索」或在下方手动粘贴。";
      list.append(empty);
    }

    modalAggBtn.addEventListener("click", async () => {
      const queryCode = codeInput.value.trim() || code;
      if (!queryCode) return;
      modalAggBtn.disabled = true;
      modalAggBtn.innerHTML = `${UI_ICONS.search}<span>聚合中…</span>`;
      try {
        const res = await searchAggregatedMagnets(queryCode);
        const items = Array.isArray(res?.items) ? res.items : [];
        let added = 0;
        if (items.length && !rowElements.length) {
          list.innerHTML = "";
        }
        for (const it of items) {
          const ok = appendModalMagnetRow({
            url: it.maglink,
            type: it.isEd2k ? "ed2k" : "magnet",
            name: it.title || linkName(it.maglink) || "磁力资源",
            size: it.size || "",
            files: it.files || "",
            date: it.date || "",
            tags: detectMagnetTags(it.title || "", it.maglink, it.isLtx ? ["LTX"] : []),
            sources: it.sources || [],
          }, rowElements.length === 0);
          if (ok) added += 1;
        }
        listCount.textContent = `${rowElements.length} 条`;
        showToast(added > 0 ? `聚合新增 ${added} 条站外去重资源` : `聚合完成（共 ${items.length} 条，均已在列表中）`);
      } catch (err) {
        showToast(`聚合搜索失败：${err.message || err}`, "error");
      } finally {
        if (modalAggBtn.isConnected) {
          modalAggBtn.disabled = false;
          modalAggBtn.innerHTML = `${UI_ICONS.search}<span>聚合 4 站搜索</span>`;
        }
      }
    });

    const manualField = document.createElement("div");
    manualField.className = "dbemby-field";
    const manualLabel = document.createElement("label");
    manualLabel.textContent = "手动链接（可选，填写后优先使用）";
    const manual = document.createElement("textarea");
    manual.className = "dbemby-textarea is-mono";
    manual.placeholder = "粘贴 magnet: / ed2k:// / https:// / ftp:// 链接…";
    manualField.append(manualLabel, manual);

    const autoPlayLabel = document.createElement("label");
    autoPlayLabel.className = "dbemby-push-autoplay";
    const autoPlayInput = document.createElement("input");
    autoPlayInput.type = "checkbox";
    autoPlayInput.checked = Boolean(options.autoPlayAfterPush);
    const playerLabel = getPlayerLabelFor(code, null, "", config);
    const autoPlayText = document.createElement("span");
    autoPlayText.textContent = `归档拿到 pickcode 后立即入库并用 ${playerLabel} 自动起播`;
    autoPlayTextRef = autoPlayText;
    autoPlayLabel.append(autoPlayInput, autoPlayText);

    const embySyncLabel = document.createElement("label");
    embySyncLabel.className = "dbemby-push-autoplay";
    const embySyncInput = document.createElement("input");
    embySyncInput.type = "checkbox";
    embySyncInput.checked = Boolean(options.embySync);
    const embySyncText = document.createElement("span");
    embySyncText.textContent = "同时开启多线程并发：MTT 预刮削 + 生成 STRM 并精准扫库入库 Emby";
    embySyncLabel.append(embySyncInput, embySyncText);

    if (noticeEl) modal.body.append(noticeEl);
    modal.body.append(pushBar, listHeader, list, manualField);
    if (config.serverUrl) {
      modal.body.append(autoPlayLabel);
      if (options.embySync || serverRuntimeMeta.embyEnabled) {
        modal.body.append(embySyncLabel);
      }
    }

    const footLeft = document.createElement("div");
    footLeft.className = "dbemby-foot-left";
    const statusPill = document.createElement("span");
    statusPill.className = `dbemby-status-pill${config.token ? " is-success" : " is-warning"}`;
    const dot = document.createElement("span");
    dot.className = "dbemby-dot";
    const statusLabel = document.createElement("span");
    statusLabel.textContent = config.token ? "Token 已配置" : "尚未配置 API Token";
    statusPill.append(dot, statusLabel);
    const thresholdBadge = document.createElement("span");
    thresholdBadge.className = "dbemby-badge dbemby-badge-mono is-subtle";
    thresholdBadge.textContent = `阈值 ${serverRuntimeMeta.minSizeMb} MB`;
    thresholdBadgeRef = thresholdBadge;
    footLeft.append(statusPill, thresholdBadge);

    const footRight = document.createElement("div");
    footRight.className = "dbemby-foot-right";
    const settings = document.createElement("button");
    settings.type = "button";
    settings.className = "dbemby-link-button";
    settings.innerHTML = `${UI_ICONS.settings}<span>设置</span>`;
    const start = document.createElement("button");
    start.type = "button";
    start.className = "dbemby-primary-btn";
    start.innerHTML = `${UI_ICONS.cloudPush}<span>开始推送并整理</span>`;
    footRight.append(settings, start);
    modal.footer.append(footLeft, footRight);

    settings.addEventListener("click", openSettingsModal);
    const executePush = () => {
      const magnet = manual.value.trim() || selectedValue;
      if (!magnet) {
        showToast("请选择一条链接或手动粘贴链接", "error");
        return;
      }
      if (!/^(magnet:|ed2k:\/\/|https?:\/\/|ftp:\/\/)/i.test(magnet)) {
        showToast("链接格式不支持", "error");
        return;
      }
      const liveCfg = getConfig();
      if (!liveCfg.serverUrl || !liveCfg.token) {
        showToast("请先配置 dbemby-115 服务地址与 API Token", "error");
        openSettingsModal();
        return;
      }
      let targetCode;
      try {
        targetCode = normalizeCodeInput(codeInput.value.trim() || code);
      } catch (error) {
        showToast(`番号无效：${error.message || error}`, "error");
        return;
      }
      const trayAnchor = getPushTrayAnchor();
      modal.shrinkToRight(trayAnchor);
      enqueuePushJob({
        code: targetCode,
        magnet,
        autoPlay: autoPlayInput.checked,
        embySync: embySyncInput.checked,
        hints: options.hints || null,
        forceRescrape: Boolean(options.forceRescrape),
        context: context || { code: targetCode },
      });
    };
    start.addEventListener("click", executePush);
  }

  // ---------------------------------------------------------------------------
  // Right-side Floating Push Queue Tray (dbemby-115 server-backed, zero-latency long-poll,
  // animated FIFO, slow-task auto-suspension, compact done rows with auto-fade, anti-hijack play)
  // ---------------------------------------------------------------------------
  const PUSH_TRAY_COLLAPSED_KEY = "dbemby_tray_collapsed";
  const PUSH_AUTO_LAUNCH_KEY = "dbemby_auto_launch_v1";
  const PUSH_TAB_ID = `tab_${Math.random().toString(36).slice(2, 9)}_${Date.now().toString(36)}`;
  const PUSH_DONE_FADE_MS = 18000;
  const PUSH_DONE_HOVER_GRACE_MS = 4500;
  const PUSH_SUSPEND_POLL_MS = 20000;

  const dismissedServerJobIds = new Set();
  let activeServerBaseUrl = "";
  let serverJobsRev = 0;
  let serverLongPollRunning = false;
  let serverLongPollHandle = null;
  let serverSuspendTimer = null;
  let pageUnloading = false;

  function readAutoLaunchStore() {
    if (typeof GM_getValue !== "function") return {};
    const raw = GM_getValue(PUSH_AUTO_LAUNCH_KEY, null);
    if (!raw || typeof raw !== "object") return {};
    const now = Date.now();
    const cleaned = {};
    for (const [k, v] of Object.entries(raw)) {
      if (v && typeof v === "object" && now - Number(v.at || 0) < 10 * 60 * 1000) {
        cleaned[k] = v;
      }
    }
    return cleaned;
  }

  function writeAutoLaunchStore(map) {
    if (typeof GM_setValue !== "function") return;
    try {
      GM_setValue(PUSH_AUTO_LAUNCH_KEY, map);
    } catch (_) {
      // ignore
    }
  }

  function recordAutoPlayIntent(jobId, code) {
    if (!jobId) return;
    const map = readAutoLaunchStore();
    map[String(jobId)] = {
      code: String(code || ""),
      tabId: PUSH_TAB_ID,
      at: Date.now(),
      launched: false,
      canceled: false,
    };
    writeAutoLaunchStore(map);
  }

  function cancelAutoPlayIntent(jobId) {
    if (!jobId) return;
    const id = String(jobId);
    const map = readAutoLaunchStore();
    const entry = map[id];
    if (entry && !entry.launched && !entry.canceled) {
      entry.canceled = true;
      writeAutoLaunchStore(map);
    }
  }

  function cancelAllAutoPlayIntents(exceptCode = "") {
    const map = readAutoLaunchStore();
    let changed = false;
    for (const entry of Object.values(map)) {
      if (!entry || entry.launched || entry.canceled) continue;
      if (exceptCode && entry.code && codesEquivalent(entry.code, exceptCode)) continue;
      entry.canceled = true;
      changed = true;
    }
    if (changed) writeAutoLaunchStore(map);
  }

  function tryClaimAutoPlayLaunch(serverJob, { allowNonOrigin = false } = {}) {
    if (!serverJob || !serverJob.id || !serverJob.playRecord) return false;
    const id = String(serverJob.id);
    const map = readAutoLaunchStore();
    const intent = map[id];
    if (!intent || intent.launched || intent.canceled) return false;
    const isOriginTab = intent.tabId === PUSH_TAB_ID;
    if (!isOriginTab && !allowNonOrigin) return false;
    intent.launched = true;
    intent.launchedAt = Date.now();
    intent.launchedBy = PUSH_TAB_ID;
    writeAutoLaunchStore(map);
    return true;
  }

  function hasPendingRemoteAutoPlayIntent(jobId) {
    if (!jobId) return false;
    const intent = readAutoLaunchStore()[String(jobId)];
    return Boolean(intent && !intent.launched && !intent.canceled && intent.tabId !== PUSH_TAB_ID);
  }

  function hasAnyActiveAutoPlayIntent() {
    const map = readAutoLaunchStore();
    for (const entry of Object.values(map)) {
      if (entry && !entry.launched && !entry.canceled) return true;
    }
    return false;
  }

  let serverLongPollGen = 0;

  function isEmbySyncPending(j) {
    if (!j || !j.embySync || j.status !== "done") return false;
    const st = String(j.embyStatus || "");
    if (!st || st === "ready" || st === "error") return false;
    if (j.finishedAt && Date.now() - Number(j.finishedAt) > 90000) return false;
    return true;
  }

  function abortServerLongPoll() {
    serverLongPollGen += 1;
    serverLongPollRunning = false;
    if (serverLongPollHandle && typeof serverLongPollHandle.abort === "function") {
      try {
        serverLongPollHandle.abort();
      } catch (_) {
        // ignore
      }
    }
    serverLongPollHandle = null;
    if (serverSuspendTimer) {
      clearTimeout(serverSuspendTimer);
      serverSuspendTimer = null;
    }
  }

  const pushJobs = [];
  let pushTrayCollapsed = typeof GM_getValue === "function" ? Boolean(GM_getValue(PUSH_TRAY_COLLAPSED_KEY, false)) : false;
  let pushTrayHovered = false;
  let pushTrayDom = null;
  let queuePersistenceReady = false;

  function saveTrayCollapsedState() {
    if (typeof GM_setValue === "function") {
      try { GM_setValue(PUSH_TRAY_COLLAPSED_KEY, Boolean(pushTrayCollapsed)); } catch (_) {}
    }
  }

  function compactPlayRecord(rec) {
    if (!rec || typeof rec !== "object") return null;
    const shortUrl = String(rec.shortUrl || "").trim();
    const m3uUrl = String(rec.m3uUrl || "").trim();
    if (!shortUrl && !m3uUrl) return null;
    const items = Array.isArray(rec.items)
      ? rec.items.slice(0, 12).map((it) => ({
          pickCode: String(it.pickCode || ""),
          fileName: String(it.fileName || ""),
          fileSize: Number(it.fileSize || 0),
          partIndex: Number(it.partIndex || 0),
          isVr: Boolean(it.isVr),
          shortUrl: String(it.shortUrl || ""),
        }))
      : [];
    return {
      shortUrl,
      m3uUrl,
      isMultiPart: Boolean(rec.isMultiPart || items.length > 1),
      count: Number(rec.count || items.length || 1),
      items,
    };
  }

  function clearJobFadeTimer(job) {
    if (job && job.fadeTimer) {
      clearTimeout(job.fadeTimer);
      job.fadeTimer = null;
    }
  }

  function fadeOutAndRemoveJob(job) {
    if (!job || job.fadingOut || job.status !== "done") return;
    if (pushTrayHovered) {
      job.fadePausedRemainingMs = PUSH_DONE_HOVER_GRACE_MS;
      return;
    }
    clearJobFadeTimer(job);
    job.fadingOut = true;
    const finishRemove = () => {
      if (job.id) dismissedServerJobIds.add(String(job.id));
      const idx = pushJobs.indexOf(job);
      if (idx >= 0) pushJobs.splice(idx, 1);
      if (job.els && job.els.card) job.els.card.remove();
      renderPushTrayChrome();
    };
    if (job.els && job.els.card && job.els.card.isConnected) {
      job.els.card.classList.add("is-fading-out");
      setTimeout(finishRemove, 350);
    } else {
      finishRemove();
    }
  }

  function scheduleJobFade(job) {
    clearJobFadeTimer(job);
    // Only completed ("done") jobs auto-fade; suspended / error / running / queued NEVER auto-fade!
    if (!job || job.status !== "done" || job.fadingOut) return;
    const now = Date.now();
    if (!job.finishedAt) job.finishedAt = now;
    const naturalRemaining = Math.max(0, PUSH_DONE_FADE_MS - (now - job.finishedAt));
    const remaining = job.fadePausedRemainingMs != null ? job.fadePausedRemainingMs : naturalRemaining;
    if (pushTrayHovered) {
      job.fadePausedRemainingMs = Math.max(PUSH_DONE_HOVER_GRACE_MS, remaining);
      return;
    }
    job.fadePausedRemainingMs = null;
    if (remaining <= 0) {
      fadeOutAndRemoveJob(job);
      return;
    }
    job.fadeTimer = setTimeout(() => {
      job.fadeTimer = null;
      fadeOutAndRemoveJob(job);
    }, remaining);
  }

  function pauseAllDoneFades() {
    pushTrayHovered = true;
    const now = Date.now();
    for (const job of pushJobs) {
      if (job.status !== "done" || job.fadingOut) continue;
      clearJobFadeTimer(job);
      const elapsed = job.finishedAt ? now - job.finishedAt : 0;
      const remaining = Math.max(PUSH_DONE_HOVER_GRACE_MS, PUSH_DONE_FADE_MS - elapsed);
      job.fadePausedRemainingMs = remaining;
    }
  }

  function resumeAllDoneFades() {
    pushTrayHovered = false;
    for (const job of pushJobs) {
      if (job.status !== "done" || job.fadingOut) continue;
      scheduleJobFade(job);
    }
  }

    function cancelOtherAutoPlayJobs(exceptCode = "") {
    cancelAllAutoPlayIntents(exceptCode);
    for (const job of pushJobs) {
      if (job.status !== "running" && job.status !== "queued") continue;
      if (!job.autoPlay) continue;
      if (exceptCode && codesEquivalent(job.code, exceptCode)) continue;
      job.autoPlay = false;
    }
  }

  function syncPushTrayDockOffset() {
    if (!pushTrayDom || !pushTrayDom.root) return;
    const hasDetail = Boolean(document.getElementById("dbemby-dock"));
    const hasList = Boolean(document.getElementById("dbemby-list-dock"));
    pushTrayDom.root.classList.toggle("has-detail-dock", hasDetail);
    pushTrayDom.root.classList.toggle("has-list-dock", !hasDetail && hasList);
  }

  function ensurePushTray() {
    if (pushTrayDom && pushTrayDom.root.isConnected) {
      syncPushTrayDockOffset();
      return pushTrayDom;
    }
    injectStyles();
    const root = document.createElement("div");
    root.id = "dbemby-push-tray";
    root.hidden = true;
    root.addEventListener("mouseenter", pauseAllDoneFades);
    root.addEventListener("mouseleave", resumeAllDoneFades);

    const panel = document.createElement("div");
    panel.className = "dbemby-tray-panel";

    const head = document.createElement("div");
    head.className = "dbemby-tray-head";
    const headLeft = document.createElement("div");
    headLeft.className = "dbemby-tray-head-left";
    const dot = document.createElement("span");
    dot.className = "dbemby-tray-dot";
    const title = document.createElement("span");
    title.className = "dbemby-tray-title";
    title.textContent = "115 推送队列";
    const summary = document.createElement("span");
    summary.className = "dbemby-tray-summary";
    headLeft.append(dot, title, summary);

    const headActions = document.createElement("div");
    headActions.className = "dbemby-tray-head-actions";
    const clearDoneBtn = document.createElement("button");
    clearDoneBtn.type = "button";
    clearDoneBtn.className = "dbemby-tray-icon-btn";
    clearDoneBtn.textContent = "清空完成";
    clearDoneBtn.hidden = true;
    clearDoneBtn.addEventListener("click", () => clearFinishedPushJobs());

    const collapseBtn = document.createElement("button");
    collapseBtn.type = "button";
    collapseBtn.className = "dbemby-tray-icon-btn";
    collapseBtn.title = "收起为右侧悬浮胶囊";
    collapseBtn.setAttribute("aria-label", "收起为右侧悬浮胶囊");
    collapseBtn.innerHTML = UI_ICONS.collapse;
    collapseBtn.addEventListener("click", () => {
      pushTrayCollapsed = true;
      renderPushTrayChrome();
      saveTrayCollapsedState();
    });
    headActions.append(clearDoneBtn, collapseBtn);
    head.append(headLeft, headActions);

    const list = document.createElement("div");
    list.className = "dbemby-tray-list";
    panel.append(head, list);

    const pill = document.createElement("button");
    pill.type = "button";
    pill.className = "dbemby-tray-pill";
    pill.hidden = true;
    pill.title = "展开 115 推送队列";
    const pillDot = document.createElement("span");
    pillDot.className = "dbemby-tray-dot";
    const pillCopy = document.createElement("div");
    pillCopy.className = "dbemby-tray-pill-copy";
    const pillCode = document.createElement("span");
    pillCode.className = "dbemby-tray-pill-code";
    const pillTicker = document.createElement("span");
    pillTicker.className = "dbemby-tray-pill-ticker";
    pillCopy.append(pillCode, pillTicker);
    const pillCount = document.createElement("span");
    pillCount.className = "dbemby-tray-pill-count";
    pill.append(pillDot, pillCopy, pillCount);
    pill.addEventListener("click", () => {
      pushTrayCollapsed = false;
      renderPushTrayChrome();
      saveTrayCollapsedState();
    });

    root.append(panel, pill);
    document.body.append(root);
    pushTrayDom = { root, panel, list, dot, summary, clearDoneBtn, pill, pillDot, pillCode, pillTicker, pillCount };
    syncPushTrayDockOffset();
    return pushTrayDom;
  }

  function getPushTrayAnchor() {
    if (!pushTrayDom || !pushTrayDom.root.isConnected || pushTrayDom.root.hidden) return null;
    return pushTrayCollapsed ? pushTrayDom.pill : pushTrayDom.panel;
  }

  function inferJobProgress(line, current = 10) {
    const text = String(line || "");
    if (/读取.*磁力|自动优选/.test(text)) return Math.max(current, 14);
    if (/复用 MCP|已连接 MCP|直落目标目录|续接已提交/.test(text)) return Math.max(current, 24);
    if (/已直接提交离线/.test(text)) return Math.max(current, 38);
    if (/downloading|等待离线任务/.test(text)) return Math.max(current, 52);
    if (/finished|离线阶段已完成|后台检测到 115 离线完成/.test(text)) return Math.max(current, 68);
    if (/发现 .* 个新文件|筛选完成/.test(text)) return Math.max(current, 78);
    if (/已写入播放索引|已抢先唤起/.test(text)) return Math.max(current, 92);
    if (/^完成/.test(text)) return 100;
    return current;
  }

  function renderPushTrayChrome() {
    if (!pushTrayDom || !pushTrayDom.root.isConnected) return;
    syncPushTrayDockOffset();
    const visibleJobs = pushJobs.filter((j) => !j.fadingOut);
    if (!visibleJobs.length) {
      pushTrayDom.root.hidden = true;
      return;
    }
    pushTrayDom.root.hidden = false;
    pushTrayDom.panel.hidden = pushTrayCollapsed;
    pushTrayDom.pill.hidden = !pushTrayCollapsed;

    const running = visibleJobs.find((j) => j.status === "running") || null;
    const queuedList = visibleJobs.filter((j) => j.status === "queued");
    const suspendedList = visibleJobs.filter((j) => j.status === "suspended");
    const finishedCount = visibleJobs.filter((j) => j.status === "done" || j.status === "error").length;
    const hasError = visibleJobs.some((j) => j.status === "error");

    const dotState = running || queuedList.length
      ? "is-running"
      : suspendedList.length
        ? "is-warning"
        : hasError
          ? "is-error"
          : "is-done";
    pushTrayDom.dot.className = `dbemby-tray-dot ${dotState}`;
    pushTrayDom.pillDot.className = `dbemby-tray-dot ${dotState}`;

    const parts = [];
    if (running) parts.push("1 运行");
    if (queuedList.length) parts.push(`${queuedList.length} 排队`);
    if (suspendedList.length) parts.push(`${suspendedList.length} 挂起`);
    if (!parts.length) parts.push(`${visibleJobs.length} 条记录`);
    pushTrayDom.summary.textContent = parts.join(" · ");
    pushTrayDom.clearDoneBtn.hidden = finishedCount === 0;

    // Update queue position badges smoothly on all queued cards
    queuedList.forEach((job, idx) => {
      if (job.els && job.els.badge) {
        job.els.badge.textContent = `排队 #${idx + 1}`;
      }
    });

    // Update collapsed pill live ticker
    const focusJob = running || queuedList[0] || suspendedList[0] || visibleJobs[visibleJobs.length - 1];
    if (focusJob) {
      pushTrayDom.pillCode.textContent = focusJob.code;
      if (focusJob.status === "suspended") {
        const pct = Number(focusJob.suspendedTask?.percent || 0);
        pushTrayDom.pillTicker.textContent = `挂起等待离线 (${pct.toFixed(1)}%)`;
      } else if (focusJob.status === "done") {
        pushTrayDom.pillTicker.textContent = "已完成 · 点击展开播放";
      } else {
        pushTrayDom.pillTicker.textContent = focusJob.latestLine || (focusJob.status === "queued" ? "排队等待推送…" : "处理中…");
      }
    }
    const activeTotal = (running ? 1 : 0) + queuedList.length + suspendedList.length;
    pushTrayDom.pillCount.textContent = activeTotal > 0 ? String(activeTotal) : String(visibleJobs.length);
  }

  function updateJobCardVisual(job) {
    if (!job.els) return;
    const { card, badge, barFill, subnote, codeWrap } = job.els;
    card.classList.remove("is-queued", "is-running", "is-done", "is-suspended", "is-error");
    badge.classList.remove("is-running", "is-done", "is-suspended", "is-error");

    if (job.status === "queued") {
      card.classList.add("is-queued");
      const qIdx = pushJobs.filter((j) => j.status === "queued").indexOf(job) + 1;
      badge.textContent = `排队 #${Math.max(1, qIdx)}`;
      codeWrap.title = job.latestLine || "排队等待推送";
    } else if (job.status === "running") {
      card.classList.add("is-running");
      badge.classList.add("is-running");
      badge.textContent = job.launchedEarly ? "已起播 · 收尾中" : "推送中";
      codeWrap.title = job.code;
    } else if (job.status === "done") {
      card.classList.add("is-done");
      if (isEmbySyncPending(job)) {
        badge.classList.add("is-running");
        badge.textContent = job.launchedEarly ? "已起播 · Emby 入库中" : "Emby 入库中";
        codeWrap.title = "115 已完成，Emby 正在写入 STRM 与精准扫库…";
      } else {
        badge.classList.add("is-done");
        badge.textContent = job.elapsedSec ? `完成 ${job.elapsedSec}s` : "已完成";
        codeWrap.title = `已完成${job.elapsedSec ? `（${job.elapsedSec}s）` : ""} · 点击展开或收起日志`;
      }
    } else if (job.status === "suspended") {
      card.classList.add("is-suspended");
      badge.classList.add("is-suspended");
      const pct = Number(job.suspendedTask?.percent || 0);
      badge.textContent = pct > 0 ? `挂起 ${pct.toFixed(1)}%` : "挂起等待离线";
      subnote.textContent = job.latestLine || "115 云端离线中，后台每 20s 续查，不阻塞队列";
      codeWrap.title = "点击查看详细进度日志（挂起状态不会自动消失）";
    } else if (job.status === "error") {
      card.classList.add("is-error");
      badge.classList.add("is-error");
      badge.textContent = "失败";
      codeWrap.title = job.errorMessage || "推送失败";
    }
    barFill.style.width = `${Math.max(0, Math.min(100, job.progress))}%`;
    renderPushTrayChrome();
  }

  function syncJobLogsDom(job) {
    if (!job.els) return;
    const box = job.els.logsBox;
    box.innerHTML = "";
    for (const line of job.logs) {
      const row = document.createElement("div");
      row.className = "dbemby-job-log-line";
      row.textContent = line;
      box.append(row);
    }
    box.scrollTop = box.scrollHeight;
  }

  function appendJobLog(job, line, progressHint = null, { silentSave = false } = {}) {
    const clean = String(line || "").trim();
    if (!clean) return;
    job.logs.push(clean);
    if (job.logs.length > 60) job.logs.shift();
    job.latestLine = clean;
    if (progressHint !== null && Number.isFinite(progressHint)) {
      job.progress = Math.max(job.progress, progressHint);
    } else {
      job.progress = inferJobProgress(clean, job.progress);
    }
    if (job.els) {
      const row = document.createElement("div");
      row.className = "dbemby-job-log-line";
      row.textContent = clean;
      job.els.logsBox.append(row);
      while (job.els.logsBox.childNodes.length > 60) {
        job.els.logsBox.firstChild.remove();
      }
      job.els.logsBox.scrollTop = job.els.logsBox.scrollHeight;
      job.els.barFill.style.width = `${Math.max(0, Math.min(100, job.progress))}%`;
      if (job.status === "suspended" && job.els.subnote) {
        job.els.subnote.textContent = clean;
      }
    }
    renderPushTrayChrome();
  }

  function renderJobActions(job) {
    if (!job.els) return;
    const box = job.els.actionsBox;
    const inlineBox = job.els.inlineActions;
    box.innerHTML = "";
    inlineBox.innerHTML = "";

    const cfg = getConfig();
    const playRec = job.playRecord || job.result?.playRecord || null;
    const scheme = resolvePlayerScheme(job.code, playRec, "", cfg);
    const playerName = PLAYER_SCHEME_LABELS[scheme] || "PotPlayer";

    // Compact single-row inline CTA for completed jobs ("绿勾 + PotPlayer / Emby 打开")
    if (job.status === "done") {
      if (job.embyUrl && isSafeHttpOrRelativeUrl(job.embyUrl, { allowRelative: false })) {
        const embyLink = document.createElement("a");
        embyLink.className = "dbemby-job-inline-btn is-emby";
        embyLink.href = job.embyUrl;
        embyLink.target = "_blank";
        embyLink.rel = "noopener noreferrer";
        embyLink.innerHTML = `${UI_ICONS.emby}<span>Emby</span>`;
        embyLink.title = `在 Emby 中打开 ${job.code}`;
        embyLink.addEventListener("click", (e) => e.stopPropagation());
        inlineBox.append(embyLink);
      }
      if (playRec && (playRec.shortUrl || playRec.m3uUrl)) {
        const playUrl = playRec.isMultiPart && playRec.m3uUrl ? playRec.m3uUrl : playRec.shortUrl;
        const playBtn = document.createElement("button");
        playBtn.type = "button";
        playBtn.className = "dbemby-job-inline-btn is-primary";
        playBtn.innerHTML = `${UI_ICONS.playDirect}<span>${scheme === "copy" ? "复制短链" : `${playerName} 打开`}</span>`;
        playBtn.title = playRec.isMultiPart ? `${playerName} 连播 ${job.code} 全集` : `${playerName} 打开 ${job.code}`;
        playBtn.addEventListener("click", (e) => {
          e.stopPropagation();
          launchExternalPlayer(playUrl, scheme, job.code, { cancelOtherAutoPlay: true, code: job.code });
        });
        inlineBox.append(playBtn);
      } else if (job.result && job.result.finalFolderId) {
        const link = document.createElement("a");
        link.className = "dbemby-job-inline-btn";
        link.href = `https://115.com/?cid=${encodeURIComponent(job.result.finalFolderId)}&offset=0&mode=wangpan`;
        link.target = "_blank";
        link.rel = "noopener noreferrer";
        link.textContent = "115 目录 ↗";
        link.addEventListener("click", (e) => e.stopPropagation());
        inlineBox.append(link);
      }
      box.hidden = true;
      return;
    }

    // Inline "立即检查" button for suspended slow-offline jobs
    if (job.status === "suspended") {
      const checkBtn = document.createElement("button");
      checkBtn.type = "button";
      checkBtn.className = "dbemby-job-inline-btn";
      checkBtn.innerHTML = `${UI_ICONS.refresh}<span>检查</span>`;
      checkBtn.title = "立即查询 115 离线进度，若已完成立即整理入库";
      checkBtn.addEventListener("click", async (e) => {
        e.stopPropagation();
        checkBtn.disabled = true;
        try {
          await pollServerSuspendedJobsNow();
        } finally {
          if (checkBtn.isConnected) checkBtn.disabled = false;
        }
      });
      inlineBox.append(checkBtn);
      box.hidden = true;
      return;
    }

    // Running / error action bar
    if (job.status === "running" && playRec && (playRec.shortUrl || playRec.m3uUrl)) {
      const playUrl = playRec.isMultiPart && playRec.m3uUrl ? playRec.m3uUrl : playRec.shortUrl;
      const playBtn = document.createElement("button");
      playBtn.type = "button";
      playBtn.className = "dbemby-job-mini-btn is-primary";
      playBtn.innerHTML = `${UI_ICONS.playDirect}<span>${playerName} 打开</span>`;
      playBtn.addEventListener("click", () => launchExternalPlayer(playUrl, scheme, job.code, { cancelOtherAutoPlay: true, code: job.code }));
      box.append(playBtn);
    }

    if (job.status === "error") {
      if (job.missingMagnet) {
        const manualBtn = document.createElement("button");
        manualBtn.type = "button";
        manualBtn.className = "dbemby-job-mini-btn is-primary";
        manualBtn.textContent = "手动粘贴链接";
        manualBtn.addEventListener("click", () => {
          open115Modal({
            context: job.context || { code: job.code, movieId: job.movieId },
            magnets: [],
            autoPlayAfterPush: job.autoPlay,
            embySync: Boolean(job.embySync),
            hints: job.hints || null,
            forceRescrape: Boolean(job.forceRescrape),
            notice: `未自动检测到 ${job.code} 的磁力链接，请手动粘贴后开始推送。`,
          });
        });
        box.append(manualBtn);
      } else {
        const retryBtn = document.createElement("button");
        retryBtn.type = "button";
        retryBtn.className = "dbemby-job-mini-btn is-primary";
        retryBtn.innerHTML = `${UI_ICONS.refresh}<span>重试</span>`;
        retryBtn.addEventListener("click", async () => {
          const liveCfg = getConfig();
          const base = activeServerBaseUrl || normalizeServerUrl(liveCfg.serverUrl);
          if (!base || !liveCfg.token) {
            showToast("请先配置 dbemby-115 服务地址与 API Token", "error");
            openSettingsModal();
            return;
          }
          if (job.id && !String(job.id).startsWith("pending_")) {
            retryBtn.disabled = true;
            try {
              const res = await dbembyServerJson(base, liveCfg.token, `/api/jobs/${encodeURIComponent(job.id)}/retry`, {
                method: "POST",
                timeout: 8000,
              });
              if (res && res.job) {
                applyServerJobIntoTray(base, res.job);
                ensureServerJobsWatch(base);
              }
            } catch (err) {
              showToast(`重试失败：${err.message || err}`, "error");
            } finally {
              if (retryBtn.isConnected) retryBtn.disabled = false;
            }
            return;
          }
          job.status = "queued";
          job.progress = 8;
          job.errorMessage = "";
          job.submittingToServer = true;
          appendJobLog(job, "正在重新提交到 LE 服务端…", 8, { silentSave: true });
          updateJobCardVisual(job);
          renderJobActions(job);
          submitServerPushJob(job, base, liveCfg);
        });
        box.append(retryBtn);
      }
    }
    box.hidden = box.childNodes.length === 0;
  }

  function removePushJob(job, { skipServerDelete = false } = {}) {
    if (job.status === "running") return;
    clearJobFadeTimer(job);
    if (job.id) {
      cancelAutoPlayIntent(job.id);
      dismissedServerJobIds.add(String(job.id));
      if (!skipServerDelete && !String(job.id).startsWith("pending_")) {
        const liveCfg = getConfig();
        const base = activeServerBaseUrl || normalizeServerUrl(liveCfg.serverUrl);
        if (base && liveCfg.token) {
          dbembyServerJson(base, liveCfg.token, `/api/jobs/${encodeURIComponent(job.id)}`, {
            method: "DELETE",
            timeout: 5000,
          }).catch(() => {});
        }
      }
    }
    const idx = pushJobs.indexOf(job);
    if (idx >= 0) pushJobs.splice(idx, 1);
    if (job.els && job.els.card) job.els.card.remove();
    renderPushTrayChrome();
  }

  function clearFinishedPushJobs() {
    for (const job of [...pushJobs]) {
      if (job.status === "done" || job.status === "error") {
        removePushJob(job);
      }
    }
  }

  function createJobCardElement(job) {
    const card = document.createElement("div");
    card.className = "dbemby-job-card is-queued";
    card.dataset.jobId = String(job.id);

    const head = document.createElement("div");
    head.className = "dbemby-job-head";
    const codeWrap = document.createElement("div");
    codeWrap.className = "dbemby-job-code-wrap";

    const doneCheck = document.createElement("span");
    doneCheck.className = "dbemby-job-done-check";
    doneCheck.innerHTML = UI_ICONS.check;
    doneCheck.setAttribute("aria-hidden", "true");

    const codeEl = document.createElement("span");
    codeEl.className = "dbemby-job-code";
    codeEl.textContent = job.code;
    const badge = document.createElement("span");
    badge.className = "dbemby-job-badge";
    badge.textContent = "排队中";
    codeWrap.append(doneCheck, codeEl, badge);
    codeWrap.addEventListener("click", () => {
      if (job.status === "done" || job.status === "suspended") {
        card.classList.toggle("is-logs-open");
        if (card.classList.contains("is-logs-open")) {
          logsBox.scrollTop = logsBox.scrollHeight;
        }
      }
    });

    const headRight = document.createElement("div");
    headRight.className = "dbemby-job-head-right";
    const inlineActions = document.createElement("div");
    inlineActions.className = "dbemby-job-inline-actions";

    const removeBtn = document.createElement("button");
    removeBtn.type = "button";
    removeBtn.className = "dbemby-tray-icon-btn";
    removeBtn.title = "移除任务";
    removeBtn.setAttribute("aria-label", "移除任务");
    removeBtn.innerHTML = UI_ICONS.close;
    removeBtn.addEventListener("click", (e) => {
      e.stopPropagation();
      if (job.status === "running") {
        showToast("当前任务正在推送中，完成后可移除");
        return;
      }
      removePushJob(job);
    });
    headRight.append(inlineActions, removeBtn);
    head.append(codeWrap, headRight);

    const subnote = document.createElement("div");
    subnote.className = "dbemby-job-subnote";
    subnote.addEventListener("click", () => {
      card.classList.toggle("is-logs-open");
      if (card.classList.contains("is-logs-open")) {
        logsBox.scrollTop = logsBox.scrollHeight;
      }
    });

    const bar = document.createElement("div");
    bar.className = "dbemby-job-bar";
    const barFill = document.createElement("div");
    barFill.className = "dbemby-job-bar-fill";
    bar.append(barFill);

    const logsBox = document.createElement("div");
    logsBox.className = "dbemby-job-logs";
    logsBox.title = "点击展开或收起完整进度日志";
    logsBox.addEventListener("click", () => {
      logsBox.classList.toggle("is-expanded");
      logsBox.scrollTop = logsBox.scrollHeight;
    });

    const actionsBox = document.createElement("div");
    actionsBox.className = "dbemby-job-actions";
    actionsBox.hidden = true;

    card.append(head, subnote, bar, logsBox, actionsBox);
    job.els = { card, codeWrap, badge, barFill, subnote, logsBox, actionsBox, inlineActions, removeBtn };
    return card;
  }

  function pulseJobCard(job) {
    if (pushTrayCollapsed && pushTrayDom && pushTrayDom.pill) {
      pushTrayDom.pill.classList.remove("is-bumping");
      void pushTrayDom.pill.offsetWidth;
      pushTrayDom.pill.classList.add("is-bumping");
      return;
    }
    if (job && job.els && job.els.card) {
      job.els.card.classList.remove("is-pulsing");
      void job.els.card.offsetWidth;
      job.els.card.classList.add("is-pulsing");
    }
  }

  // ---------------------------------------------------------------------------
  // Native dbemby-115 Server-Side Push Sync (Zero-Latency Long-Poll + Parallel Prepare)
  // ---------------------------------------------------------------------------
  function buildPlayRecordFromServerJob(serverJob) {
    if (!serverJob || typeof serverJob !== "object") return null;
    if (serverJob.playRecord && (serverJob.playRecord.shortUrl || serverJob.playRecord.m3uUrl)) {
      return compactPlayRecord(serverJob.playRecord);
    }
    return null;
  }

  function applyServerJobIntoTray(baseUrl, serverJob, { allowCreate = true } = {}) {
    if (!serverJob || !serverJob.id || !serverJob.code) return null;
    const id = String(serverJob.id);

    // ALWAYS refresh playIndexCache & embyStatusCache (even if user dismissed the job card)
    // so returning list tabs reflect in-library/Emby status immediately!
    const playRec = buildPlayRecordFromServerJob(serverJob);
    if (playRec && serverJob.code) {
      setPlayIndexCache(serverJob.code, playRec);
    }
    if (serverJob.embySync && serverJob.code && (serverJob.embyStatus === "ready" || serverJob.embyUrl)) {
      setEmbyStatusCache(serverJob.code, {
        inEmby: serverJob.embyStatus === "ready",
        status: serverJob.embyStatus || "ready",
        embyItemId: serverJob.embyItemId || "",
        embyUrl: serverJob.embyUrl || "",
      });
    }
    if (serverJob.status === "error" || serverJob.status === "suspended") {
      cancelAutoPlayIntent(id);
    }
    if (dismissedServerJobIds.has(id)) return null;

    const now = Date.now();
    const finishedAt = Number(serverJob.finishedAt || 0);
    let job = pushJobs.find((j) => String(j.id) === id);

    // Don't resurrect old completed jobs from earlier sessions on page load.
    if (!job && serverJob.status === "done" && finishedAt > 0 && now - finishedAt >= PUSH_DONE_FADE_MS) {
      return null;
    }
    if (!job && !allowCreate) return null;

    if (!job) {
      const tray = ensurePushTray();
      job = {
        id,
        code: String(serverJob.code),
        magnet: String(serverJob.magnet || ""),
        movieId: "",
        context: { code: String(serverJob.code) },
        autoPlay: Boolean(serverJob.autoPlay),
        fromSuspended: Boolean(serverJob.fromSuspended),
        embySync: Boolean(serverJob.embySync),
        embyOnly: Boolean(serverJob.embyOnly),
        embyStatus: String(serverJob.embyStatus || ""),
        embyItemId: String(serverJob.embyItemId || ""),
        embyUrl: String(serverJob.embyUrl || ""),
        preheat: null,
        preResolvedTask: null,
        serverManaged: true,
        submittingToServer: false,
        status: String(serverJob.status || "queued"),
        progress: Number(serverJob.progress || 0),
        logs: Array.isArray(serverJob.logs) ? serverJob.logs.slice(-60) : [],
        latestLine: String(serverJob.latestLine || ""),
        createdAt: Number(serverJob.createdAt || now),
        startedAt: Number(serverJob.startedAt || 0),
        finishedAt,
        suspendedAt: Number(serverJob.suspendedAt || 0),
        elapsedSec: String(serverJob.elapsedSec || ""),
        launchedEarly: false,
        playRecord: playRec,
        result: serverJob.finalFolderId
          ? { finalFolderId: String(serverJob.finalFolderId), targetVideos: Array.isArray(serverJob.targetVideos) ? serverJob.targetVideos : [], cleanupWarnings: [] }
          : null,
        errorMessage: String(serverJob.errorMessage || ""),
        missingMagnet: false,
        missingPolls: Number(serverJob.missingPolls || 0),
        checkpoint: null,
        suspendedTask: serverJob.suspendedTask || null,
        ownerTabId: "",
        leaseUpdatedAt: 0,
        els: null,
        fadeTimer: null,
        fadingOut: false,
        fadePausedRemainingMs: null,
      };
      pushJobs.push(job);
      const card = createJobCardElement(job);
      tray.list.append(card);
      syncJobLogsDom(job);
      updateJobCardVisual(job);
      renderJobActions(job);
      if (job.status === "done" && !isEmbySyncPending(job)) scheduleJobFade(job);
    } else {
      const prevStatus = job.status;
      const prevLogLen = job.logs.length;
      const prevLatest = job.latestLine;
      const prevHadPlay = Boolean(job.playRecord && (job.playRecord.shortUrl || job.playRecord.m3uUrl));

      job.serverManaged = true;
      job.submittingToServer = false;
      job.code = String(serverJob.code || job.code);
      job.autoPlay = Boolean(serverJob.autoPlay);
      job.fromSuspended = Boolean(serverJob.fromSuspended);
      job.embySync = Boolean(serverJob.embySync);
      job.embyOnly = Boolean(serverJob.embyOnly);
      const prevEmbyUrl = job.embyUrl || "";
      job.embyStatus = String(serverJob.embyStatus || job.embyStatus || "");
      job.embyItemId = String(serverJob.embyItemId || job.embyItemId || "");
      job.embyUrl = String(serverJob.embyUrl || job.embyUrl || "");
      job.status = String(serverJob.status || job.status);
      job.progress = Number(serverJob.progress || 0);
      job.logs = Array.isArray(serverJob.logs) ? serverJob.logs.slice(-60) : job.logs;
      job.latestLine = String(serverJob.latestLine || "");
      job.startedAt = Number(serverJob.startedAt || job.startedAt);
      job.finishedAt = finishedAt || job.finishedAt;
      job.suspendedAt = Number(serverJob.suspendedAt || job.suspendedAt);
      job.elapsedSec = String(serverJob.elapsedSec || job.elapsedSec);
      job.errorMessage = String(serverJob.errorMessage || "");
      job.suspendedTask = serverJob.suspendedTask || null;
      if (playRec) job.playRecord = playRec;
      if (serverJob.finalFolderId) {
        job.result = {
          finalFolderId: String(serverJob.finalFolderId),
          targetVideos: Array.isArray(serverJob.targetVideos) ? serverJob.targetVideos : [],
          cleanupWarnings: [],
        };
      }
      if (job.logs.length !== prevLogLen || job.latestLine !== prevLatest) {
        syncJobLogsDom(job);
      }
      updateJobCardVisual(job);
      if (job.status !== prevStatus || (!prevHadPlay && Boolean(playRec)) || (!prevEmbyUrl && Boolean(job.embyUrl))) {
        renderJobActions(job);
      }
      if (job.status === "done" && !isEmbySyncPending(job)) {
        if (prevStatus !== "done" || !job.fadeTimer) scheduleJobFade(job);
        if (prevStatus !== "done" && job.fromSuspended) {
          showToast(`${job.code} 后台离线完成并已入库，点击右侧即可播放`);
        }
      } else {
        clearJobFadeTimer(job);
      }
    }

    // Instant early playback launch (<2ms after LE's OnFilesReady), strictly once across all tabs!
    if (playRec && !job.launchedEarly) {
      const targetUrl = playRec.isMultiPart && playRec.m3uUrl ? playRec.m3uUrl : playRec.shortUrl;
      if (targetUrl) {
        if (tryClaimAutoPlayLaunch({ id, code: job.code, playRecord: playRec }, { allowNonOrigin: false })) {
          job.launchedEarly = true;
          const liveScheme = resolvePlayerScheme(job.code, playRec);
          launchExternalPlayer(targetUrl, liveScheme, job.code);
        } else if (hasPendingRemoteAutoPlayIntent(id) && !job._remoteLaunchScheduled) {
          // If originating tab navigated away/closed, stagger jitter + confirm ownership write-back to prevent multi-tab double launch.
          job._remoteLaunchScheduled = true;
          const jitterMs = 360 + Math.floor(Math.random() * 480);
          setTimeout(() => {
            if (pageUnloading || job.launchedEarly) return;
            if (!tryClaimAutoPlayLaunch({ id, code: job.code, playRecord: playRec }, { allowNonOrigin: true })) return;
            setTimeout(() => {
              if (pageUnloading || job.launchedEarly) return;
              const verify = readAutoLaunchStore()[id];
              if (!verify || verify.launchedBy !== PUSH_TAB_ID) return;
              job.launchedEarly = true;
              const liveScheme = resolvePlayerScheme(job.code, playRec);
              launchExternalPlayer(targetUrl, liveScheme, job.code);
            }, 70);
          }, jitterMs);
        }
      }
    }

    return job;
  }

  function applyServerJobsSnapshot(baseUrl, rev, serverJobs) {
    activeServerBaseUrl = baseUrl;
    // Always sync to server rev (even if server restarted and rev reset to 1!) to avoid 0ms WaitJobs loop flood.
    if (Number.isFinite(Number(rev)) && Number(rev) > 0) {
      serverJobsRev = Number(rev);
    }
    const list = Array.isArray(serverJobs) ? serverJobs : [];
    const presentIds = new Set(list.map((it) => String(it.id)));

    // Remove server-managed jobs that no longer exist on LE (keep in-flight local submits untouched)
    for (const existing of [...pushJobs]) {
      if (!existing.serverManaged || existing.submittingToServer) continue;
      if (String(existing.id).startsWith("pending_")) continue;
      if (!presentIds.has(String(existing.id))) {
        cancelAutoPlayIntent(existing.id);
        clearJobFadeTimer(existing);
        const idx = pushJobs.indexOf(existing);
        if (idx >= 0) pushJobs.splice(idx, 1);
        if (existing.els && existing.els.card) existing.els.card.remove();
      }
    }

    let hasRunningOrQueued = false;
    let hasSuspended = false;
    for (const sj of list) {
      if (sj.status === "queued" || sj.status === "running" || isEmbySyncPending(sj)) hasRunningOrQueued = true;
      if (sj.status === "suspended") hasSuspended = true;
      // Avoid duplicate card while an optimistic local card for the exact same code is still mid-submit
      const matchingSubmitting = pushJobs.find(
        (j) => j.serverManaged && j.submittingToServer && codesEquivalent(j.code, sj.code),
      );
      if (matchingSubmitting) continue;
      applyServerJobIntoTray(baseUrl, sj, { allowCreate: true });
    }

    renderPushTrayChrome();
    return { hasRunningOrQueued, hasSuspended };
  }

  async function syncServerJobsOnce(baseUrl) {
    const cfg = getConfig();
    if (!baseUrl || !cfg.token || pageUnloading) return { hasRunningOrQueued: false, hasSuspended: false };
    const data = await dbembyServerJson(baseUrl, cfg.token, "/api/jobs", { timeout: 6000 });
    return applyServerJobsSnapshot(baseUrl, data.rev, data.jobs);
  }

  async function pollServerSuspendedJobsNow() {
    const cfg = getConfig();
    const base = activeServerBaseUrl || normalizeServerUrl(cfg.serverUrl);
    if (!base || !cfg.token) return;
    try {
      const data = await dbembyServerJson(base, cfg.token, "/api/jobs/poll-suspended", {
        method: "POST",
        timeout: 12000,
      });
      const state = applyServerJobsSnapshot(base, data.rev, data.jobs);
      if (Number(data.resumed) > 0) {
        showToast(`检测到 ${data.resumed} 个任务已完成离线，正在自动整理入库…`);
      } else {
        const susp = pushJobs.find((j) => j.serverManaged && j.status === "suspended");
        if (susp) {
          const pct = Number(susp.suspendedTask?.percent || 0);
          showToast(`${susp.code} 仍在 115 云端离线中（${pct.toFixed(1)}%）`);
        }
      }
      if (state.hasRunningOrQueued || state.hasSuspended) {
        ensureServerJobsWatch(base, state);
      }
    } catch (error) {
      showToast(`检查挂起任务失败：${error.message || error}`, "error");
    }
  }

  function broadcastServerJobsToOtherTabs(baseUrl, rev, jobs) {
    try {
      GM_setValue("dbemby_jobs_sync_v1", {
        from: PUSH_TAB_ID,
        ts: Date.now(),
        baseUrl,
        rev,
        jobs: Array.isArray(jobs) ? jobs : [],
      });
    } catch (_) {}
  }

  function ensureServerJobsWatch(baseUrl, initialState = null) {
    if (!baseUrl || pageUnloading) return;
    activeServerBaseUrl = baseUrl;
    const needLongPoll = initialState
      ? initialState.hasRunningOrQueued
      : pushJobs.some((j) => j.serverManaged && (j.status === "queued" || j.status === "running" || isEmbySyncPending(j)));
    const needSuspendRefresh = initialState
      ? initialState.hasSuspended
      : pushJobs.some((j) => j.serverManaged && j.status === "suspended");

    // Only keep a live HTTP/1.1 long-poll connection in the visible foreground tab;
    // background tabs receive instant updates via GM_addValueChangeListener without starving the 6-conn pool!
    if (document.hidden) {
      abortServerLongPoll();
      return;
    }

    if (needLongPoll && !serverLongPollRunning) {
      if (serverSuspendTimer) {
        clearTimeout(serverSuspendTimer);
        serverSuspendTimer = null;
      }
      runServerJobsLongPoll(baseUrl);
      return;
    }

    if (!needLongPoll && needSuspendRefresh && !serverSuspendTimer) {
      serverSuspendTimer = setTimeout(async () => {
        serverSuspendTimer = null;
        if (pageUnloading || document.hidden) return;
        try {
          const st = await syncServerJobsOnce(baseUrl);
          if (st.hasRunningOrQueued || st.hasSuspended) {
            ensureServerJobsWatch(baseUrl, st);
          }
        } catch (_) {
          // retry gently later on visibility change
        }
      }, PUSH_SUSPEND_POLL_MS);
    }
  }

  async function runServerJobsLongPoll(baseUrl) {
    if (serverLongPollRunning || pageUnloading || document.hidden) return;
    const myGen = ++serverLongPollGen;
    serverLongPollRunning = true;
    let consecutiveErrors = 0;
    try {
      while (myGen === serverLongPollGen && serverLongPollRunning && !pageUnloading && !document.hidden) {
        const cfg = getConfig();
        if (!cfg.token) break;
        const pollStart = Date.now();
        const qs = `/api/jobs?wait=1&since=${encodeURIComponent(String(serverJobsRev))}&timeout=15`;
        try {
          const data = await dbembyServerJson(baseUrl, cfg.token, qs, {
            timeout: 22000,
            onHandle: (h) => {
              if (myGen === serverLongPollGen) serverLongPollHandle = h;
              else if (h && typeof h.abort === "function") { try { h.abort(); } catch (_) {} }
            },
          });
          if (myGen !== serverLongPollGen) return;
          serverLongPollHandle = null;
          consecutiveErrors = 0;
          const st = applyServerJobsSnapshot(baseUrl, data.rev, data.jobs);
          broadcastServerJobsToOtherTabs(baseUrl, data.rev, data.jobs);
          const hasSubmitting = pushJobs.some((j) => j.serverManaged && j.submittingToServer);
          if (!st.hasRunningOrQueued && !hasSubmitting) {
            if (myGen === serverLongPollGen) serverLongPollRunning = false;
            if (st.hasSuspended) ensureServerJobsWatch(baseUrl, st);
            return;
          }
          // Safety pacing floor so rapid server bursts/restarts can never spin a 0ms HTTP loop.
          if (Date.now() - pollStart < 120) {
            await sleep(250);
          }
        } catch (_) {
          if (myGen !== serverLongPollGen) return;
          serverLongPollHandle = null;
          if (!serverLongPollRunning || pageUnloading || document.hidden) return;
          consecutiveErrors += 1;
          // Bounded exponential backoff (max 20s) so transient restarts auto-recover instead of dying permanently.
          const backoffMs = Math.min(20000, 800 * Math.pow(2, Math.min(consecutiveErrors - 1, 5)));
          await sleep(backoffMs);
          if (myGen !== serverLongPollGen) return;
        }
      }
    } finally {
      if (myGen === serverLongPollGen) {
        serverLongPollHandle = null;
        serverLongPollRunning = false;
      }
    }
  }

  async function submitServerPushJob(job, baseUrl, cfg, preStartedMagnetPromise = null) {
    activeServerBaseUrl = baseUrl;
    job.serverManaged = true;
    job.submittingToServer = true;
    try {
      if (!job.embyOnly && !job.magnet) {
        const preInflight = getPrewarmedInflightForCode(job.code);
        if (preInflight) {
          appendJobLog(job, "正在衔接预告片预热中的多站磁力择优…", 14, { silentSave: true });
          try { await Promise.race([preInflight, sleep(3500)]); } catch (_) {}
        }
        const preReady = getPrewarmedBestForCode(job.code);
        if (preReady && preReady.url) {
          job.magnet = preReady.url;
          if (preReady.hints) {
            job.hints = { ...preReady.hints, ...(job.hints || {}) };
          }
          appendJobLog(job, `预热最优命中：${preReady.name}${preReady.matchSummary ? ` (${preReady.matchSummary})` : ""}`, 20, { silentSave: true });
        }
      }
      if (!job.embyOnly && !job.magnet) {
        const fetchStart = Date.now();
        const cachedEntry = job.movieId ? cardMagnetsCache.get(String(job.movieId)) : null;
        const hasCachedMagnets = Boolean(cachedEntry && Date.now() - cachedEntry.at < 300000);
        const magnetEntryPromise = preStartedMagnetPromise
          ? Promise.resolve(preStartedMagnetPromise).then((m) => (Array.isArray(m) ? { magnets: m, hints: null } : m))
          : (job.movieId
            ? loadMagnetsForCard(job.movieId)
            : Promise.resolve({ magnets: getMagnets(), hints: null }));

        // Scheme A: fire 4-site magnet aggregation IN PARALLEL from T=0ms when magnetAutoSearch is enabled!
        const useSmartAgg = Boolean(baseUrl && effectiveMagnetAutoSearch());
        let aggSettled = false;
        let aggRemoteItems = [];
        const aggPromise = useSmartAgg
          ? searchAggregatedMagnets(job.code, { refresh: false })
              .then((res) => {
                aggRemoteItems = Array.isArray(res?.items) ? res.items : [];
                aggSettled = true;
                return aggRemoteItems;
              })
              .catch(() => {
                aggSettled = true;
                return [];
              })
          : null;

        // Emby fire-and-forget prewarm: NEVER block 115 offline submission on MTT scraping!
        // Server-side singleflight deduplicates this in-flight scrape with StartPreStageAsync.
        if (job.embySync) {
          dbembyServerJson(baseUrl, cfg.token, "/api/emby/prewarm", {
            method: "POST",
            body: { code: job.code, prepare115: false, hints: job.hints || null },
            timeout: 12000,
          }).catch(() => null);
        }

        let magnets = [];
        if (!hasCachedMagnets && job.movieId) {
          // Only await fast 115 folder prep (~0.3s) in parallel with JavDB detail HTML (~0.6s)!
          appendJobLog(
            job,
            job.embySync
              ? (useSmartAgg ? "并行抓取原生/多站磁力、预建 115 目录并异步抢跑 Emby 刮削…" : "并行抓取磁力、预建 115 目录并异步抢跑 Emby 刮削…")
              : (useSmartAgg ? "并行读取原生/多站磁力并预建 115 目标目录…" : "并行读取磁力并预建 115 目标目录…"),
            14,
            { silentSave: true },
          );
          const prepare115Promise = dbembyServerJson(baseUrl, cfg.token, "/api/push/prepare", {
            method: "POST",
            body: { code: job.code },
            timeout: 6000,
          }).catch(() => null);
          const [loadedEntry] = await Promise.all([magnetEntryPromise, prepare115Promise]);
          magnets = (loadedEntry && loadedEntry.magnets) || [];
          if (loadedEntry && loadedEntry.hints) {
            job.hints = { ...loadedEntry.hints, ...(job.hints || {}) };
          }
        } else {
          appendJobLog(job, "正在读取作品磁力链接…", 14, { silentSave: true });
          const loadedEntry = await magnetEntryPromise;
          magnets = (loadedEntry && loadedEntry.magnets) || [];
          if (loadedEntry && loadedEntry.hints) {
            job.hints = { ...loadedEntry.hints, ...(job.hints || {}) };
          }
        }

        // Scheme A smart merge decision:
        // - Already settled during native fetch -> 0ms extra wait, always merge full 4-site pool.
        // - Native hit boolean/keyword Rule #1 -> 0ms extra wait, launch immediately.
        // - Native missed Rule #1 or 0 valid videos -> wait up to 2.5s total from click for 4-site pool.
        // - Comparative #1 rule (size/date) -> wait up to 1.2s total from click.
        let usedMergedPool = false;
        if (aggPromise) {
          if (!aggSettled) {
            const assess = assessNativeHitTopRule(magnets);
            const remainMs = assess.waitBudgetMs - (Date.now() - fetchStart);
            if (remainMs > 40) {
              if (assess.reason === "missed_top_rule" || assess.reason === "no_valid_native") {
                appendJobLog(job, "JavDB 未命中首优规则，等待 4 站聚合补全最优磁力…", 17, { silentSave: true });
              }
              await Promise.race([aggPromise, sleep(remainMs)]);
            }
          }
          if (aggSettled && aggRemoteItems.length > 0) {
            const merged = mergeAggregatedMagnets(magnets, aggRemoteItems);
            magnets = mergedItemsToModalMagnets(merged);
            usedMergedPool = true;
          }
        }

        const bestPick = chooseBestMagnetCandidate(magnets);
        if (!bestPick || !bestPick.url) {
          job.missingMagnet = true;
          throw new Error("未检测到可用的磁力或 ED2K 链接");
        }
        storePrewarmedWorkCandidates(job.code, magnets, {
          movieId: job.movieId || "",
          hints: job.hints || null,
          source: usedMergedPool ? "merged" : "native",
        });
        job.magnet = bestPick.url;
        appendJobLog(
          job,
          `${usedMergedPool ? "多站聚合优选" : "自动优选"}：${bestPick.name}${bestPick.matchSummary ? ` (${bestPick.matchSummary})` : ""}`,
          20,
          { silentSave: true },
        );
      }

      const endpoint = job.embySync ? "/api/emby/ingest" : "/api/push";
      const reqBody = job.embySync
        ? {
            code: job.code,
            magnet: job.magnet || "",
            autoPlay: Boolean(job.autoPlay),
            forceRescrape: Boolean(job.forceRescrape),
            hints: job.hints || null,
          }
        : {
            code: job.code,
            magnet: job.magnet,
            autoPlay: Boolean(job.autoPlay),
          };
      const res = await dbembyServerJson(baseUrl, cfg.token, endpoint, {
        method: "POST",
        body: reqBody,
        timeout: 15000,
      });

      const serverJob = res.job;
      if (!serverJob || !serverJob.id) {
        throw new Error("服务端未返回有效任务 ID");
      }
      if (Number.isFinite(Number(res.rev)) && Number(res.rev) > serverJobsRev) {
        serverJobsRev = Number(res.rev);
      }
      if (job.autoPlay && serverJob.autoPlay !== false) {
        recordAutoPlayIntent(serverJob.id, serverJob.code);
      }

      // If deduplicated against an existing card on the tray, remove our temp card and merge into the existing one!
      const duplicateCard = pushJobs.find((j) => j !== job && String(j.id) === String(serverJob.id));
      if (duplicateCard) {
        clearJobFadeTimer(job);
        const idx = pushJobs.indexOf(job);
        if (idx >= 0) pushJobs.splice(idx, 1);
        if (job.els && job.els.card) job.els.card.remove();
        applyServerJobIntoTray(baseUrl, serverJob, { allowCreate: true });
        pulseJobCard(duplicateCard);
      } else {
        job.id = String(serverJob.id);
        job.submittingToServer = false;
        dismissedServerJobIds.delete(job.id);
        if (job.els && job.els.card) job.els.card.dataset.jobId = job.id;
        applyServerJobIntoTray(baseUrl, serverJob, { allowCreate: false });
      }
      renderPushTrayChrome();
      ensureServerJobsWatch(baseUrl, {
        hasRunningOrQueued: serverJob.status === "queued" || serverJob.status === "running" || isEmbySyncPending(serverJob),
        hasSuspended: serverJob.status === "suspended",
      });
    } catch (error) {
      job.submittingToServer = false;
      job.status = "error";
      if (error && error.data && error.data.needsMagnet) {
        job.missingMagnet = true;
        if (typeof setPlayIndexCache === "function") setPlayIndexCache(job.code, null);
      }
      job.errorMessage = error.message || String(error);
      appendJobLog(job, `错误：${job.errorMessage}`, Math.max(job.progress, 22), { silentSave: true });
      updateJobCardVisual(job);
      renderJobActions(job);
      renderPushTrayChrome();
      if (baseUrl && cfg.token && String(job.id).startsWith("pending_")) {
        dbembyServerJson(baseUrl, cfg.token, "/api/jobs/report-error", {
          method: "POST",
          body: {
            code: job.code,
            magnet: job.magnet || "",
            errorMessage: job.errorMessage,
            note: job.missingMagnet ? "油猴脚本未在详情页检测到磁力链接，可在 /admin 粘贴新链接重推" : "油猴脚本提交阶段异常",
          },
          timeout: 6000,
        }).then((reported) => {
          if (reported && reported.job && reported.job.id) {
            if (Number.isFinite(Number(reported.rev)) && Number(reported.rev) > serverJobsRev) {
              serverJobsRev = Number(reported.rev);
            }
            job.id = String(reported.job.id);
            dismissedServerJobIds.delete(job.id);
            if (job.els && job.els.card) job.els.card.dataset.jobId = job.id;
            renderJobActions(job);
          }
        }).catch(() => {});
      }
    }
  }

  function initPushQueuePersistence() {
    if (queuePersistenceReady) return;
    queuePersistenceReady = true;
    window.addEventListener("pagehide", () => {
      pageUnloading = true;
      abortServerLongPoll();
    });
    const resyncActiveServer = () => {
      const cfg = getConfig();
      const base = activeServerBaseUrl || normalizeServerUrl(cfg.serverUrl);
      if (!base || !cfg.token || pageUnloading) return;
      syncServerJobsOnce(base)
        .then((st) => {
          if (st.hasRunningOrQueued || st.hasSuspended) ensureServerJobsWatch(base, st);
        })
        .catch(() => {});
    };
    window.addEventListener("pageshow", () => {
      pageUnloading = false;
      resyncActiveServer();
    });
    document.addEventListener("visibilitychange", () => {
      if (document.hidden) {
        abortServerLongPoll();
      } else {
        resyncActiveServer();
      }
    });
    if (typeof GM_addValueChangeListener === "function") {
      try {
        GM_addValueChangeListener("dbemby_jobs_sync_v1", (_name, _oldVal, newVal) => {
          if (!newVal || newVal.from === PUSH_TAB_ID || pageUnloading) return;
          const cfg = getConfig();
          const myBase = activeServerBaseUrl || normalizeServerUrl(cfg.serverUrl);
          if (!myBase || newVal.baseUrl !== myBase) return;
          applyServerJobsSnapshot(myBase, newVal.rev, newVal.jobs);
        });
      } catch (_) {}
    }

    const initCfg = getConfig();
    const base = normalizeServerUrl(initCfg.serverUrl);
    if (base) {
      refreshServerMeta(base).catch(() => {});
      if (initCfg.token) {
        activeServerBaseUrl = base;
        syncServerJobsOnce(base)
          .then((st) => {
            if (st.hasRunningOrQueued || st.hasSuspended) ensureServerJobsWatch(base, st);
          })
          .catch(() => {});
      }
    }
  }

  function enqueuePushJob({ code, magnet = "", movieId = "", autoPlay = false, embySync = false, embyOnly = false, hints = null, forceRescrape = false, context = null, initialNote = "" }) {
    const normalizedCode = normalizeCodeInput(code);
    const existingActive = pushJobs.find(
      (j) => (j.status === "queued" || j.status === "running" || j.status === "suspended") && codesEquivalent(j.code, normalizedCode),
    );
    if (existingActive && !(embySync && !existingActive.embySync)) {
      if (existingActive.status === "suspended") {
        pulseJobCard(existingActive);
        showToast(`${normalizedCode} 已在挂起列表等待 115 离线，正在立即刷新进度…`);
        pollServerSuspendedJobsNow().catch(() => {});
        return existingActive;
      }
      const otherAutoPlay = pushJobs.some(
        (j) => j.id !== existingActive.id && (j.status === "running" || j.status === "queued") && j.autoPlay,
      );
      if (autoPlay && !otherAutoPlay) {
        existingActive.autoPlay = true;
        if (!String(existingActive.id).startsWith("pending_")) {
          recordAutoPlayIntent(existingActive.id, existingActive.code);
        }
      }
      pulseJobCard(existingActive);
      showToast(`${normalizedCode} 已在右侧推送队列中`);
      return existingActive;
    }

    const cfg = getConfig();
    const base = normalizeServerUrl(cfg.serverUrl);
    if (!base || !cfg.token) {
      showToast("请先配置 dbemby-115 服务地址与 API Token", "error");
      openSettingsModal();
      return null;
    }

    // Single-active-autoPlay guard (checked across both local tray & cross-tab intents):
    // if another push is already active to auto-play, enqueue quietly so it NEVER hijacks playback!
    const otherAutoPlayActive = pushJobs.some(
      (j) => (j.status === "running" || j.status === "queued") && j.autoPlay,
    ) || hasAnyActiveAutoPlayIntent();
    const effectiveAutoPlay = Boolean(autoPlay) && !otherAutoPlayActive;

    const wasEmpty = pushJobs.filter((j) => !j.fadingOut).length === 0;
    const tray = ensurePushTray();
    if (wasEmpty) {
      pushTrayCollapsed = false;
      saveTrayCollapsedState();
    }

    const job = {
      id: `pending_${Date.now().toString(36)}_${Math.random().toString(36).slice(2, 6)}`,
      code: normalizedCode,
      magnet: String(magnet || "").trim(),
      movieId: String(movieId || context?.movieId || "").trim(),
      context: context || { code: normalizedCode, movieId: String(movieId || "") },
      autoPlay: effectiveAutoPlay,
      embySync: Boolean(embySync),
      embyOnly: Boolean(embyOnly),
      embyStatus: embySync ? "scraping" : "",
      embyItemId: "",
      embyUrl: "",
      hints: hints || null,
      forceRescrape: Boolean(forceRescrape),
      fromSuspended: false,
      serverManaged: true,
      submittingToServer: true,
      status: "queued",
      progress: 6,
      logs: [],
      latestLine: "",
      createdAt: Date.now(),
      startedAt: 0,
      finishedAt: 0,
      suspendedAt: 0,
      elapsedSec: "",
      launchedEarly: false,
      playRecord: null,
      result: null,
      errorMessage: "",
      missingMagnet: false,
      missingPolls: 0,
      suspendedTask: null,
      els: null,
      fadeTimer: null,
      fadingOut: false,
      fadePausedRemainingMs: null,
    };

    pushJobs.push(job);
    const card = createJobCardElement(job);
    tray.list.append(card);
    tray.list.scrollTop = tray.list.scrollHeight;

    const activeCountBefore = pushJobs.filter((j) => j.id !== job.id && (j.status === "running" || j.status === "queued")).length;
    if (autoPlay && !effectiveAutoPlay) {
      appendJobLog(job, "已加入右侧排队（完成后绿勾待播，不打断当前起播）", 6, { silentSave: true });
      showToast(`${normalizedCode} 已加入排队，完成后可点击右侧直接播放`);
    } else if (initialNote) {
      appendJobLog(job, initialNote, 8, { silentSave: true });
    } else if (activeCountBefore > 0) {
      appendJobLog(job, `已加入队列，前面还有 ${activeCountBefore} 个任务…`, 6, { silentSave: true });
    } else {
      appendJobLog(job, "正在直连 LE 服务端推送…", 10, { silentSave: true });
    }
    updateJobCardVisual(job);
    renderJobActions(job);

    if (pushTrayCollapsed && tray.pill) {
      tray.pill.classList.remove("is-bumping");
      void tray.pill.offsetWidth;
      tray.pill.classList.add("is-bumping");
    }

    submitServerPushJob(job, base, cfg);
    return job;
  }

  // ---------------------------------------------------------------------------
  // 302 External Player Launcher & Direct-Play Orchestration
  // ---------------------------------------------------------------------------
  async function copyTextToClipboard(text, successMsg = "已复制到剪贴板") {
    const value = String(text || "");
    if (!value) return;
    try {
      if (navigator.clipboard && typeof navigator.clipboard.writeText === "function") {
        await navigator.clipboard.writeText(value);
        showToast(successMsg);
        return;
      }
    } catch (_) {
      // fall through
    }
    const ta = document.createElement("textarea");
    ta.value = value;
    ta.style.position = "fixed";
    ta.style.opacity = "0";
    document.body.append(ta);
    ta.select();
    try {
      document.execCommand("copy");
      showToast(successMsg);
    } catch (_) {
      showToast("复制失败，请手动复制", "error");
    } finally {
      ta.remove();
    }
  }

  function launchExternalPlayer(shortUrl, scheme, label = "", options = {}) {
    const cfg = getConfig();
    const mode = normalizePlayerScheme(scheme || cfg.playerScheme);
    const multiWindow = cfg.playerMultiWindow !== false;
    const launchUrl = buildPlayerLaunchUrl(shortUrl, mode, multiWindow);
    if (!launchUrl) {
      showToast("缺少可用的 302 播放短链", "error");
      return;
    }
    if (options && options.cancelOtherAutoPlay) {
      cancelOtherAutoPlayJobs(options.code || "");
    }
    if (mode === "copy") {
      copyTextToClipboard(launchUrl, `已复制 ${label || "302"} 播放短链`);
      return;
    }
    const anchor = document.createElement("a");
    anchor.href = launchUrl;
    anchor.style.display = "none";
    document.body.append(anchor);
    anchor.click();
    setTimeout(() => anchor.remove(), 200);
    const playerName = PLAYER_SCHEME_LABELS[mode] || mode;
    showToast(`正在调用 ${playerName} 播放${label ? ` ${label}` : ""}…`);
  }

  function openMultiPartPlayModal(code, record) {
    const cfg = getConfig();
    const allScheme = resolvePlayerScheme(code, record, "", cfg);
    const playerName = PLAYER_SCHEME_LABELS[allScheme] || "PotPlayer";
    const modal = openModal("选择分集播放", {
      badge: code,
      withFooter: true,
    });
    const list = document.createElement("div");
    list.className = "dbemby-play-picker";
    for (const item of record.items) {
      const itemScheme = resolvePlayerScheme(code, item, item.fileName, cfg);
      const itemPlayerName = PLAYER_SCHEME_LABELS[itemScheme] || "PotPlayer";
      const row = document.createElement("div");
      row.className = "dbemby-play-picker-item";
      const meta = document.createElement("div");
      meta.className = "dbemby-play-picker-meta";
      const name = document.createElement("div");
      name.className = "dbemby-play-picker-name";
      name.textContent = item.fileName;
      const sub = document.createElement("div");
      sub.className = "dbemby-play-picker-sub";
      sub.textContent = [item.fileSize ? formatBytes(item.fileSize) : "", item.partIndex ? `CD${item.partIndex}` : "", item.isVr ? "VR" : ""].filter(Boolean).join(" · ");
      meta.append(name, sub);

      const btns = document.createElement("div");
      btns.className = "dbemby-inline-actions";
      const copy = document.createElement("button");
      copy.type = "button";
      copy.className = "dbemby-ghost-btn";
      copy.textContent = "复制短链";
      copy.addEventListener("click", () => copyTextToClipboard(item.shortUrl, `已复制 ${item.fileName} 短链`));
      const play = document.createElement("button");
      play.type = "button";
      play.className = "dbemby-primary-btn";
      play.title = `使用 ${itemPlayerName} 播放`;
      play.innerHTML = `${UI_ICONS.playDirect}<span>${itemScheme === "copy" ? "复制" : itemPlayerName}</span>`;
      play.addEventListener("click", () => {
        launchExternalPlayer(item.shortUrl, itemScheme, item.fileName, { cancelOtherAutoPlay: true, code });
        modal.close();
      });
      btns.append(copy, play);
      row.append(meta, btns);
      list.append(row);
    }
    modal.body.append(list);

    const footLeft = document.createElement("div");
    footLeft.className = "dbemby-foot-left";
    const footRight = document.createElement("div");
    footRight.className = "dbemby-foot-right";
    const closeBtn = document.createElement("button");
    closeBtn.type = "button";
    closeBtn.className = "dbemby-ghost-btn";
    closeBtn.textContent = "关闭";
    closeBtn.addEventListener("click", () => modal.close());
    if (record.m3uUrl) {
      const playAll = document.createElement("button");
      playAll.type = "button";
      playAll.className = "dbemby-primary-btn";
      playAll.innerHTML = `${UI_ICONS.playDirect}<span>${playerName} 全部连播 (.m3u)</span>`;
      playAll.addEventListener("click", () => {
        launchExternalPlayer(record.m3uUrl, allScheme, `${code} 全集`, { cancelOtherAutoPlay: true, code });
        modal.close();
      });
      footRight.append(closeBtn, playAll);
    } else {
      footRight.append(closeBtn);
    }
    modal.footer.append(footLeft, footRight);
  }

  async function handleDirectPlay(code, context = null, triggerButton = null) {
    if (triggerButton && triggerButton.dataset.busy === "1") return;
    const targetCode = code || getPageCode();
    if (!targetCode) {
      showToast("没有识别到当前作品的番号", "error");
      return;
    }
    const cfg = getConfig();
    if (!cfg.serverUrl) {
      showToast("请先在设置中配置 dbemby-115 服务地址", "error");
      openSettingsModal();
      return;
    }

    const playNow = (record) => {
      if (record.items && record.items.length > 1) {
        openMultiPartPlayModal(targetCode, record);
      } else {
        const label = record.items?.[0]?.fileName || targetCode;
        const scheme = resolvePlayerScheme(targetCode, record, label, cfg);
        launchExternalPlayer(record.shortUrl, scheme, label, { cancelOtherAutoPlay: true, code: targetCode });
      }
    };

    // Fast-path: if browser cache already confirms it's in library, launch with 0ms wait!
    const cached = getCachedPlayRecord(targetCode);
    if (cached && cached.found && cached.record) {
      playNow(cached.record);
      return;
    }

    const startAutoFloatingPush = () => {
      if (!cfg.token) {
        showToast("请先配置 dbemby-115 API Token", "error");
        openSettingsModal();
        return;
      }
      const playerName = getPlayerLabelFor(targetCode, null, "", cfg);
      const prewarmed = getPrewarmedBestForCode(targetCode);
      if (prewarmed && prewarmed.url) {
        enqueuePushJob({
          code: targetCode,
          magnet: prewarmed.url,
          autoPlay: true,
          hints: prewarmed.hints || null,
          context: context || { code: targetCode },
          initialNote: `预热最优直推：${prewarmed.name}${prewarmed.matchSummary ? ` (${prewarmed.matchSummary})` : ""}`,
        });
        return;
      }
      if (context && context.movieId) {
        // List card auto-mode: enqueue directly in right-side floating tray with zero modal!
        enqueuePushJob({
          code: targetCode,
          movieId: context.movieId,
          autoPlay: true,
          context,
          initialNote: `未入库，正在右侧自动优选并推送，完成后唤起 ${playerName}…`,
        });
        return;
      }
      // Detail page fallback when prewarm had no magnets
      const magnets = getMagnets();
      const idx = chooseDefaultDownloadIndex(magnets);
      if (idx >= 0 && magnets[idx] && magnets[idx].url) {
        enqueuePushJob({
          code: targetCode,
          magnet: magnets[idx].url,
          autoPlay: true,
          context: { code: targetCode },
          initialNote: `自动优选：${magnets[idx].name}`,
        });
      } else {
        open115Modal({
          context: { code: targetCode },
          magnets,
          autoPlayAfterPush: true,
          notice: `未在索引中找到 ${targetCode}，且页面未检测到可用磁力链接；请手动粘贴后推送，完成后将自动入库并唤起 ${playerName}。`,
        });
      }
    };

    // Fast-path for auto mode when page batch lookup already confirmed not in library -> 0ms into right-side floating queue!
    if (cached && !cached.found && cfg.playMissingBehavior === "auto") {
      startAutoFloatingPush();
      return;
    }

    if (triggerButton) {
      triggerButton.dataset.busy = "1";
      triggerButton.classList.add("is-busy");
    }
    try {
      let lookupResult = { found: false, record: null };
      try {
        lookupResult = await lookupPlayMedia(targetCode, { force: true });
      } catch (error) {
        showToast(`查询播放索引失败：${error.message || error}`, "error");
        return;
      }

      if (lookupResult.found && lookupResult.record) {
        playNow(lookupResult.record);
        return;
      }

      // Auto mode: skip 115 push modal completely and show directly in right-side floating queue!
      if (cfg.playMissingBehavior === "auto") {
        startAutoFloatingPush();
        return;
      }

      // Manual mode: open 115 push modal so user can pick magnet; clicking start will smoothly shrink to right-side tray!
      let magnets = [];
      let fetchError = "";
      if (context && context.movieId) {
        const preEntry = getPrewarmedWorkEntry(targetCode);
        if (preEntry && Array.isArray(preEntry.magnets) && preEntry.magnets.length) {
          magnets = preEntry.magnets;
        } else {
          try {
            const entry = await loadMagnetsForCard(context.movieId);
            magnets = entry.magnets || [];
          } catch (error) {
            fetchError = error.message || String(error);
          }
        }
      } else {
        magnets = getDetailModalMagnets(targetCode);
      }

      const playerName = getPlayerLabelFor(targetCode, null, "", cfg);
      const reason = fetchError
        ? `未在索引中找到 ${targetCode}，且未能自动读取磁力链接（${fetchError}）；请手动粘贴链接后推送，完成后将自动入库并起播。`
        : !magnets.length
          ? `未在索引中找到 ${targetCode}，且页面未检测到磁力链接；请手动粘贴链接后推送，完成后将自动入库并起播。`
          : `未在索引中找到 ${targetCode}，请选择资源开始推送；点击开始后窗口将缩至右侧悬浮展示进度并自动唤起 ${playerName}。`;
      open115Modal({
        context: context || { code: targetCode },
        magnets,
        autoPlayAfterPush: true,
        notice: reason,
      });
    } finally {
      if (triggerButton) {
        delete triggerButton.dataset.busy;
        triggerButton.classList.remove("is-busy");
      }
    }
  }

  // Live indicator registry (keeps detail FAB + all list card direct-play icons in sync)
  const trackedPlayButtons = new Map(); // canonicalKey -> Set<{ button, code, isDock }>
  const pendingBatchCodes = new Set();
  let batchLookupTimer = null;

  function syncLibraryCornerBadge(button, code, entry, isDock = false) {
    let host = null;
    let cardCtx = null;
    if (isDock) {
      host = document.querySelector(".column-video-cover");
    } else {
      const card = button ? button.closest(".item") : null;
      host = card ? card.querySelector(".cover") : null;
      if (card) cardCtx = getCardContext(card);
    }
    if (!host) return;
    let badge = host.querySelector(":scope > .dbemby-lib-badge");
    const inLib = Boolean(entry && entry.found && entry.record);
    if (!inLib) {
      if (badge) badge.remove();
      return;
    }
    const count = entry.record.items ? entry.record.items.length : 1;
    const playerName = getPlayerLabelFor(code, entry.record);
    if (!badge) {
      badge = document.createElement("span");
      badge.className = "dbemby-lib-badge";
      badge.setAttribute("role", "button");
      badge.setAttribute("tabindex", "0");
      badge.addEventListener("click", (ev) => {
        ev.preventDefault();
        ev.stopPropagation();
        if (typeof ev.stopImmediatePropagation === "function") ev.stopImmediatePropagation();
        handleDirectPlay(badge.dataset.code || code, cardCtx, button);
      }, true);
      host.append(badge);
    }
    badge.dataset.code = code;
    badge.title = count > 1
      ? `已入库（${count} 集）· 点击用 ${playerName} 播放`
      : `已入库 · 点击用 ${playerName} 秒播`;
    badge.innerHTML = `${UI_ICONS.check}<span>${count > 1 ? `已入库 · ${count}P` : "已入库"}</span>`;
  }

  function applyPlayButtonState(button, code, entry, isDock = false) {
    if (!button || !button.isConnected) return;
    const playerName = getPlayerLabelFor(code, entry?.record || null);
    if (entry && entry.found && entry.record) {
      button.classList.add("is-in-library");
      const count = entry.record.items ? entry.record.items.length : 1;
      const firstFile = entry.record.items?.[0]?.fileName || code;
      button.title = count > 1
        ? `已入库（${count} 集）· 点击 ${playerName} 播放 ${code}`
        : `已入库（${firstFile}）· 点击 ${playerName} 秒播`;
      if (isDock) {
        button.innerHTML = `${UI_ICONS.playDirect}<span>秒播</span>`;
      }
    } else {
      button.classList.remove("is-in-library");
      button.title = `播放 ${code} 正片（未入库将自动衔接 115 推送后 ${playerName} 起播）`;
      if (isDock) {
        button.innerHTML = `${UI_ICONS.playDirect}<span>正片</span>`;
      }
    }
    syncLibraryCornerBadge(button, code, entry, isDock);
  }

  function registerPlayButton(code, button, isDock = false) {
    let key;
    try {
      key = playCodeKey(code);
    } catch (_) {
      return;
    }
    if (!trackedPlayButtons.has(key)) trackedPlayButtons.set(key, new Set());
    const set = trackedPlayButtons.get(key);
    for (const item of [...set]) {
      if (!item.button.isConnected) set.delete(item);
    }
    set.add({ button, code, isDock });
    const cached = getCachedPlayRecord(code);
    if (cached) applyPlayButtonState(button, code, cached, isDock);
  }

  playIndexListeners.add((code, entry) => {
    let key;
    try {
      key = playCodeKey(code);
    } catch (_) {
      return;
    }
    const set = trackedPlayButtons.get(key);
    if (!set) return;
    for (const item of [...set]) {
      if (!item.button.isConnected) {
        set.delete(item);
        continue;
      }
      applyPlayButtonState(item.button, item.code, entry, item.isDock);
    }
    if (set.size === 0) trackedPlayButtons.delete(key);
    scheduleListFilterSync();
  });

  function scheduleBatchPlayLookup(code) {
    if (!getConfig().serverUrl) return;
    try {
      const norm = normalizeCodeInput(code);
      if (getCachedPlayRecord(norm)) return;
      pendingBatchCodes.add(norm);
    } catch (_) {
      return;
    }
    clearTimeout(batchLookupTimer);
    batchLookupTimer = setTimeout(() => {
      const codes = [...pendingBatchCodes];
      pendingBatchCodes.clear();
      if (!codes.length) return;
      batchLookupPlayMedia(codes).catch(() => {
        // silently ignore if LE service is temporarily unreachable
      });
    }, 60);
  }

  function refreshCurrentPagePlayIndicators(force = false) {
    if (!getConfig().serverUrl) return;
    const detailCode = getPageCode();
    if (getMovieId() && detailCode) {
      lookupPlayMedia(detailCode, { prewarm: true, force }).catch(() => {});
      return;
    }
    const codes = [];
    for (const [k, set] of trackedPlayButtons.entries()) {
      for (const item of [...set]) {
        if (!item.button.isConnected) {
          set.delete(item);
          continue;
        }
        codes.push(item.code);
      }
      if (set.size === 0) trackedPlayButtons.delete(k);
    }
    if (codes.length) batchLookupPlayMedia(codes).catch(() => {});
  }

  // Live Emby indicator registry & Detail-Page Prewarm + Parallel Emby Ingest
  const trackedEmbyButtons = new Map(); // canonicalKey -> Set<{ button, code, isDock }>

  function applyEmbyButtonState(button, code, entry, isDock = false) {
    if (!button || !button.isConnected) return;
    if (entry && entry.inEmby) {
      button.classList.add("is-in-emby");
      button.title = `已在 Emby 媒体库（点击直接打开 Emby，Shift+点击重新刮削）`;
      if (isDock) {
        button.innerHTML = `${UI_ICONS.emby}<span>已在 Emby</span>`;
      }
    } else {
      button.classList.remove("is-in-emby");
      const lib = getCachedPlayRecord(code);
      const inLib = Boolean(lib && lib.found && lib.record);
      const embyAuto = effectiveEmbyAutoPlay();
      const playerName = getPlayerLabelFor(code, lib && lib.record ? lib.record : null);
      const preBest = getPrewarmedBestForCode(code);
      const preNote = preBest && preBest.url
        ? `\n已预选最优磁力（${preBest.source === "merged" ? "多站聚合" : "原生"}）：${preBest.name}${preBest.matchSummary ? ` · ${preBest.matchSummary}` : ""}`
        : "";
      if (inLib) {
        button.title = embyAuto
          ? `已在 115 库 · 点击立即用 ${playerName} 开播并并发生成 STRM 入库 Emby`
          : `已在 115 库 · 点击 2 秒生成 STRM 并并发刮削入库 Emby`;
      } else {
        button.title = (embyAuto
          ? `一键并发入库 115（落地即用 ${playerName} 起播）+ 并发刮削入库 Emby`
          : `一键并发入库 115 + MTT 预刮削 + 生成 STRM 入库 Emby`) + preNote;
      }
      if (isDock) {
        button.innerHTML = `${UI_ICONS.emby}<span>Emby</span>`;
      }
    }
  }

  function refreshTrackedEmbyButtonTitles() {
    for (const set of trackedEmbyButtons.values()) {
      for (const item of [...set]) {
        if (!item.button.isConnected) {
          set.delete(item);
          continue;
        }
        applyEmbyButtonState(item.button, item.code, getCachedEmbyStatus(item.code), item.isDock);
      }
    }
  }

  function registerEmbyButton(code, button, isDock = false) {
    let key;
    try {
      key = playCodeKey(code);
    } catch (_) {
      return;
    }
    if (!trackedEmbyButtons.has(key)) trackedEmbyButtons.set(key, new Set());
    const set = trackedEmbyButtons.get(key);
    for (const item of [...set]) {
      if (!item.button.isConnected) set.delete(item);
    }
    set.add({ button, code, isDock });
    const cached = getCachedEmbyStatus(code);
    if (cached) applyEmbyButtonState(button, code, cached, isDock);
  }

  embyStatusListeners.add((code, entry) => {
    let key;
    try {
      key = playCodeKey(code);
    } catch (_) {
      return;
    }
    const set = trackedEmbyButtons.get(key);
    if (!set) return;
    for (const item of [...set]) {
      if (!item.button.isConnected) {
        set.delete(item);
        continue;
      }
      applyEmbyButtonState(item.button, item.code, entry, item.isDock);
    }
    if (set.size === 0) trackedEmbyButtons.delete(key);
  });

  function extractDetailPageHints(rootDoc = document) {
    const isLive = rootDoc === document;
    if (isLive && !getMovieId()) return null;
    if (!rootDoc || typeof rootDoc.querySelector !== "function") return null;
    const hints = {};
    const titleEl = rootDoc.querySelector(".video-detail .current-title, h2.title strong.current-title, h2.title");
    if (titleEl) hints.title = (titleEl.textContent || "").trim();
    const coverImg = rootDoc.querySelector(".column-video-cover img.video-cover, .column-video-cover img");
    if (coverImg) {
      const src = coverImg.getAttribute("src") || coverImg.getAttribute("data-src") || coverImg.src || "";
      if (src) hints.coverUrl = src;
    }
    const blocks = rootDoc.querySelectorAll(".movie-panel-info .panel-block");
    for (const b of blocks) {
      const lbl = (b.querySelector("strong")?.textContent || "").trim();
      const valEl = b.querySelector(".value");
      if (!valEl) continue;
      if (/日期|Date/i.test(lbl)) hints.releaseDate = (valEl.textContent || "").trim();
      else if (/片商|Maker/i.test(lbl)) hints.maker = (valEl.textContent || "").trim();
      else if (/演員|演员|Actor/i.test(lbl)) {
        hints.actors = [...valEl.querySelectorAll("a")].map((a) => (a.textContent || "").trim()).filter(Boolean);
      } else if (/類別|类别|Tags/i.test(lbl)) {
        hints.tags = [...valEl.querySelectorAll("a")].map((a) => (a.textContent || "").trim()).filter(Boolean);
      }
    }
    return Object.keys(hints).length ? hints : null;
  }

  const WORK_PREWARM_TTL_MS = 5 * 60 * 1000;
  const prewarmedWorkMap = new Map(); // canonicalCode -> { code, movieId, url, hash, name, size, sizeBytes, matchSummary, source, poolCount, magnets, hints, at }
  const prewarmedWorkInflight = new Map(); // canonicalCode -> Promise
  const fullPrewarmCooldownMap = new Map(); // canonicalCode -> timestamp
  let detailPrewarmedBest = null; // { code, url, hash, name, size, sizeBytes, matchSummary, source, poolCount, at }
  let detailDockPush115Btn = null;

  function storePrewarmedWorkCandidates(rawCode, candidates, { movieId = "", hints = null, source = "native" } = {}) {
    let norm;
    let canon;
    try {
      norm = normalizeCodeInput(rawCode);
      canon = playCodeKey(norm);
    } catch (_) {
      return null;
    }
    const prev = prewarmedWorkMap.get(canon) || null;
    const list = Array.isArray(candidates) ? candidates : [];
    const modalMagnets = list.map((m) => (m && m.maglink && !m.url
      ? {
          url: m.maglink,
          type: m.isEd2k ? "ed2k" : "magnet",
          name: m.title,
          size: m.size,
          sizeBytes: m.sizeBytes,
          files: m.files,
          date: m.date,
          dateMs: m.dateMs,
          tags: m.tags,
          hasNative: m.hasNative,
          sourceCount: m.sourceCount,
          sources: m.sources,
        }
      : m));
    const best = chooseBestMagnetCandidate(modalMagnets);
    const mergedHints = hints ? { ...(prev?.hints || {}), ...hints } : (prev?.hints || null);
    const entry = {
      code: norm,
      movieId: String(movieId || prev?.movieId || ""),
      url: best && best.url ? best.url : "",
      hash: best && best.url ? (best.hash || magnetHashOf(best.url)) : "",
      name: best ? best.name : "",
      size: best ? best.size : "",
      sizeBytes: best ? best.sizeBytes : 0,
      matchSummary: best ? (best.matchSummary || "") : "",
      source: source || prev?.source || "native",
      poolCount: modalMagnets.length,
      magnets: modalMagnets,
      hints: mergedHints,
      at: Date.now(),
    };
    prewarmedWorkMap.delete(canon);
    prewarmedWorkMap.set(canon, entry);
    if (prewarmedWorkMap.size > 60) {
      prewarmedWorkMap.delete(prewarmedWorkMap.keys().next().value);
    }
    if (getMovieId() && codesEquivalent(getPageCode(), norm)) {
      detailPrewarmedBest = entry;
      updateDetailDockPrewarmTooltips();
    } else {
      refreshTrackedEmbyButtonTitles();
    }
    return entry;
  }

  function getPrewarmedWorkEntry(rawCode) {
    if (!rawCode) return null;
    let canon;
    try {
      canon = playCodeKey(rawCode);
    } catch (_) {
      return null;
    }
    const entry = prewarmedWorkMap.get(canon);
    if (!entry) return null;
    if (Date.now() - entry.at > WORK_PREWARM_TTL_MS) {
      prewarmedWorkMap.delete(canon);
      return null;
    }
    return entry;
  }

  function getPrewarmedInflightForCode(rawCode) {
    if (!rawCode) return null;
    try {
      return prewarmedWorkInflight.get(playCodeKey(rawCode)) || null;
    } catch (_) {
      return null;
    }
  }

  function getPrewarmedBestForCode(rawCode) {
    if (!rawCode) return null;
    if (getMovieId() && detailPrewarmedBest && codesEquivalent(detailPrewarmedBest.code, rawCode) && detailPrewarmedBest.url) {
      return detailPrewarmedBest;
    }
    const entry = getPrewarmedWorkEntry(rawCode);
    if (entry && entry.url) return entry;
    if (getMovieId() && codesEquivalent(getPageCode(), rawCode)) {
      const fresh = refreshDetailPrewarmBestMagnet(rawCode);
      return fresh && fresh.url ? fresh : null;
    }
    return null;
  }

  function reRankPrewarmedWorks() {
    const now = Date.now();
    for (const [canon, entry] of [...prewarmedWorkMap.entries()]) {
      if (now - entry.at > WORK_PREWARM_TTL_MS) {
        prewarmedWorkMap.delete(canon);
        continue;
      }
      if (Array.isArray(entry.magnets) && entry.magnets.length) {
        const best = chooseBestMagnetCandidate(entry.magnets);
        entry.url = best && best.url ? best.url : "";
        entry.hash = best && best.url ? (best.hash || magnetHashOf(best.url)) : "";
        entry.name = best ? best.name : "";
        entry.size = best ? best.size : "";
        entry.sizeBytes = best ? best.sizeBytes : 0;
        entry.matchSummary = best ? (best.matchSummary || "") : "";
      }
    }
  }

  function updateDetailDockPrewarmTooltips() {
    if (!getMovieId()) return;
    const code = getPageCode();
    if (!code) return;
    const best = detailPrewarmedBest && codesEquivalent(detailPrewarmedBest.code, code) ? detailPrewarmedBest : null;
    if (detailDockPush115Btn && detailDockPush115Btn.isConnected) {
      const cfg = getConfig();
      if (cfg.playMissingBehavior === "auto" && best && best.url) {
        const srcTag = best.source === "merged" ? "多站聚合" : "原生";
        detailDockPush115Btn.title = `已预选最优磁力（${srcTag}）：${best.name}${best.matchSummary ? ` · ${best.matchSummary}` : ""}\n点击立即推送 115（Shift+点击手动挑磁力）`;
      } else {
        detailDockPush115Btn.title = best && best.url
          ? `115 推送（已按优先级预选：${best.name}${best.matchSummary ? ` · ${best.matchSummary}` : ""}）`
          : "推送作品到 115";
      }
    }
    refreshTrackedEmbyButtonTitles();
  }

  function refreshDetailPrewarmBestMagnet(codeOverride = "", candidates = null, source = "") {
    if (!getMovieId()) {
      detailPrewarmedBest = null;
      return null;
    }
    const rawCode = codeOverride || getPageCode();
    if (!rawCode) {
      detailPrewarmedBest = null;
      return null;
    }
    let norm;
    try {
      norm = normalizeCodeInput(rawCode);
    } catch (_) {
      return null;
    }
    if (!codesEquivalent(getPageCode(), norm)) return null;

    let pool = candidates;
    let src = source;
    if (!Array.isArray(pool)) {
      if (aggPanelState && codesEquivalent(aggPanelState.code, norm) && typeof aggPanelState.getMerged === "function") {
        pool = aggPanelState.getMerged();
        src = aggPanelState.searched ? "merged" : "native";
      } else {
        pool = getMagnets();
        src = "native";
      }
    }
    return storePrewarmedWorkCandidates(norm, pool, {
      movieId: getMovieId(),
      hints: extractDetailPageHints(),
      source: src || "native",
    });
  }

  function getPrewarmedBestMagnet(code) {
    return getPrewarmedBestForCode(code);
  }

  async function handleDetail115Push(triggerButton = null, event = null) {
    const targetCode = getPageCode();
    if (!targetCode) {
      showToast("没有识别到当前作品的番号", "error");
      return;
    }
    const cfg = getConfig();
    const forceManual = Boolean(event && event.shiftKey);
    const cachedPlay = getCachedPlayRecord(targetCode);
    const alreadyIn115 = Boolean(cachedPlay && cachedPlay.found && cachedPlay.record);

    if (forceManual || cfg.playMissingBehavior !== "auto" || alreadyIn115) {
      open115Modal({ context: { code: targetCode } });
      return;
    }
    if (!cfg.serverUrl || !cfg.token) {
      showToast("请先配置 dbemby-115 服务地址与 API Token", "error");
      openSettingsModal();
      return;
    }

    let best = getPrewarmedBestMagnet(targetCode);
    if ((!best || !best.url) && aggPanelState && codesEquivalent(aggPanelState.code, targetCode) && aggPanelState.loading && aggPanelState.searchPromise) {
      if (triggerButton) {
        triggerButton.dataset.busy = "1";
        triggerButton.classList.add("is-busy");
      }
      try {
        await Promise.race([aggPanelState.searchPromise, sleep(4000)]);
      } catch (_) {}
      if (triggerButton) {
        delete triggerButton.dataset.busy;
        triggerButton.classList.remove("is-busy");
      }
      best = getPrewarmedBestMagnet(targetCode);
    }

    if (best && best.url) {
      enqueuePushJob({
        code: targetCode,
        magnet: best.url,
        autoPlay: false,
        context: { code: targetCode },
        initialNote: `预热最优直推：${best.name}${best.matchSummary ? ` (${best.matchSummary})` : ""}`,
      });
      return;
    }
    open115Modal({
      context: { code: targetCode },
      notice: `未检测到 ${targetCode} 可用磁力链接，可点击「聚合 4 站搜索」或手动粘贴后推送。`,
    });
  }

  function scheduleWorkServerPrewarm(code, { hints = null, requireDetailPage = false } = {}) {
    if (!code) return Promise.resolve(null);
    if (requireDetailPage && !getMovieId()) return Promise.resolve(null);
    const cfg = getConfig();
    const base = normalizeServerUrl(cfg.serverUrl);
    if (!base || !cfg.token) return Promise.resolve(null);
    let norm;
    try {
      norm = normalizeCodeInput(code);
    } catch (_) {
      return Promise.resolve(null);
    }
    if (requireDetailPage && !codesEquivalent(getPageCode(), norm)) return Promise.resolve(null);
    const lastAt = embyPrewarmCooldownMap.get(norm) || 0;
    if (Date.now() - lastAt < 90000) return Promise.resolve(null);
    const run = async () => {
      if (!serverRuntimeMeta.loaded) {
        await refreshServerMeta(base);
      }
      if (requireDetailPage && !codesEquivalent(getPageCode(), norm)) return null;
      embyPrewarmCooldownMap.set(norm, Date.now());
      if (embyPrewarmCooldownMap.size > 120) {
        embyPrewarmCooldownMap.delete(embyPrewarmCooldownMap.keys().next().value);
      }
      if (!serverRuntimeMeta.embyEnabled) {
        await dbembyServerJson(base, cfg.token, "/api/push/prepare", {
          method: "POST",
          body: { code: norm },
          timeout: 6000,
        });
        return null;
      }
      const res = await dbembyServerJson(base, cfg.token, "/api/emby/prewarm", {
        method: "POST",
        body: { code: norm, prepare115: true, hints: hints || (requireDetailPage ? extractDetailPageHints() : null) },
        timeout: 12000,
      });
      if (res && res.emby) {
        setEmbyStatusCache(norm, res.emby);
      }
      return res;
    };
    return run().catch(() => {
      embyPrewarmCooldownMap.delete(norm);
      return null;
    });
  }

  // Complete work prewarm triggered on trailer playback (list card OR detail page):
  // concurrently warms 115/Emby status + 302 link, 115 landing folder + Emby MTT scrape,
  // JavDB detail magnets & metadata hints, and 4-site aggregated magnet selection!
  function triggerFullWorkPrewarm({ code, movieId = "", hints = null, reason = "trailer" } = {}) {
    if (!code) return null;
    let norm;
    let canon;
    try {
      norm = normalizeCodeInput(code);
      canon = playCodeKey(norm);
    } catch (_) {
      return null;
    }
    const existingInflight = prewarmedWorkInflight.get(canon);
    if (existingInflight) return existingInflight;
    const lastFull = fullPrewarmCooldownMap.get(canon) || 0;
    const cachedWork = getPrewarmedWorkEntry(norm);
    if (Date.now() - lastFull < 90000 && cachedWork && cachedWork.url) {
      return Promise.resolve(cachedWork);
    }
    fullPrewarmCooldownMap.set(canon, Date.now());
    if (fullPrewarmCooldownMap.size > 120) {
      fullPrewarmCooldownMap.delete(fullPrewarmCooldownMap.keys().next().value);
    }

    const cfg = getConfig();
    const onThisDetail = Boolean(getMovieId() && codesEquivalent(getPageCode(), norm));
    const targetMovieId = String(movieId || (onThisDetail ? getMovieId() : "") || "").trim();

    const p = (async () => {
      // Lane 1: Lookup 115 + Emby status (and warm 302 link if already in 115!)
      if (cfg.serverUrl) {
        lookupPlayMedia(norm, { prewarm: true }).catch(() => null);
      }

      // Lane 2: Server-side prewarm (115 landing folder + Emby bucket dirs + MTT metadata scrape + trailer DB)
      const detailHints = hints || (onThisDetail ? extractDetailPageHints() : null);
      scheduleWorkServerPrewarm(norm, { hints: detailHints, requireDetailPage: false });

      // Lane 3 + Lane 4: Native magnets (+ detail hints) AND 4-site aggregated search in parallel -> optimal magnet lock!
      if (onThisDetail) {
        refreshDetailPrewarmBestMagnet(norm);
        if (
          aggPanelState
          && codesEquivalent(aggPanelState.code, norm)
          && !aggPanelState.searched
          && !aggPanelState.loading
          && effectiveMagnetAutoSearch()
          && cfg.serverUrl
          && typeof aggPanelState.runSearch === "function"
        ) {
          await aggPanelState.runSearch({ refresh: false }).catch(() => null);
        }
        return getPrewarmedWorkEntry(norm);
      }

      const nativePromise = targetMovieId
        ? loadMagnetsForCard(targetMovieId)
            .then((entry) => {
              const nativeMags = (entry && entry.magnets) || [];
              const nativeHints = (entry && entry.hints) || detailHints;
              storePrewarmedWorkCandidates(norm, nativeMags, {
                movieId: targetMovieId,
                hints: nativeHints,
                source: "native",
              });
              return { magnets: nativeMags, hints: nativeHints };
            })
            .catch(() => ({ magnets: [], hints: detailHints }))
        : Promise.resolve({ magnets: [], hints: detailHints });

      const aggPromise = (cfg.serverUrl && effectiveMagnetAutoSearch())
        ? searchAggregatedMagnets(norm, { refresh: false })
            .then((res) => (Array.isArray(res?.items) ? res.items : []))
            .catch(() => [])
        : Promise.resolve(null);

      const [nativeRes, remoteItems] = await Promise.all([nativePromise, aggPromise]);
      if (Array.isArray(remoteItems) && (remoteItems.length > 0 || nativeRes.magnets.length > 0)) {
        const merged = mergeAggregatedMagnets(nativeRes.magnets, remoteItems);
        const modalMags = mergedItemsToModalMagnets(merged);
        storePrewarmedWorkCandidates(norm, modalMags, {
          movieId: targetMovieId,
          hints: nativeRes.hints,
          source: remoteItems.length > 0 ? "merged" : "native",
        });
      }
      return getPrewarmedWorkEntry(norm);
    })().finally(() => {
      prewarmedWorkInflight.delete(canon);
    });

    prewarmedWorkInflight.set(canon, p);
    return p;
  }

  function scheduleEmbyDetailPrewarm(code) {
    if (!code || !getMovieId()) return;
    // Immediately lock optimal magnet from native DOM during detail-page prewarm!
    refreshDetailPrewarmBestMagnet(code);
    scheduleWorkServerPrewarm(code, { requireDetailPage: true });
  }

  async function handleEmbyAction(code, context = null, triggerButton = null, event = null) {
    if (triggerButton && triggerButton.dataset.busy === "1") return;
    const targetCode = code || getPageCode();
    if (!targetCode) {
      showToast("没有识别到当前作品的番号", "error");
      return;
    }
    const cfg = getConfig();
    const base = normalizeServerUrl(cfg.serverUrl);
    if (!base || !cfg.token) {
      showToast("请先配置 dbemby-115 服务地址与 API Token", "error");
      openSettingsModal();
      return;
    }
    const forceRescrape = Boolean(event && event.shiftKey);
    if (!cfg.embyAutoPlay && !serverRuntimeMeta.loaded) {
      await refreshServerMeta(base).catch(() => {});
    }
    const shouldAutoPlay = effectiveEmbyAutoPlay(cfg);
    const playerName = getPlayerLabelFor(targetCode, null, "", cfg);

    // 1. Fast-path: already in Emby (unless user held Shift to force re-scrape)
    const cachedEmby = getCachedEmbyStatus(targetCode);
    if (!forceRescrape && cachedEmby && cachedEmby.inEmby && cachedEmby.embyUrl) {
      if (isSafeHttpOrRelativeUrl(cachedEmby.embyUrl, { allowRelative: false })) {
        window.open(cachedEmby.embyUrl, "_blank", "noopener,noreferrer");
        return;
      }
    }

    let hints = getMovieId() ? extractDetailPageHints() : null;

    // 2. Check current 115 + Emby status (fast cache or single lookup; on list cards
    //    speculatively start loading detail magnets in parallel so cold clicks don't serialize!)
    let playEntry = getCachedPlayRecord(targetCode);
    let speculativeMagnetPromise = null;
    if (!playEntry) {
      if (context && context.movieId) {
        speculativeMagnetPromise = loadMagnetsForCard(context.movieId)
          .then((entry) => ({ ok: true, entry }))
          .catch((error) => ({ ok: false, error }));
      }
      if (triggerButton) {
        triggerButton.dataset.busy = "1";
        triggerButton.classList.add("is-busy");
      }
      try {
        playEntry = await lookupPlayMedia(targetCode, { force: true });
      } catch (err) {
        showToast(`查询状态失败：${err.message || err}`, "error");
        return;
      } finally {
        if (triggerButton) {
          delete triggerButton.dataset.busy;
          triggerButton.classList.remove("is-busy");
        }
      }
    }

    const freshEmby = getCachedEmbyStatus(targetCode);
    if (!forceRescrape && freshEmby && freshEmby.inEmby && freshEmby.embyUrl) {
      if (isSafeHttpOrRelativeUrl(freshEmby.embyUrl, { allowRelative: false })) {
        const win = window.open(freshEmby.embyUrl, "_blank", "noopener,noreferrer");
        if (!win) {
          showToast(`${targetCode} 已在 Emby 库中，浏览器拦截了弹窗，请再点一次 Emby 按钮直接打开`);
        }
        return;
      }
    }

    // 3. Case A: Already in 115 library -> direct fast STRM + concurrent MTT scrape (no magnet needed!)
    if (playEntry && playEntry.found && playEntry.record) {
      if (shouldAutoPlay) {
        const rec = playEntry.record;
        const playUrl = rec.isMultiPart && rec.m3uUrl ? rec.m3uUrl : rec.shortUrl;
        if (playUrl) {
          const scheme = resolvePlayerScheme(targetCode, rec, rec.items?.[0]?.fileName || targetCode, cfg);
          launchExternalPlayer(playUrl, scheme, targetCode, { cancelOtherAutoPlay: true, code: targetCode });
        }
      }
      enqueuePushJob({
        code: targetCode,
        embySync: true,
        embyOnly: true,
        hints,
        forceRescrape,
        context: context || { code: targetCode },
        initialNote: shouldAutoPlay
          ? `已在 115 库，已拉起 ${getPlayerLabelFor(targetCode, playEntry.record, "", cfg)} 开播并并发入库 Emby…`
          : "已在 115 库，并发生成 Emby STRM + MTT 预刮削并扫库…",
      });
      return;
    }

    // 4. Case B: Neither in 115 nor in Emby -> parallel 115 push (+ optional auto-play) + Emby MTT pre-scrape!
    if (cfg.playMissingBehavior === "auto") {
      // Check unified prewarmed optimal magnet first (covers BOTH detail-page prewarm AND trailer-click prewarm on list cards!)
      let prewarmed = getPrewarmedBestForCode(targetCode);
      if ((!prewarmed || !prewarmed.url) && aggPanelState && codesEquivalent(aggPanelState.code, targetCode) && aggPanelState.loading && aggPanelState.searchPromise) {
        try {
          await Promise.race([aggPanelState.searchPromise, sleep(4000)]);
        } catch (_) {}
        prewarmed = getPrewarmedBestForCode(targetCode);
      }
      if (prewarmed && prewarmed.url) {
        enqueuePushJob({
          code: targetCode,
          magnet: prewarmed.url,
          autoPlay: shouldAutoPlay,
          embySync: true,
          hints: prewarmed.hints || hints,
          forceRescrape,
          context: context || { code: targetCode },
          initialNote: shouldAutoPlay
            ? `预热最优直推 Emby 并自动起播：${prewarmed.name}${prewarmed.matchSummary ? ` (${prewarmed.matchSummary})` : ""}`
            : `预热最优直推 Emby：${prewarmed.name}${prewarmed.matchSummary ? ` (${prewarmed.matchSummary})` : ""}`,
        });
        return;
      }
      if (context && context.movieId) {
        enqueuePushJob({
          code: targetCode,
          movieId: context.movieId,
          autoPlay: shouldAutoPlay,
          embySync: true,
          hints,
          forceRescrape,
          context,
          initialNote: shouldAutoPlay
            ? `多线程并发：自动选种推送 115（落地即用 ${playerName} 起播）+ Emby 预刮削同步启动…`
            : "多线程并发：自动选种推送 115 + Emby 预刮削与预告片同步启动…",
        });
        return;
      }
      const magnets = getMagnets();
      const idx = chooseDefaultDownloadIndex(magnets);
      if (idx >= 0 && magnets[idx] && magnets[idx].url) {
        enqueuePushJob({
          code: targetCode,
          magnet: magnets[idx].url,
          autoPlay: shouldAutoPlay,
          embySync: true,
          hints,
          forceRescrape,
          context: { code: targetCode },
          initialNote: shouldAutoPlay
            ? `并发入库 Emby 并自动起播（优选：${magnets[idx].name}）`
            : `并发入库 Emby（自动优选：${magnets[idx].name}）`,
        });
        return;
      }
    }

    // Manual mode (or no auto magnet found): fire Emby prewarm + 115 folder prep IMMEDIATELY
    // in background so human think-time while picking a magnet hides 100% of MTT scrape + 115 mkdir!
    dbembyServerJson(base, cfg.token, "/api/emby/prewarm", {
      method: "POST",
      body: { code: targetCode, prepare115: true, hints },
      timeout: 12000,
    }).catch(() => null);

    if (triggerButton) {
      triggerButton.dataset.busy = "1";
      triggerButton.classList.add("is-busy");
    }
    let magnets = [];
    let fetchError = "";
    try {
      if (context && context.movieId) {
        const preEntry = getPrewarmedWorkEntry(targetCode);
        if (preEntry && Array.isArray(preEntry.magnets) && preEntry.magnets.length) {
          magnets = preEntry.magnets;
          if (preEntry.hints) hints = { ...preEntry.hints, ...(hints || {}) };
        } else {
          let entry = null;
          if (speculativeMagnetPromise) {
            const spec = await speculativeMagnetPromise;
            if (!spec || !spec.ok) {
              throw (spec && spec.error) || new Error("读取磁力链接失败");
            }
            entry = spec.entry;
          } else {
            entry = await loadMagnetsForCard(context.movieId);
          }
          magnets = (entry && entry.magnets) || [];
          if (entry && entry.hints) {
            hints = { ...entry.hints, ...(hints || {}) };
          }
        }
      } else {
        magnets = getDetailModalMagnets(targetCode);
      }
    } catch (err) {
      fetchError = err.message || String(err);
    } finally {
      if (triggerButton) {
        delete triggerButton.dataset.busy;
        triggerButton.classList.remove("is-busy");
      }
    }
    open115Modal({
      context: context || { code: targetCode },
      magnets,
      autoPlayAfterPush: shouldAutoPlay,
      embySync: true,
      hints,
      forceRescrape,
      notice: fetchError
        ? `未能自动读取磁力链接（${fetchError}）；请粘贴链接，点击开始后将并行执行 115 离线与 Emby 预刮削入库${shouldAutoPlay ? `并自动拉起 ${playerName} 起播` : ""}。`
        : shouldAutoPlay
          ? `选择资源后点击开始：115 离线落地即用 ${playerName} 自动起播，同时多线程并发完成 Emby 预刮削、写 STRM 与精准扫库。`
          : "选择资源后点击开始：服务端将多线程并发执行 MTT 预刮削（NFO/封面/预告片）与 115 离线，落地即写 STRM 并秒扫入库 Emby。",
    });
  }

  // ---------------------------------------------------------------------------
  // List-page card quick actions
  // ---------------------------------------------------------------------------
  const CARD_ACTION_ICONS = {
    trailer: UI_ICONS.play,
    playDirect: UI_ICONS.playDirect,
    reviews: UI_ICONS.reviews,
    translate: '<span aria-hidden="true">译</span>',
    push115: '<span aria-hidden="true">115</span>',
    emby: UI_ICONS.emby,
  };

  const cardContextCache = new WeakMap();

  function getCardContext(card) {
    if (!card) return null;
    const hit = cardContextCache.get(card);
    if (hit !== undefined) return hit;
    const links = [...card.querySelectorAll("a.box[href], a[href*='/v/']")];
    const link = links.find((item) => movieIdFromHref(item.getAttribute("href") || ""));
    if (!link) return null;
    const movieId = movieIdFromHref(link.getAttribute("href") || "");
    const strongText = card.querySelector(".video-title strong")?.textContent || "";
    const titleText = card.querySelector(".video-title")?.textContent || "";
    const linkTitle = link.getAttribute("title") || "";
    const code = extractCardCode({ strongText, titleText, linkTitle });
    if (!movieId || !code) return null;
    const res = { movieId, code };
    cardContextCache.set(card, res);
    return res;
  }

  function createCardActions(info) {
    const bar = document.createElement("div");
    bar.className = "dbemby-card-actions";
    bar.dataset.movieId = info.movieId;
    bar.dataset.code = info.code;
    bar.setAttribute("data-no-dialog-open", "1");
    const playerName = getPlayerLabelFor(info.code);
    const specs = [
      { action: "trailer", label: `预告片 ${info.code}`, title: `播放 ${info.code} 的预告片（VR 自动使用 VR 播放器）`, html: CARD_ACTION_ICONS.trailer },
      { action: "playDirect", label: `正片播放 ${info.code}`, title: `播放 ${info.code} 正片（未入库将衔接 115 推送后 ${playerName} 起播）`, html: CARD_ACTION_ICONS.playDirect },
      { action: "reviews", label: `短评与相关清单 ${info.code}`, title: `查看 ${info.code} 的短评与相关清单`, html: CARD_ACTION_ICONS.reviews },
      { action: "translate", label: `翻译标题 ${info.code}`, title: `翻译或切换 ${info.code} 的标题`, html: CARD_ACTION_ICONS.translate },
      { action: "push115", label: `115 推送 ${info.code}`, title: `推送 ${info.code} 到 115`, html: CARD_ACTION_ICONS.push115 },
      { action: "emby", label: `入库 Emby ${info.code}`, title: `一键并发入库 115 + MTT 预刮削 + 生成 STRM 入库 Emby`, html: CARD_ACTION_ICONS.emby },
    ];
    let playDirectBtn = null;
    let embyBtn = null;
    for (const spec of specs) {
      const button = document.createElement("button");
      button.type = "button";
      const extraCls = spec.action === "push115"
        ? " dbemby-card-btn-115"
        : spec.action === "emby"
          ? " dbemby-card-btn-emby"
          : spec.action === "translate"
            ? " dbemby-card-btn-trans"
            : "";
      button.className = `dbemby-card-btn${extraCls}`;
      if (spec.action === "translate" && effectiveTranslateMode() === "off") {
        button.hidden = true;
      }
      button.dataset.action = spec.action;
      button.setAttribute("aria-label", spec.label);
      button.title = spec.title;
      button.innerHTML = spec.html;
      if (spec.action === "trailer") {
        let hoverTimer = null;
        button.addEventListener("mouseenter", () => {
          clearTimeout(hoverTimer);
          hoverTimer = setTimeout(() => scheduleTrailerPrefetch(info.code), 180);
        });
        button.addEventListener("mouseleave", () => {
          clearTimeout(hoverTimer);
          hoverTimer = null;
        });
      } else if (spec.action === "playDirect") {
        playDirectBtn = button;
        let prewarmTimer = null;
        button.addEventListener("mouseenter", () => {
          if (!button.classList.contains("is-in-library")) return;
          clearTimeout(prewarmTimer);
          prewarmTimer = setTimeout(() => {
            lookupPlayMedia(info.code, { prewarm: true }).catch(() => {});
          }, 150);
        });
        button.addEventListener("mouseleave", () => {
          clearTimeout(prewarmTimer);
          prewarmTimer = null;
        });
      } else if (spec.action === "emby") {
        embyBtn = button;
      }
      bar.append(button);
    }
    if (playDirectBtn) {
      bar._playDirectBtn = playDirectBtn;
    }
    if (embyBtn) {
      bar._embyBtn = embyBtn;
    }
    bar.addEventListener("click", (event) => {
      const button = event.target.closest(".dbemby-card-btn");
      if (!button || !bar.contains(button)) return;
      event.preventDefault();
      event.stopPropagation();
      if (typeof event.stopImmediatePropagation === "function") event.stopImmediatePropagation();
      handleCardAction(button.dataset.action, info, button, event).catch((error) => {
        showToast(error.message || String(error), "error");
      });
    }, true);
    return bar;
  }

  async function handleCardAction(action, info, button, event = null) {
    if (action === "emby") {
      await handleEmbyAction(info.code, info, button, event);
      return;
    }
    if (action === "trailer") {
      await openTrailer({ code: info.code, movieId: info.movieId });
      return;
    }
    if (action === "playDirect") {
      await handleDirectPlay(info.code, info, button);
      return;
    }
    if (action === "reviews") {
      openCommunity("reviews", { movieId: info.movieId, code: info.code });
      return;
    }
    if (action === "lists") {
      openCommunity("lists", { movieId: info.movieId, code: info.code });
      return;
    }
    if (action === "translate") {
      const card = button ? button.closest(".item") : null;
      if (card) await toggleCardTitleTranslation(card, info.code, button);
      return;
    }
    if (action === "push115") {
      if (!info.movieId || (button && button.dataset.busy === "1")) return;
      const cfg = getConfig();
      const forceManual = Boolean(event && event.shiftKey);
      if (cfg.playMissingBehavior === "auto" && !forceManual) {
        const prewarmed = getPrewarmedBestForCode(info.code);
        if (prewarmed && prewarmed.url) {
          enqueuePushJob({
            code: info.code,
            magnet: prewarmed.url,
            autoPlay: false,
            hints: prewarmed.hints || null,
            context: info,
            initialNote: `预热最优直推：${prewarmed.name}${prewarmed.matchSummary ? ` (${prewarmed.matchSummary})` : ""}`,
          });
          return;
        }
        enqueuePushJob({
          code: info.code,
          movieId: info.movieId,
          autoPlay: false,
          context: info,
          initialNote: "自动按优先级选种并推送 115…",
        });
        return;
      }
      const preEntry = getPrewarmedWorkEntry(info.code);
      if (preEntry && Array.isArray(preEntry.magnets) && preEntry.magnets.length) {
        open115Modal({ context: info, magnets: preEntry.magnets, hints: preEntry.hints || null });
        return;
      }
      const originalTitle = button ? button.title : "";
      if (button) {
        button.dataset.busy = "1";
        button.classList.add("is-busy");
        button.title = `正在读取 ${info.code} 的磁力链接…`;
      }
      try {
        let magnets = [];
        let hints = null;
        let notice = "";
        try {
          const entry = await loadMagnetsForCard(info.movieId);
          magnets = entry.magnets || [];
          hints = entry.hints || null;
          if (!magnets.length) notice = "没有读取到磁力链接，可在下方手动粘贴 magnet / ed2k 链接。";
        } catch (error) {
          notice = `未能自动读取磁力链接：${error.message || error}。可在下方手动粘贴 magnet / ed2k 链接。`;
        }
        open115Modal({ context: info, magnets, hints, notice });
      } finally {
        if (button) {
          delete button.dataset.busy;
          button.classList.remove("is-busy");
          if (originalTitle) button.title = originalTitle;
        }
      }
    }
  }

  function ensureCardActions() {
    if (getMovieId()) {
      document.querySelectorAll(".dbemby-card-actions").forEach((node) => node.remove());
      return;
    }
    injectStyles();
    const cards = document.querySelectorAll(".movie-list .item, .movies .item, .grid .item");
    for (const card of cards) {
      if (card.closest(".dbemby-overlay")) continue;
      const info = getCardContext(card);
      if (!info) continue;
      let bar = card.querySelector(".dbemby-card-actions");
      if (bar && bar.dataset.movieId === info.movieId && bar.dataset.code === info.code) continue;
      if (bar) bar.remove();
      bar = createCardActions(info);
      const tags = card.querySelector(".tags");
      if (tags) {
        tags.append(bar);
      } else {
        const tools = card.querySelector(".javdb-card-tools");
        if (tools) tools.append(bar);
        else card.append(bar);
      }
      if (bar._playDirectBtn) {
        registerPlayButton(info.code, bar._playDirectBtn, false);
        scheduleBatchPlayLookup(info.code);
      }
      if (bar._embyBtn) {
        registerEmbyButton(info.code, bar._embyBtn, false);
      }
    }
  }

  // ---------------------------------------------------------------------------
  // JavDB page parsing and floating dock
  // ---------------------------------------------------------------------------
  function getMovieId() {
    const match = location.pathname.match(/^\/v\/([^/]+)\/?$/);
    if (!match) return "";
    try {
      return decodeURIComponent(match[1]);
    } catch (_) {
      return match[1];
    }
  }

  function getPageCode() {
    const codeElement = document.querySelector('.movie-panel-info .panel-block.first-block .copy-to-clipboard[data-clipboard-text]');
    let raw = codeElement?.getAttribute("data-clipboard-text") || "";
    if (!/^[A-Z0-9]+[-_][A-Z0-9]+$/i.test(raw)) raw = "";
    if (!raw) {
      const titleButton = document.querySelector('button[title*="复制番号"], button[title*="複製番號"], .copy-to-clipboard[title*="番号"], .copy-to-clipboard[title*="番號"]');
      const title = titleButton?.getAttribute("title") || "";
      raw = title.split(/[：:]/).pop().trim();
    }
    if (!raw) raw = document.querySelector("h2.title, .video-detail .title, h1")?.textContent || "";
    if (!raw) raw = document.title || "";
    return extractCode(raw) || "";
  }

  function ensureDock() {
    const isDetail = Boolean(getMovieId());
    let dock = document.getElementById("dbemby-dock");
    if (!isDetail) {
      if (dock) dock.remove();
      return;
    }
    const detailCode = getPageCode();
    if (dock && dock.dataset.code === detailCode) return;
    if (dock) dock.remove();
    injectStyles();
    dock = document.createElement("div");
    dock.id = "dbemby-dock";
    dock.dataset.code = detailCode;
    dock.setAttribute("role", "toolbar");
    dock.setAttribute("aria-label", "JavDB 助手");
    const playerName = getPlayerLabelFor(detailCode);
    let directPlayBtn = null;
    let embyDockBtn = null;
    const entries = [
      { label: "预告片", icon: UI_ICONS.play, className: "dbemby-fab is-primary", handler: () => openTrailer() },
      {
        label: "正片",
        icon: UI_ICONS.playDirect,
        className: "dbemby-fab",
        title: `播放正片（已入库直接 ${playerName} 秒播，未入库衔接 115 推送）`,
        isPlayDirect: true,
        handler: (btn) => handleDirectPlay(getPageCode(), null, btn),
      },
      { label: "短评", icon: UI_ICONS.reviews, className: "dbemby-fab", handler: () => openCommunity("reviews") },
      { label: "相关清单", icon: UI_ICONS.lists, className: "dbemby-fab", handler: () => openCommunity("lists") },
      { label: "字幕", icon: UI_ICONS.subtitles, className: "dbemby-fab", title: "检索外挂中文字幕（迅雷 + SubtitleCat）并一键直传至 115 作品目录", handler: () => openSubtitleModal(getPageCode()) },
      { label: "115 推送", icon: UI_ICONS.cloudPush, className: "dbemby-fab", isPush115: true, handler: (btn, ev) => handleDetail115Push(btn, ev) },
      {
        label: "Emby",
        icon: UI_ICONS.emby,
        className: "dbemby-fab is-emby",
        title: "一键并发入库 115 + MTT 预刮削 + 生成 STRM 入库 Emby（已入库直接打开，Shift+点击重刮）",
        isEmby: true,
        handler: (btn, ev) => handleEmbyAction(getPageCode(), null, btn, ev),
      },
      { sep: true },
      { label: "设置", ariaLabel: "JavDB 助手设置", title: "JavDB 助手设置", icon: UI_ICONS.settings, className: "dbemby-fab is-ghost", handler: openSettingsModal },
    ];
    for (const entry of entries) {
      if (entry.sep) {
        const sep = document.createElement("span");
        sep.className = "dbemby-dock-sep";
        sep.setAttribute("aria-hidden", "true");
        dock.append(sep);
        continue;
      }
      const button = document.createElement("button");
      button.type = "button";
      button.className = entry.className;
      if (entry.ariaLabel) button.setAttribute("aria-label", entry.ariaLabel);
      if (entry.title) button.title = entry.title;
      button.innerHTML = entry.label ? `${entry.icon}<span>${entry.label}</span>` : entry.icon;
      button.addEventListener("click", (event) => {
        event.preventDefault();
        event.stopPropagation();
        entry.handler(button, event);
      });
      if (entry.isPlayDirect) directPlayBtn = button;
      if (entry.isPush115) detailDockPush115Btn = button;
      if (entry.isEmby) embyDockBtn = button;
      dock.append(button);
    }
    document.body.append(dock);
    if (detailCode) {
      refreshDetailPrewarmBestMagnet(detailCode);
      if (directPlayBtn) {
        registerPlayButton(detailCode, directPlayBtn, true);
        if (getConfig().serverUrl) {
          lookupPlayMedia(detailCode, { prewarm: true }).catch(() => {});
        }
      }
      if (embyDockBtn) {
        registerEmbyButton(detailCode, embyDockBtn, true);
      }
      setTimeout(() => scheduleTrailerPrefetch(detailCode), 300);
      setTimeout(() => scheduleEmbyDetailPrewarm(detailCode), 220);
    }
  }

  // ---------------------------------------------------------------------------
  // Inline Native Magnet Push Bar & 4-Site Stable Aggregator Panel
  // ---------------------------------------------------------------------------
  const AGG_SITE_DEFS = [
    { key: "javdb", label: "JavDB" },
    { key: "sukebei", label: "Sukebei" },
    { key: "u3c3", label: "U3C3" },
    { key: "u9a9", label: "U9A9" },
    { key: "omag", label: "ØMagnet" },
  ];

  function createMagnetInlineActionBar({ code, url, title = "", showDest = false } = {}) {
    const bar = document.createElement("div");
    bar.className = "dbemby-mag-bar";
    const left = document.createElement("div");
    left.className = "dbemby-mag-bar-left";
    const right = document.createElement("div");
    right.className = "dbemby-mag-bar-right";

    const targetCode = code || getPageCode();
    const playerName = getPlayerLabelFor(targetCode);

    const pushPlayBtn = document.createElement("button");
    pushPlayBtn.type = "button";
    pushPlayBtn.className = "dbemby-mag-act is-primary";
    pushPlayBtn.title = `直推此链接至 115，完成后自动唤起 ${playerName}`;
    pushPlayBtn.innerHTML = `${UI_ICONS.playDirect}<span>推送并播</span>`;
    pushPlayBtn.addEventListener("click", (e) => {
      e.preventDefault();
      e.stopPropagation();
      const c = targetCode || getPageCode();
      if (!c) {
        showToast("未识别到当前作品番号", "error");
        return;
      }
      enqueuePushJob({
        code: c,
        magnet: url,
        autoPlay: true,
        context: { code: c },
        initialNote: `单条直推并播：${title || linkName(url) || c}`,
      });
    });

    const pushOnlyBtn = document.createElement("button");
    pushOnlyBtn.type = "button";
    pushOnlyBtn.className = "dbemby-mag-act";
    pushOnlyBtn.title = "仅推送到 115 归档入库（不自动拉起播放器）";
    pushOnlyBtn.innerHTML = `${UI_ICONS.cloudPush}<span>115 推送</span>`;
    pushOnlyBtn.addEventListener("click", (e) => {
      e.preventDefault();
      e.stopPropagation();
      const c = targetCode || getPageCode();
      if (!c) {
        showToast("未识别到当前作品番号", "error");
        return;
      }
      enqueuePushJob({
        code: c,
        magnet: url,
        autoPlay: false,
        context: { code: c },
        initialNote: `单条直推归档：${title || linkName(url) || c}`,
      });
    });

    left.append(pushPlayBtn, pushOnlyBtn);

    if (serverRuntimeMeta.embyEnabled) {
      const embyBtn = document.createElement("button");
      embyBtn.type = "button";
      embyBtn.className = "dbemby-mag-act is-emby";
      const embyAuto = effectiveEmbyAutoPlay();
      embyBtn.title = embyAuto
        ? `直推此链接至 115，落地即用 ${playerName} 自动起播 + 并发入库 Emby`
        : "直推此链接至 115 并并发入库 Emby（可在设置中开启自动起播）";
      embyBtn.innerHTML = `${UI_ICONS.emby}<span>Emby</span>`;
      embyBtn.addEventListener("click", (e) => {
        e.preventDefault();
        e.stopPropagation();
        const c = targetCode || getPageCode();
        if (!c) {
          showToast("未识别到当前作品番号", "error");
          return;
        }
        const auto = effectiveEmbyAutoPlay();
        enqueuePushJob({
          code: c,
          magnet: url,
          autoPlay: auto,
          embySync: true,
          hints: getMovieId() ? extractDetailPageHints() : null,
          context: { code: c },
          initialNote: auto
            ? `直推 115 并播 + 并发入库 Emby：${title || linkName(url) || c}`
            : `直推 115 + 并发入库 Emby：${title || linkName(url) || c}`,
        });
      });
      left.append(embyBtn);
    }

    const copyBtn = document.createElement("button");
    copyBtn.type = "button";
    copyBtn.className = "dbemby-mag-act is-ghost";
    copyBtn.title = "复制链接到剪贴板";
    copyBtn.innerHTML = `${UI_ICONS.copy}<span>复制</span>`;
    let copiedTimer = null;
    copyBtn.addEventListener("click", (e) => {
      e.preventDefault();
      e.stopPropagation();
      copyTextToClipboard(url, "已复制链接");
      copyBtn.classList.add("is-copied");
      copyBtn.innerHTML = `${UI_ICONS.check}<span>已复制</span>`;
      clearTimeout(copiedTimer);
      copiedTimer = setTimeout(() => {
        if (!copyBtn.isConnected) return;
        copyBtn.classList.remove("is-copied");
        copyBtn.innerHTML = `${UI_ICONS.copy}<span>复制</span>`;
      }, 1600);
    });
    left.append(copyBtn);

    if (showDest && targetCode) {
      try {
        const dest = document.createElement("span");
        dest.className = "dbemby-mag-dest";
        dest.textContent = targetDirFor(serverRuntimeMeta.root, targetCode);
        dest.title = `115 直落目录：${dest.textContent}`;
        right.append(dest);
      } catch (_) {
        // ignore invalid code
      }
    }

    bar.append(left);
    if (right.childNodes.length) bar.append(right);
    return bar;
  }

  function ensureNativeMagnetActions() {
    if (!getMovieId()) return;
    const code = getPageCode();
    if (!code) return;
    const rows = document.querySelectorAll("#magnets-content .item");
    if (!rows.length) return;
    injectStyles();
    for (const row of rows) {
      if (row.closest("#dbemby-agg-panel") || row.closest(".dbemby-overlay")) continue;
      const copyButton = row.querySelector(".copy-to-clipboard[data-clipboard-text]");
      const anchor = row.querySelector('a[href^="magnet:"], a[href^="ed2k://"]');
      const url = [copyButton?.getAttribute("data-clipboard-text") || "", anchor?.getAttribute("href") || ""]
        .map((v) => String(v || "").trim())
        .find((v) => isExtractableDownloadUrl(v)) || "";
      if (!url) continue;
      if (row.dataset.dbembyMagBound === url && row.querySelector(".dbemby-mag-bar")) continue;
      row.querySelectorAll(".dbemby-mag-bar").forEach((n) => n.remove());
      row.dataset.dbembyMagBound = url;
      row.classList.add("dbemby-mag-host");
      const title = row.querySelector(".name")?.textContent?.trim() || anchor?.textContent?.trim() || linkName(url);
      const size = row.querySelector(".meta")?.textContent?.trim() || "";
      const bar = createMagnetInlineActionBar({ code, url, title, size, showDest: true });
      row.append(bar);
    }
  }

  let aggPanelState = null;

  function ensureMagnetAggregatorPanel() {
    const isDetail = Boolean(getMovieId());
    let panel = document.getElementById("dbemby-agg-panel");
    if (!isDetail) {
      if (panel) panel.remove();
      aggPanelState = null;
      return;
    }
    const code = getPageCode();
    if (!code) return;
    if (panel && panel.dataset.code === code && aggPanelState && aggPanelState.code === code) {
      return;
    }
    if (panel) panel.remove();

    const magnetsRoot = document.getElementById("magnets-content");
    const nativeBlock = magnetsRoot
      ? (magnetsRoot.closest("article.message.video-panel") || magnetsRoot.closest(".message-body") || magnetsRoot)
      : null;
    let mountAnchor = nativeBlock;
    let insertPos = "beforebegin";
    if (!mountAnchor) {
      mountAnchor = document.querySelector(".movie-panel-info")?.closest(".panel, .column, .video-meta-panel") || null;
      insertPos = "afterend";
    }
    if (!mountAnchor || !mountAnchor.parentElement) return;

    injectStyles();
    if (nativeBlock) nativeBlock.classList.add("dbemby-native-magnets-hidden");
    panel = document.createElement("section");
    panel.id = "dbemby-agg-panel";
    panel.dataset.code = code;

    const head = document.createElement("div");
    head.className = "dbemby-agg-head";
    const headLeft = document.createElement("div");
    headLeft.className = "dbemby-agg-head-left";
    const title = document.createElement("span");
    title.className = "dbemby-agg-title";
    title.textContent = "多站磁力聚合";
    const codeBadge = document.createElement("span");
    codeBadge.className = "dbemby-badge dbemby-badge-mono";
    codeBadge.textContent = code;
    const statEl = document.createElement("span");
    statEl.className = "dbemby-agg-stat";
    headLeft.append(title, codeBadge, statEl);

    const headRight = document.createElement("div");
    headRight.className = "dbemby-agg-head-right";
    const retryFailedBtn = document.createElement("button");
    retryFailedBtn.type = "button";
    retryFailedBtn.className = "dbemby-mag-act";
    retryFailedBtn.hidden = true;
    retryFailedBtn.innerHTML = `${UI_ICONS.refresh}<span>重试失败</span>`;
    const searchBtn = document.createElement("button");
    searchBtn.type = "button";
    searchBtn.className = "dbemby-mag-act is-primary";
    searchBtn.innerHTML = `${UI_ICONS.refresh}<span>刷新聚合</span>`;
    let nativeToggleBtn = null;
    if (nativeBlock) {
      nativeToggleBtn = document.createElement("button");
      nativeToggleBtn.type = "button";
      nativeToggleBtn.className = "dbemby-mag-act is-ghost";
      nativeToggleBtn.textContent = "原版";
      nativeToggleBtn.title = "临时展开或隐藏 JavDB 原始磁力板块";
      nativeToggleBtn.addEventListener("click", () => {
        const showing = nativeBlock.classList.toggle("dbemby-native-magnets-hidden") === false;
        nativeToggleBtn.textContent = showing ? "隐藏原版" : "原版";
      });
    }
    const toggleBtn = document.createElement("button");
    toggleBtn.type = "button";
    toggleBtn.className = "dbemby-mag-act is-ghost";
    toggleBtn.textContent = "收起";
    headRight.append(retryFailedBtn, searchBtn);
    if (nativeToggleBtn) headRight.append(nativeToggleBtn);
    headRight.append(toggleBtn);
    head.append(headLeft, headRight);

    const body = document.createElement("div");
    body.className = "dbemby-agg-body";
    body.hidden = false;

    const sitesBar = document.createElement("div");
    sitesBar.className = "dbemby-agg-sites";

    const toolbar = document.createElement("div");
    toolbar.className = "dbemby-agg-toolbar";
    const sortGroup = document.createElement("div");
    sortGroup.className = "dbemby-agg-controls";
    const filterGroup = document.createElement("div");
    filterGroup.className = "dbemby-agg-controls";
    const keywordInput = document.createElement("input");
    keywordInput.type = "search";
    keywordInput.className = "dbemby-input dbemby-agg-search";
    keywordInput.placeholder = "按标题过滤…";
    toolbar.append(sortGroup, filterGroup, keywordInput);

    const listEl = document.createElement("div");
    listEl.className = "dbemby-agg-list";

    body.append(sitesBar, toolbar, listEl);
    panel.append(head, body);
    mountAnchor.insertAdjacentElement(insertPos, panel);

    const state = {
      code,
      panel,
      body,
      statEl,
      searchBtn,
      retryFailedBtn,
      toggleBtn,
      sitesBar,
      listEl,
      collapsed: false,
      loading: false,
      searched: false,
      remoteItems: [],
      siteMap: new Map(),
      sortBy: "size", // size | sources | date
      tagFilter: "all", // all | ext | sub | uncensored | hd
      siteFilter: "",
      keyword: "",
      lastElapsedMs: 0,
      lastCached: false,
      error: "",
    };
    aggPanelState = state;

    const sortButtons = [];
    for (const [val, label] of [["size", "按体积"], ["sources", "多站交叉"], ["date", "最新"]]) {
      const btn = document.createElement("button");
      btn.type = "button";
      btn.className = `dbemby-agg-chip${val === state.sortBy ? " is-active" : ""}`;
      btn.textContent = label;
      btn.addEventListener("click", () => {
        state.sortBy = val;
        for (const b of sortButtons) b.btn.classList.toggle("is-active", b.val === val);
        renderAggList();
      });
      sortButtons.push({ val, btn });
      sortGroup.append(btn);
    }

    const filterButtons = [];
    for (const [val, label] of [
      ["all", "全部"],
      ["ext", "仅站外新资源"],
      ["sub", "字幕"],
      ["uncensored", "无码"],
      ["hd", "高清"],
    ]) {
      const btn = document.createElement("button");
      btn.type = "button";
      btn.className = `dbemby-agg-chip${val === state.tagFilter ? " is-active" : ""}`;
      btn.textContent = label;
      btn.addEventListener("click", () => {
        state.tagFilter = val;
        for (const b of filterButtons) b.btn.classList.toggle("is-active", b.val === val);
        renderAggList();
      });
      filterButtons.push({ val, btn });
      filterGroup.append(btn);
    }

    let aggKeywordTimer = null;
    keywordInput.addEventListener("input", () => {
      clearTimeout(aggKeywordTimer);
      aggKeywordTimer = setTimeout(() => {
        state.keyword = keywordInput.value.trim().toLowerCase();
        renderAggList();
      }, 150);
    });

    const setCollapsed = (next) => {
      state.collapsed = Boolean(next);
      panel.classList.toggle("is-collapsed", state.collapsed);
      body.hidden = state.collapsed;
      toggleBtn.textContent = state.collapsed ? "展开" : "收起";
    };
    setCollapsed(false);

    toggleBtn.addEventListener("click", () => setCollapsed(!state.collapsed));

    let cachedNativeMags = null;
    let cachedMergedMags = null;
    let cachedRemoteRef = null;
    const getNativeMagnets = () => {
      if (!cachedNativeMags) cachedNativeMags = getMagnets();
      return cachedNativeMags;
    };
    const getMerged = () => {
      if (cachedMergedMags && cachedRemoteRef === state.remoteItems) return cachedMergedMags;
      cachedRemoteRef = state.remoteItems;
      cachedMergedMags = mergeAggregatedMagnets(getNativeMagnets(), state.remoteItems);
      return cachedMergedMags;
    };

    const renderSitesBar = (merged) => {
      sitesBar.innerHTML = "";
      const nativeCount = getNativeMagnets().length;
      const failedKeys = [];
      for (const def of AGG_SITE_DEFS) {
        const btn = document.createElement("button");
        btn.type = "button";
        let stClass = "";
        let countText = "";
        let titleText = def.label;
        if (def.key === "javdb") {
          stClass = nativeCount > 0 ? "is-ok" : "";
          countText = String(nativeCount);
          titleText = `JavDB 原生：${nativeCount} 条`;
        } else if (state.loading && !state.siteMap.has(def.key)) {
          stClass = "is-loading";
          countText = "…";
          titleText = `${def.label}：查询中`;
        } else {
          const st = state.siteMap.get(def.key);
          if (!st) {
            countText = "-";
            titleText = `${def.label}：未查询`;
          } else if (st.state === "ok") {
            stClass = "is-ok";
            countText = String(st.uniqueCount || 0);
            titleText = `${def.label}：${st.uniqueCount || 0} 条 (${st.ms || 0}ms${st.cached ? " 缓存" : ""})`;
          } else if (st.state === "partial") {
            stClass = "is-partial";
            countText = String(st.uniqueCount || 0);
            titleText = `${def.label}：部分命中 ${st.uniqueCount || 0} 条${st.error ? `（${st.error}）` : ""}`;
          } else if (st.state === "empty") {
            countText = "0";
            titleText = `${def.label}：无结果 (${st.ms || 0}ms)`;
          } else {
            stClass = "is-error";
            countText = "!";
            titleText = `${def.label}：${st.error || st.state}`;
            failedKeys.push(def.key);
          }
        }
        btn.className = `dbemby-agg-site-pill ${stClass}${state.siteFilter === def.key ? " is-active" : ""}`;
        btn.title = `${titleText} · 点击按此站点筛选`;
        const dot = document.createElement("span");
        dot.className = "dbemby-agg-site-dot";
        const lbl = document.createElement("span");
        lbl.textContent = def.label;
        const cnt = document.createElement("span");
        cnt.className = "dbemby-agg-site-cnt";
        cnt.textContent = countText;
        btn.append(dot, lbl, cnt);
        btn.addEventListener("click", () => {
          state.siteFilter = state.siteFilter === def.key ? "" : def.key;
          renderSitesBar(merged);
          renderAggList();
        });
        sitesBar.append(btn);
      }
      retryFailedBtn.hidden = state.loading || failedKeys.length === 0;
      retryFailedBtn.dataset.failed = failedKeys.join(",");
    };

    const renderAggList = () => {
      const merged = getMerged();
      const nativeCount = getNativeMagnets().length;
      const extNewCount = merged.filter((it) => !it.hasNative).length;
      if (state.loading) {
        statEl.textContent = "正在并发检索 4 个稳定磁力站点…";
      } else if (state.error && !state.remoteItems.length) {
        statEl.textContent = `检索失败：${state.error}`;
      } else if (state.searched) {
        statEl.textContent = `去重共 ${merged.length} 条 · 站外新增 ${extNewCount} 条${state.lastElapsedMs ? ` · ${state.lastElapsedMs}ms` : ""}${state.lastCached ? " (缓存)" : ""}`;
      } else {
        statEl.textContent = `原生 ${nativeCount} 条 · 点击聚合检索 Sukebei / U3C3 / U9A9 / ØMagnet`;
      }

      renderSitesBar(merged);

      let rows = merged.slice();
      if (state.siteFilter) {
        rows = rows.filter((it) => it.sourceKeys.includes(state.siteFilter));
      }
      if (state.tagFilter === "ext") {
        rows = rows.filter((it) => !it.hasNative);
      } else if (state.tagFilter === "sub") {
        rows = rows.filter((it) => it.tags.includes("字幕"));
      } else if (state.tagFilter === "uncensored") {
        rows = rows.filter((it) => it.tags.includes("无码"));
      } else if (state.tagFilter === "hd") {
        rows = rows.filter((it) => it.tags.includes("高清"));
      }
      if (state.keyword) {
        rows = rows.filter((it) => it.title.toLowerCase().includes(state.keyword));
      }

      rows.sort((a, b) => {
        if (state.sortBy === "sources") {
          if (b.sourceCount !== a.sourceCount) return b.sourceCount - a.sourceCount;
          if (b.sizeBytes !== a.sizeBytes) return b.sizeBytes - a.sizeBytes;
          return b.dateMs - a.dateMs;
        }
        if (state.sortBy === "date") {
          if (b.dateMs !== a.dateMs) return b.dateMs - a.dateMs;
          return b.sizeBytes - a.sizeBytes;
        }
        if (b.sizeBytes !== a.sizeBytes) return b.sizeBytes - a.sizeBytes;
        if (b.sourceCount !== a.sourceCount) return b.sourceCount - a.sourceCount;
        return b.dateMs - a.dateMs;
      });

      listEl.innerHTML = "";
      if (state.loading && !rows.length) {
        const loading = document.createElement("div");
        loading.className = "dbemby-loading";
        loading.innerHTML = '<span class="dbemby-spinner"></span><span>正在从 4 个稳定磁力站点并发检索并去重…</span>';
        listEl.append(loading);
        return;
      }
      if (state.error && !rows.length) {
        const errBox = document.createElement("div");
        errBox.className = "dbemby-error-box";
        errBox.textContent = state.error;
        listEl.append(errBox);
        return;
      }
      if (!rows.length) {
        const empty = document.createElement("div");
        empty.className = "dbemby-agg-empty";
        empty.textContent = state.searched ? "当前筛选条件下没有匹配的磁力资源。" : "点击右上角「聚合搜索」开始检索。";
        listEl.append(empty);
        return;
      }

      const frag = document.createDocumentFragment();
      const playerName = getPlayerLabelFor(code);
      const lockedBest = detailPrewarmedBest && codesEquivalent(detailPrewarmedBest.code, code) && detailPrewarmedBest.url
        ? detailPrewarmedBest
        : null;
      for (const item of rows) {
        const card = document.createElement("div");
        card.className = "dbemby-agg-item";

        const main = document.createElement("div");
        main.className = "dbemby-agg-main";

        const titleEl = document.createElement("div");
        titleEl.className = "dbemby-agg-item-title";
        titleEl.textContent = item.title;
        titleEl.title = item.title;

        const meta = document.createElement("div");
        meta.className = "dbemby-agg-item-meta";
        const isLockedBest = Boolean(
          lockedBest
          && ((lockedBest.hash && item.hash && lockedBest.hash === item.hash) || lockedBest.url === item.maglink),
        );
        if (isLockedBest) {
          const bestEl = document.createElement("span");
          bestEl.className = "dbemby-badge is-best-pick";
          bestEl.textContent = "★ 优选";
          bestEl.title = `预热已锁定最优磁力${lockedBest.matchSummary ? `（${lockedBest.matchSummary}）` : ""} · 点击顶部 115/Emby/正片 立即推送`;
          meta.append(bestEl);
        }
        for (const src of item.sources) {
          const safeSrc = src.src && isSafeHttpOrRelativeUrl(src.src, { allowRelative: false }) ? src.src : "";
          const el = safeSrc ? document.createElement("a") : document.createElement("span");
          el.className = `dbemby-agg-src${src.key === "javdb" ? " is-native" : ""}`;
          el.textContent = src.label || src.key;
          if (safeSrc) {
            el.href = safeSrc;
            el.target = "_blank";
            el.rel = "noopener noreferrer";
          }
          meta.append(el);
        }
        for (const tag of item.tags) {
          const b = document.createElement("span");
          b.className = `dbemby-badge${tag === "ED2K" ? " dbemby-badge-mono is-ed2k" : ""}`;
          b.textContent = tag;
          meta.append(b);
        }
        const filesStr = item.files && !/文件/.test(item.size || "") ? `${item.files}文件` : "";
        const infoParts = [item.size, filesStr, item.date].filter(Boolean);
        if (infoParts.length) {
          const infoEl = document.createElement("span");
          infoEl.className = "dbemby-magnet-meta-text";
          infoEl.textContent = infoParts.join(" · ");
          meta.append(infoEl);
        }
        main.append(titleEl, meta);

        const actions = document.createElement("div");
        actions.className = "dbemby-agg-actions";

        const pushPlayBtn = document.createElement("button");
        pushPlayBtn.type = "button";
        pushPlayBtn.className = "dbemby-mag-act is-primary";
        pushPlayBtn.title = `直推至 115 并自动唤起 ${playerName}`;
        pushPlayBtn.innerHTML = `${UI_ICONS.playDirect}<span>推播</span>`;
        pushPlayBtn.addEventListener("click", (e) => {
          e.preventDefault();
          e.stopPropagation();
          enqueuePushJob({
            code,
            magnet: item.maglink,
            autoPlay: true,
            context: { code },
            initialNote: `直推并播：${item.title || code}`,
          });
        });

        const pushOnlyBtn = document.createElement("button");
        pushOnlyBtn.type = "button";
        pushOnlyBtn.className = "dbemby-mag-act";
        pushOnlyBtn.title = "仅推送到 115 归档入库";
        pushOnlyBtn.innerHTML = `${UI_ICONS.cloudPush}<span>115</span>`;
        pushOnlyBtn.addEventListener("click", (e) => {
          e.preventDefault();
          e.stopPropagation();
          enqueuePushJob({
            code,
            magnet: item.maglink,
            autoPlay: false,
            context: { code },
            initialNote: `直推归档：${item.title || code}`,
          });
        });

        const copyBtn = document.createElement("button");
        copyBtn.type = "button";
        copyBtn.className = "dbemby-mag-act is-ghost is-icon-only";
        copyBtn.title = "复制磁力链接";
        copyBtn.setAttribute("aria-label", "复制磁力链接");
        copyBtn.innerHTML = UI_ICONS.copy;
        let cpTimer = null;
        copyBtn.addEventListener("click", (e) => {
          e.preventDefault();
          e.stopPropagation();
          copyTextToClipboard(item.maglink, "已复制链接");
          copyBtn.classList.add("is-copied");
          copyBtn.innerHTML = UI_ICONS.check;
          clearTimeout(cpTimer);
          cpTimer = setTimeout(() => {
            if (!copyBtn.isConnected) return;
            copyBtn.classList.remove("is-copied");
            copyBtn.innerHTML = UI_ICONS.copy;
          }, 1500);
        });

        actions.append(pushPlayBtn, pushOnlyBtn);
        if (serverRuntimeMeta.embyEnabled) {
          const embyBtn = document.createElement("button");
          embyBtn.type = "button";
          embyBtn.className = "dbemby-mag-act is-emby";
          const embyAuto = effectiveEmbyAutoPlay();
          embyBtn.title = embyAuto
            ? `直推至 115，落地即用 ${playerName} 自动起播 + 并发入库 Emby`
            : "直推至 115 并并发入库 Emby（可在设置中开启自动起播）";
          embyBtn.innerHTML = `${UI_ICONS.emby}<span>Emby</span>`;
          embyBtn.addEventListener("click", (e) => {
            e.preventDefault();
            e.stopPropagation();
            const auto = effectiveEmbyAutoPlay();
            enqueuePushJob({
              code,
              magnet: item.maglink,
              autoPlay: auto,
              embySync: true,
              hints: getMovieId() ? extractDetailPageHints() : null,
              context: { code },
              initialNote: auto
                ? `直推 115 并播 + 并发入库 Emby：${item.title || code}`
                : `直推 115 + 并发入库 Emby：${item.title || code}`,
            });
          });
          actions.append(embyBtn);
        }
        actions.append(copyBtn);
        card.append(main, actions);
        frag.append(card);
      }
      listEl.append(frag);
    };

    const runSearch = async ({ refresh = false, engines = [] } = {}) => {
      if (state.loading) return state.searchPromise;
      const cfg = getConfig();
      if (!cfg.serverUrl) {
        showToast("请先配置 dbemby-115 服务地址", "error");
        openSettingsModal();
        return null;
      }
      state.loading = true;
      state.error = "";
      toggleBtn.hidden = false;
      setCollapsed(false);
      searchBtn.disabled = true;
      retryFailedBtn.disabled = true;
      searchBtn.innerHTML = `${UI_ICONS.search}<span>检索中…</span>`;
      if (!engines.length) state.siteMap.clear();
      else {
        for (const ek of engines) state.siteMap.delete(ek);
      }
      renderAggList();

      const p = (async () => {
        try {
          const res = await searchAggregatedMagnets(code, { refresh, engines });
          if (aggPanelState !== state || !panel.isConnected) return;
          const incomingSites = Array.isArray(res?.sites) ? res.sites : [];
          for (const st of incomingSites) {
            if (st && st.key) state.siteMap.set(st.key, st);
          }
          const incomingItems = Array.isArray(res?.items) ? res.items : [];
          if (engines.length && state.remoteItems.length) {
            // Merge retried engines' results with existing remote items
            const byHash = new Map();
            for (const prev of state.remoteItems) byHash.set(prev.hash || prev.maglink, prev);
            for (const next of incomingItems) {
              const k = next.hash || next.maglink;
              if (!byHash.has(k)) {
                byHash.set(k, next);
              } else {
                const cur = byHash.get(k);
                const existingKeys = new Set(cur.sourceKeys || []);
                for (const s of next.sources || []) {
                  if (!existingKeys.has(s.key)) {
                    existingKeys.add(s.key);
                    cur.sources = [...(cur.sources || []), s];
                    cur.sourceKeys = [...existingKeys];
                    cur.sourceCount = cur.sources.length;
                  }
                }
              }
            }
            state.remoteItems = [...byHash.values()];
          } else {
            state.remoteItems = incomingItems;
          }
          state.searched = true;
          state.lastElapsedMs = Number(res?.elapsedMs || 0);
          state.lastCached = Boolean(res?.cached);
        } catch (err) {
          if (aggPanelState !== state || !panel.isConnected) return;
          state.error = err.message || String(err);
        } finally {
          if (aggPanelState === state && panel.isConnected) {
            state.loading = false;
            state.searchPromise = null;
            searchBtn.disabled = false;
            retryFailedBtn.disabled = false;
            searchBtn.innerHTML = `${UI_ICONS.refresh}<span>刷新聚合</span>`;
            refreshDetailPrewarmBestMagnet(code, getMerged(), state.searched ? "merged" : "native");
            renderAggList();
          }
        }
      })();
      state.searchPromise = p;
      return p;
    };

    state.runSearch = runSearch;
    state.getMerged = getMerged;
    state.renderAggList = renderAggList;

    searchBtn.addEventListener("click", () => {
      runSearch({ refresh: state.searched });
    });
    retryFailedBtn.addEventListener("click", () => {
      const failed = String(retryFailedBtn.dataset.failed || "").split(",").map((s) => s.trim()).filter(Boolean);
      if (!failed.length) return;
      runSearch({ refresh: true, engines: failed });
    });

    refreshDetailPrewarmBestMagnet(code, getMerged(), "native");
    renderAggList();
    if (effectiveMagnetAutoSearch() && getConfig().serverUrl) {
      runSearch({ refresh: false });
    }
  }

  // ---------------------------------------------------------------------------
  // Title Translation (Google Free & OpenAI Compatible, Auto / Click / Off)
  // ---------------------------------------------------------------------------
  const translationMemCache = new Map();
  const pendingCardTranslations = new Map(); // sourceText -> Set<{ card, code }>
  let batchTranslateTimer = null;
  let cardTranslateObserver = null;

  function transCacheKey(text) {
    return `${serverRuntimeMeta.translateProvider || "google"}|${serverRuntimeMeta.translateTargetLang || "zh-CN"}|${String(text || "").trim()}`;
  }

  function getDetailTitleElement() {
    return document.querySelector("h2.title.is-4, .video-detail h2.title, h2.title");
  }

  function extractDetailRawTitle(titleEl, code) {
    if (!titleEl) return "";
    const cur = titleEl.querySelector(".current-title");
    if (cur && cur.textContent && cur.textContent.trim()) {
      return extractTranslatableTitle(cur.textContent, code);
    }
    const clone = titleEl.cloneNode(true);
    clone.querySelectorAll("button, a, .dbemby-trans-btn, .origin-title").forEach((n) => n.remove());
    return extractTranslatableTitle(clone.textContent || "", code);
  }

  function getOrCreateDetailTransUi(titleEl) {
    let btn = titleEl.querySelector(".dbemby-trans-btn");
    if (!btn) {
      btn = document.createElement("button");
      btn.type = "button";
      btn.className = "dbemby-trans-btn";
      btn.innerHTML = `${UI_ICONS.translate}<span>译</span>`;
      titleEl.append(btn);
    }
    let box = titleEl.nextElementSibling;
    if (!box || !box.classList.contains("dbemby-title-trans")) {
      box = document.createElement("div");
      box.className = "dbemby-title-trans";
      box.hidden = true;
      const mainRow = document.createElement("div");
      mainRow.className = "dbemby-title-trans-main";
      const textEl = document.createElement("div");
      textEl.className = "dbemby-title-trans-text";
      const metaEl = document.createElement("div");
      metaEl.className = "dbemby-title-trans-meta";
      const badgeEl = document.createElement("span");
      badgeEl.className = "dbemby-badge dbemby-badge-mono is-subtle";
      const reTransBtn = document.createElement("button");
      reTransBtn.type = "button";
      reTransBtn.className = "dbemby-mag-act is-ghost";
      reTransBtn.title = "强制重新翻译（跳过缓存）";
      reTransBtn.innerHTML = UI_ICONS.refresh;
      metaEl.append(badgeEl, reTransBtn);
      mainRow.append(textEl, metaEl);
      const wordsEl = document.createElement("div");
      wordsEl.className = "dbemby-word-glosses";
      wordsEl.hidden = true;
      box.append(mainRow, wordsEl);
      titleEl.insertAdjacentElement("afterend", box);
    }
    return {
      btn,
      box,
      textEl: box.querySelector(".dbemby-title-trans-text"),
      badgeEl: box.querySelector(".dbemby-badge"),
      reTransBtn: box.querySelector(".dbemby-mag-act"),
      wordsEl: box.querySelector(".dbemby-word-glosses"),
    };
  }

  function renderDetailWordGlosses(wordsEl, words, pickedWord = null) {
    if (!wordsEl) return;
    const list = [];
    const seen = new Set();
    if (pickedWord && pickedWord.word && pickedWord.zh) {
      seen.add(pickedWord.word);
      list.push({ ...pickedWord, picked: true });
    }
    for (const w of Array.isArray(words) ? words : []) {
      if (!w || !w.word || !w.zh || seen.has(w.word)) continue;
      seen.add(w.word);
      list.push(w);
    }
    wordsEl.innerHTML = "";
    if (!list.length) {
      wordsEl.hidden = true;
      return;
    }
    for (const item of list) {
      const chip = document.createElement("span");
      chip.className = `dbemby-word-chip${item.picked ? " is-picked" : ""}`;
      chip.title = item.source === "glossary" ? "常用词库释义" : item.source === "openai" ? "OpenAI 词汇释义" : "划词 / Google 释义";
      const jp = document.createElement("span");
      jp.className = "dbemby-word-jp";
      jp.textContent = item.word;
      const sep = document.createElement("span");
      sep.className = "dbemby-word-sep";
      sep.textContent = "→";
      const zh = document.createElement("span");
      zh.className = "dbemby-word-zh";
      zh.textContent = item.zh;
      chip.append(jp, sep, zh);
      wordsEl.append(chip);
    }
    wordsEl.hidden = false;
  }

  async function translateDetailTitle(titleEl, sourceText, { force = false } = {}) {
    if (!titleEl || !sourceText) return;
    const { btn, box, textEl, badgeEl, wordsEl } = getOrCreateDetailTransUi(titleEl);
    const key = transCacheKey(sourceText);
    if (!force && translationMemCache.has(key)) {
      const hit = translationMemCache.get(key);
      if (Array.isArray(hit.words)) {
        box.classList.remove("is-error");
        textEl.textContent = hit.translated;
        badgeEl.textContent = hit.provider === "openai" ? "OpenAI" : "Google";
        renderDetailWordGlosses(wordsEl, hit.words);
        box.hidden = false;
        btn.classList.add("is-active");
        titleEl.dataset.dbembyTransState = "shown";
        return;
      }
    }
    if (btn.disabled) return;
    btn.disabled = true;
    btn.innerHTML = `${UI_ICONS.translate}<span>翻译中</span>`;
    try {
      const res = await requestTranslateSingle(sourceText, { force, withWords: true });
      const translated = String(res?.translated || "").trim();
      const provider = String(res?.provider || serverRuntimeMeta.translateProvider || "google");
      const words = Array.isArray(res?.words) ? res.words : [];
      if (!translated) throw new Error("返回了空译文");
      translationMemCache.set(key, { translated, provider, words });
      if (!titleEl.isConnected) return;
      box.classList.remove("is-error");
      textEl.textContent = translated;
      badgeEl.textContent = provider === "openai" ? "OpenAI" : "Google";
      renderDetailWordGlosses(wordsEl, words);
      box.hidden = false;
      btn.classList.add("is-active");
      titleEl.dataset.dbembyTransState = "shown";
    } catch (err) {
      if (!titleEl.isConnected) return;
      box.classList.add("is-error");
      textEl.textContent = `标题翻译失败：${err.message || err}`;
      badgeEl.textContent = "失败";
      if (wordsEl) wordsEl.hidden = true;
      box.hidden = false;
      btn.classList.remove("is-active");
      titleEl.dataset.dbembyTransState = "error";
    } finally {
      if (btn.isConnected) {
        btn.disabled = false;
        btn.innerHTML = `${UI_ICONS.translate}<span>译</span>`;
      }
    }
  }

  async function lookupSelectedDetailWord(titleEl, word) {
    if (effectiveTranslateMode() === "off") return;
    const clean = String(word || "").trim();
    if (!clean || clean.length > 16 || !/[\p{L}\u3040-\u30ff\u3400-\u9fff]/u.test(clean)) return;
    if (!getConfig().serverUrl) return;
    const ui = getOrCreateDetailTransUi(titleEl);
    try {
      const res = await requestTranslateSingle(clean, { force: false, withWords: false });
      const zh = String(res?.translated || "").trim();
      if (!zh || !titleEl.isConnected || effectiveTranslateMode() === "off") return;
      const src = titleEl.dataset.dbembyTransSource || "";
      const cached = translationMemCache.get(transCacheKey(src));
      const baseWords = cached && Array.isArray(cached.words) ? cached.words : [];
      if (cached) {
        const merged = [{ word: clean, zh, source: res?.provider || "google" }, ...baseWords.filter((w) => w.word !== clean)];
        cached.words = merged;
      }
      renderDetailWordGlosses(ui.wordsEl, baseWords, { word: clean, zh, source: res?.provider || "google" });
      if (ui.box.hidden) {
        if (!ui.textEl.textContent) {
          ui.textEl.textContent = `${clean}：${zh}`;
          titleEl.dataset.dbembyTransState = "word";
        }
        if (!ui.badgeEl.textContent) ui.badgeEl.textContent = res?.provider === "glossary" ? "词库" : (res?.provider === "openai" ? "OpenAI" : "Google");
        ui.box.hidden = false;
      }
      showToast(`${clean} → ${zh}`);
    } catch (_) {
      // ignore selection lookup failure
    }
  }

  function syncDetailTitleTranslation(configChanged = false) {
    const titleEl = getDetailTitleElement();
    if (!titleEl) return;
    const mode = effectiveTranslateMode();
    const existingBtn = titleEl.querySelector(".dbemby-trans-btn");
    const existingBox = titleEl.nextElementSibling && titleEl.nextElementSibling.classList.contains("dbemby-title-trans")
      ? titleEl.nextElementSibling
      : null;
    if (mode === "off") {
      if (existingBtn) existingBtn.remove();
      if (existingBox) existingBox.remove();
      delete titleEl.dataset.dbembyTransSource;
      delete titleEl.dataset.dbembyTransState;
      delete titleEl.dataset.dbembyTransBound;
      return;
    }
    const code = getPageCode();
    const sourceText = titleEl.dataset.dbembyTransSource || extractDetailRawTitle(titleEl, code);
    if (!sourceText) return;
    titleEl.dataset.dbembyTransSource = sourceText;
    injectStyles();
    const ui = getOrCreateDetailTransUi(titleEl);
    const providerLabel = serverRuntimeMeta.translateProvider === "openai" ? "OpenAI" : "Google";
    ui.btn.title = `使用 ${providerLabel} 翻译标题 / 切换显示`;

    if (titleEl.dataset.dbembyTransBound !== "1") {
      titleEl.dataset.dbembyTransBound = "1";
      ui.btn.addEventListener("click", (e) => {
        e.preventDefault();
        e.stopPropagation();
        const curSrc = titleEl.dataset.dbembyTransSource || sourceText;
        // Only toggle hide when full title translation is already shown (not word-only preview!)
        if (!ui.box.hidden && !ui.box.classList.contains("is-error") && titleEl.dataset.dbembyTransState !== "word") {
          ui.box.hidden = true;
          ui.btn.classList.remove("is-active");
          titleEl.dataset.dbembyTransState = "hidden";
          return;
        }
        translateDetailTitle(titleEl, curSrc, { force: false });
      });
      ui.reTransBtn.addEventListener("click", (e) => {
        e.preventDefault();
        e.stopPropagation();
        const curSrc = titleEl.dataset.dbembyTransSource || sourceText;
        translateDetailTitle(titleEl, curSrc, { force: true });
      });
    }
    // Bind mouseup listener at most ONCE per titleEl so toggling translation off/on never stacks duplicate listeners.
    if (titleEl.dataset.dbembyMouseupBound !== "1") {
      titleEl.dataset.dbembyMouseupBound = "1";
      let lastPicked = "";
      titleEl.addEventListener("mouseup", () => {
        if (effectiveTranslateMode() === "off") return;
        const sel = typeof window.getSelection === "function" ? String(window.getSelection() || "").trim() : "";
        if (!sel || sel === lastPicked || sel.length > 16) return;
        lastPicked = sel;
        setTimeout(() => { lastPicked = ""; }, 1200);
        lookupSelectedDetailWord(titleEl, sel);
      });
    }

    if (mode === "auto" && getConfig().serverUrl) {
      if (configChanged || !titleEl.dataset.dbembyTransState) {
        translateDetailTitle(titleEl, sourceText, { force: false });
      }
    }
  }

  function prepareCardTitleNodes(card, code) {
    const titleEl = card.querySelector(".video-title");
    if (!titleEl) return null;
    if (titleEl.dataset.dbembyOrigTitle) {
      return {
        titleEl,
        sourceText: titleEl.dataset.dbembyOrigTitle,
        origSpan: titleEl.querySelector(".dbemby-orig-title-span"),
        transSpan: titleEl.querySelector(".dbemby-card-trans-span"),
      };
    }
    const textNodes = [];
    for (const node of [...titleEl.childNodes]) {
      if (node.nodeType === 3 && node.textContent && node.textContent.trim()) {
        textNodes.push(node);
      }
    }
    const raw = textNodes.map((n) => n.textContent).join(" ").trim();
    const cleaned = extractTranslatableTitle(raw, code);
    if (!cleaned) return null;

    const origSpan = document.createElement("span");
    origSpan.className = "dbemby-orig-title-span";
    origSpan.textContent = ` ${raw}`;
    const transSpan = document.createElement("span");
    transSpan.className = "dbemby-card-trans-span";
    transSpan.hidden = true;
    for (const n of textNodes) n.remove();
    titleEl.append(origSpan, transSpan);
    titleEl.dataset.dbembyOrigTitle = cleaned;
    if (!titleEl.getAttribute("title")) {
      titleEl.setAttribute("title", raw);
    }
    return { titleEl, sourceText: cleaned, origSpan, transSpan };
  }

  function applyCardTranslation(card, translated, provider = "") {
    const titleEl = card && card.querySelector(".video-title");
    if (!titleEl) return;
    const origSpan = titleEl.querySelector(".dbemby-orig-title-span");
    const transSpan = titleEl.querySelector(".dbemby-card-trans-span");
    if (!origSpan || !transSpan) return;
    transSpan.textContent = ` ${translated}`;
    transSpan.hidden = false;
    origSpan.hidden = true;
    titleEl.dataset.dbembyTranslated = translated;
    titleEl.dataset.dbembyTranslatedProvider = provider || serverRuntimeMeta.translateProvider || "google";
    titleEl.dataset.dbembyShowingTrans = "1";
    const origRaw = titleEl.dataset.dbembyOrigTitle || "";
    const provTag = provider === "openai" ? "OpenAI" : "Google";
    titleEl.title = `${translated}\n原文：${origRaw}（${provTag}）`;
    const btn = card.querySelector(".dbemby-card-btn-trans");
    if (btn) {
      btn.classList.add("is-translated");
      btn.title = `当前已译（${provTag}）· 点击切回原文`;
    }
  }

  function restoreCardOriginalTitle(card) {
    const titleEl = card && card.querySelector(".video-title");
    if (!titleEl) return;
    const origSpan = titleEl.querySelector(".dbemby-orig-title-span");
    const transSpan = titleEl.querySelector(".dbemby-card-trans-span");
    if (origSpan) origSpan.hidden = false;
    if (transSpan) transSpan.hidden = true;
    titleEl.dataset.dbembyShowingTrans = "0";
    if (titleEl.dataset.dbembyOrigTitle) titleEl.title = titleEl.dataset.dbembyOrigTitle;
    const btn = card.querySelector(".dbemby-card-btn-trans");
    if (btn) {
      btn.classList.remove("is-translated");
      btn.title = "点击翻译此作品标题";
    }
  }

  async function toggleCardTitleTranslation(card, code, btn = null) {
    if (btn && btn.dataset.busy === "1") return;
    const nodes = prepareCardTitleNodes(card, code);
    if (!nodes) {
      showToast("此卡片没有可翻译的标题文本");
      return;
    }
    const { titleEl, sourceText } = nodes;
    if (titleEl.dataset.dbembyShowingTrans === "1") {
      restoreCardOriginalTitle(card);
      return;
    }
    const key = transCacheKey(sourceText);
    if (translationMemCache.has(key)) {
      const hit = translationMemCache.get(key);
      applyCardTranslation(card, hit.translated, hit.provider);
      return;
    }
    const activeProv = serverRuntimeMeta.translateProvider || "google";
    if (titleEl.dataset.dbembyTranslated && titleEl.dataset.dbembyTranslatedProvider === activeProv) {
      applyCardTranslation(card, titleEl.dataset.dbembyTranslated, activeProv);
      return;
    }
    if (btn) {
      btn.dataset.busy = "1";
      btn.classList.add("is-busy");
    }
    try {
      const res = await requestTranslateSingle(sourceText, { force: false });
      const translated = String(res?.translated || "").trim();
      const provider = String(res?.provider || serverRuntimeMeta.translateProvider || "google");
      if (!translated) throw new Error("译文为空");
      translationMemCache.set(key, { translated, provider });
      if (translationMemCache.size > 1000) {
        translationMemCache.delete(translationMemCache.keys().next().value);
      }
      if (card.isConnected) applyCardTranslation(card, translated, provider);
    } catch (err) {
      showToast(`翻译失败：${err.message || err}`, "error");
    } finally {
      if (btn && btn.isConnected) {
        delete btn.dataset.busy;
        btn.classList.remove("is-busy");
      }
    }
  }

  function flushPendingCardTranslations() {
    batchTranslateTimer = null;
    if (effectiveTranslateMode() !== "auto" || !getConfig().serverUrl) {
      pendingCardTranslations.clear();
      return;
    }
    const entries = [...pendingCardTranslations.entries()];
    pendingCardTranslations.clear();
    if (!entries.length) return;

    // Process in chunks of 20 titles per batch request
    const CHUNK = 20;
    for (let i = 0; i < entries.length; i += CHUNK) {
      const slice = entries.slice(i, i + CHUNK);
      const texts = slice.map(([src]) => src);
      requestTranslateBatch(texts).then((res) => {
        if (effectiveTranslateMode() !== "auto") return;
        const rawItems = res && res.items;
        const isMap = rawItems && typeof rawItems === "object" && !Array.isArray(rawItems);
        const fallbackProv = String(res?.provider || serverRuntimeMeta.translateProvider || "google");
        for (let idx = 0; idx < slice.length; idx += 1) {
          const [src, cards] = slice[idx];
          let translated = "";
          let prov = fallbackProv;
          if (isMap) {
            translated = String(rawItems[src] || "").trim();
          } else if (Array.isArray(rawItems) && rawItems[idx] && !rawItems[idx].error) {
            translated = String(rawItems[idx].translated || "").trim();
            if (rawItems[idx].provider) prov = String(rawItems[idx].provider);
          }
          if (!translated) continue;
          translationMemCache.set(transCacheKey(src), { translated, provider: prov });
          for (const card of cards) {
            if (card && card.isConnected && card.querySelector(".video-title")?.dataset.dbembyShowingTrans !== "0") {
              applyCardTranslation(card, translated, prov);
            }
          }
        }
      }).catch(() => {
        // fail silently on background batch auto-translate
      });
    }
  }

  function enqueueAutoTranslateCard(card, code) {
    const nodes = prepareCardTitleNodes(card, code);
    if (!nodes) return;
    const { titleEl, sourceText } = nodes;
    if (titleEl.dataset.dbembyShowingTrans === "1" || titleEl.dataset.dbembyShowingTrans === "0") return;
    const key = transCacheKey(sourceText);
    if (translationMemCache.has(key)) {
      const hit = translationMemCache.get(key);
      applyCardTranslation(card, hit.translated, hit.provider);
      return;
    }
    if (!pendingCardTranslations.has(sourceText)) {
      pendingCardTranslations.set(sourceText, new Set());
    }
    pendingCardTranslations.get(sourceText).add(card);
    if (!batchTranslateTimer) {
      batchTranslateTimer = setTimeout(flushPendingCardTranslations, 130);
    }
  }

  function ensureCardTranslateObserver() {
    if (cardTranslateObserver || typeof IntersectionObserver !== "function") return cardTranslateObserver;
    cardTranslateObserver = new IntersectionObserver((entries) => {
      if (effectiveTranslateMode() !== "auto") return;
      for (const entry of entries) {
        if (!entry.isIntersecting) continue;
        const card = entry.target;
        cardTranslateObserver.unobserve(card);
        const code = card.dataset.dbembyTransCode || "";
        enqueueAutoTranslateCard(card, code);
      }
    }, { rootMargin: "360px 0px" });
    return cardTranslateObserver;
  }

  function syncCardTitleTranslations(configChanged = false) {
    if (getMovieId()) return;
    const mode = effectiveTranslateMode();
    const cards = document.querySelectorAll(".movie-list .item, .movies .item, .grid .item");
    for (const card of cards) {
      if (card.closest(".dbemby-overlay")) continue;
      const transBtn = card.querySelector(".dbemby-card-btn-trans");
      if (mode === "off") {
        if (transBtn) transBtn.hidden = true;
        restoreCardOriginalTitle(card);
        if (cardTranslateObserver) cardTranslateObserver.unobserve(card);
        delete card.dataset.dbembyAutoQueued;
        continue;
      }
      if (transBtn) transBtn.hidden = false;
      const info = getCardContext(card);
      if (!info) continue;
      card.dataset.dbembyTransCode = info.code;
      if (mode === "auto" && getConfig().serverUrl) {
        if (configChanged) {
          const titleEl = card.querySelector(".video-title");
          if (titleEl && titleEl.dataset.dbembyShowingTrans === "0") {
            delete titleEl.dataset.dbembyShowingTrans;
          }
          delete card.dataset.dbembyAutoQueued;
        }
        if (card.dataset.dbembyAutoQueued === "1") continue;
        card.dataset.dbembyAutoQueued = "1";
        const obs = ensureCardTranslateObserver();
        if (obs) obs.observe(card);
        else enqueueAutoTranslateCard(card, info.code);
      } else if (configChanged && mode === "click") {
        delete card.dataset.dbembyAutoQueued;
      }
    }
  }

  function syncTitleTranslations(configChanged = false) {
    if (getMovieId()) syncDetailTitleTranslation(configChanged);
    else syncCardTitleTranslations(configChanged);
  }

  function onServerMetaRefreshed() {
    syncTitleTranslations(false);
    reRankPrewarmedWorks();
    refreshDetailPrewarmBestMagnet();
    refreshTrackedEmbyButtonTitles();
    if (aggPanelState && aggPanelState.panel && aggPanelState.panel.isConnected) {
      if (typeof aggPanelState.renderAggList === "function") {
        aggPanelState.renderAggList();
      }
      if (
        !aggPanelState.searched
        && !aggPanelState.loading
        && effectiveMagnetAutoSearch()
        && typeof aggPanelState.runSearch === "function"
      ) {
        aggPanelState.runSearch({ refresh: false });
      }
    }
  }

  // ---------------------------------------------------------------------------
  // Customizable List Page Card Sizing, Columns, Width & Title Lines
  // ---------------------------------------------------------------------------
  let layoutPopoverDocBound = false;
  let immersiveControlsBound = false;
  let immersiveDockCloseTimer = null;
  let immersiveDockPinned = false;
  let immersiveLastPointerY = 0;
  let pagerNumClickTimer = null;

  function setImmersiveDockOpen(open) {
    const root = document.documentElement;
    if (!root) return;
    if (immersiveDockCloseTimer) {
      clearTimeout(immersiveDockCloseTimer);
      immersiveDockCloseTimer = null;
    }
    const nextOpen = Boolean(open) && root.classList.contains("dbemby-immersive");
    if (!nextOpen) immersiveDockPinned = false;
    root.classList.toggle("dbemby-imm-dock-open", nextOpen);
  }

  function scheduleImmersiveDockHide(delay = 280) {
    const root = document.documentElement;
    if (!root || !root.classList.contains("dbemby-immersive")) return;
    if (immersiveDockPinned) return;
    const pop = document.getElementById("dbemby-layout-popover");
    if (pop && !pop.hidden) return;
    if (immersiveDockCloseTimer) clearTimeout(immersiveDockCloseTimer);
    immersiveDockCloseTimer = setTimeout(() => {
      immersiveDockCloseTimer = null;
      if (immersiveDockPinned) return;
      const curPop = document.getElementById("dbemby-layout-popover");
      if (curPop && !curPop.hidden) return;
      document.documentElement?.classList.remove("dbemby-imm-dock-open");
    }, delay);
  }

  function closeLayoutPopoverIfOpen() {
    const curPop = document.getElementById("dbemby-layout-popover");
    const curDock = document.getElementById("dbemby-list-dock");
    if (curPop && !curPop.hidden) {
      curPop.hidden = true;
      curDock?.querySelector(".dbemby-layout-btn")?.classList.remove("is-primary");
    }
  }

  function toggleListDockBarFromPager() {
    const root = document.documentElement;
    if (!root) return;
    if (!hasListCardsOnPage() && document.querySelector(".box.actor-filter")) {
      const nextOpen = !getConfig().listActorFilterOpen;
      saveConfig({ listActorFilterOpen: nextOpen });
      applyListCardLayout();
      if (nextOpen) setTimeout(() => window.dispatchEvent(new Event("resize")), 40);
      return;
    }
    if (root.classList.contains("dbemby-immersive")) {
      const willOpen = !root.classList.contains("dbemby-imm-dock-open");
      if (!willOpen) closeLayoutPopoverIfOpen();
      immersiveDockPinned = willOpen;
      setImmersiveDockOpen(willOpen);
    } else {
      const nextCollapsed = !getConfig().listDockCollapsed;
      if (nextCollapsed) closeLayoutPopoverIfOpen();
      saveConfig({ listDockCollapsed: nextCollapsed });
      applyListCardLayout();
    }
  }

  function toggleImmersiveModeFromPager() {
    if (!hasListCardsOnPage()) return;
    const next = !getConfig().listImmersiveMode;
    immersiveDockPinned = false;
    closeLayoutPopoverIfOpen();
    saveConfig({ listImmersiveMode: next });
    applyListCardLayout();
    const popInput = document.querySelector('#dbemby-layout-popover input[data-pref="listImmersiveMode"]');
    if (popInput) popInput.checked = next;
    showToast(next ? "已开启沉浸海报墙模式（双击右侧页码或按 Alt+I 退出）" : "已退出沉浸模式（双击右侧页码可再次开启）");
  }

  function ensureImmersiveBottomHint(immersive) {
    let hint = document.getElementById("dbemby-imm-bottom-hint");
    if (!immersive) {
      if (hint) hint.remove();
      return;
    }
    if (!hint && document.body) {
      hint = document.createElement("div");
      hint.id = "dbemby-imm-bottom-hint";
      hint.setAttribute("aria-hidden", "true");
      document.body.append(hint);
    }
  }

  function ensureListSidePager(onListPage, immersive) {
    let pager = document.getElementById("dbemby-imm-pager");
    if (!onListPage) {
      if (pager) pager.remove();
      return;
    }
    const nav = document.querySelector("nav.pagination");
    const prevNative = nav?.querySelector("a.pagination-previous") || null;
    const nextNative = nav?.querySelector("a.pagination-next") || null;
    const curNative = nav?.querySelector("a.pagination-link.is-current") || null;
    const prevHref = (prevNative && !prevNative.hasAttribute("disabled") && prevNative.getAttribute("href")) || "";
    const nextHref = (nextNative && !nextNative.hasAttribute("disabled") && nextNative.getAttribute("href")) || "";
    let pageLabel = String(curNative?.textContent || "").trim();
    if (!pageLabel) {
      try {
        pageLabel = new URL(location.href).searchParams.get("page") || "1";
      } catch (_) {
        pageLabel = "1";
      }
    }
    const isMovieList = hasListCardsOnPage();
    const numTitle = isMovieList
      ? `当前第 ${pageLabel} 页 · 单击展开/收起功能栏 · 双击${immersive ? "退出" : "开启"}沉浸模式`
      : `当前第 ${pageLabel} 页 · 单击展开/收起演员条件筛选面板`;
    const sig = `${prevHref}|${nextHref}|${pageLabel}`;
    if (pager && pager.dataset.sig === sig) {
      const existingNum = pager.querySelector(".dbemby-imm-pager-num");
      if (existingNum && existingNum.title !== numTitle) existingNum.title = numTitle;
      return;
    }
    if (!pager) {
      pager = document.createElement("div");
      pager.id = "dbemby-imm-pager";
      pager.setAttribute("role", "navigation");
      pager.setAttribute("aria-label", "快捷翻页与沉浸模式切换");
      document.body.append(pager);
    }
    pager.dataset.sig = sig;
    pager.innerHTML = "";

    const prevLink = document.createElement(prevHref ? "a" : "span");
    prevLink.className = `dbemby-imm-pager-btn is-prev${prevHref ? "" : " is-disabled"}`;
    if (prevHref) {
      prevLink.href = prevHref;
      prevLink.title = "上一页";
      prevLink.setAttribute("aria-label", "上一页");
    } else {
      prevLink.title = "已是第一页";
      prevLink.setAttribute("aria-disabled", "true");
    }
    prevLink.innerHTML = `<svg viewBox="0 0 24 24"><polyline points="18 15 12 9 6 15"/></svg>`;

    const sep1 = document.createElement("span");
    sep1.className = "dbemby-imm-pager-sep";
    sep1.setAttribute("aria-hidden", "true");

    const numBtn = document.createElement("button");
    numBtn.type = "button";
    numBtn.className = "dbemby-imm-pager-num";
    numBtn.textContent = pageLabel;
    numBtn.title = numTitle;
    numBtn.addEventListener("click", (e) => {
      e.preventDefault();
      e.stopPropagation();
      if (e.detail >= 2) {
        if (pagerNumClickTimer) {
          clearTimeout(pagerNumClickTimer);
          pagerNumClickTimer = null;
        }
        return;
      }
      if (pagerNumClickTimer) clearTimeout(pagerNumClickTimer);
      pagerNumClickTimer = setTimeout(() => {
        pagerNumClickTimer = null;
        toggleListDockBarFromPager();
      }, 220);
    });
    numBtn.addEventListener("dblclick", (e) => {
      e.preventDefault();
      e.stopPropagation();
      if (pagerNumClickTimer) {
        clearTimeout(pagerNumClickTimer);
        pagerNumClickTimer = null;
      }
      toggleImmersiveModeFromPager();
    });

    const sep2 = document.createElement("span");
    sep2.className = "dbemby-imm-pager-sep";
    sep2.setAttribute("aria-hidden", "true");

    const nextLink = document.createElement(nextHref ? "a" : "span");
    nextLink.className = `dbemby-imm-pager-btn is-next${nextHref ? "" : " is-disabled"}`;
    if (nextHref) {
      nextLink.href = nextHref;
      nextLink.title = "下一页";
      nextLink.setAttribute("aria-label", "下一页");
    } else {
      nextLink.title = "已是最后一页";
      nextLink.setAttribute("aria-disabled", "true");
    }
    nextLink.innerHTML = `<svg viewBox="0 0 24 24"><polyline points="6 9 12 15 18 9"/></svg>`;

    pager.append(prevLink, sep1, numBtn, sep2, nextLink);
  }

  let immersiveMoveRaf = 0;
  let immersivePendingEvent = null;
  let cachedImmersiveKeepHeight = 152;
  let cachedImmersiveKeepAt = 0;

  function ensureImmersiveControlsBound() {
    if (immersiveControlsBound) return;
    immersiveControlsBound = true;
    const measureKeepHeight = (vh) => {
      const now = Date.now();
      if (now - cachedImmersiveKeepAt < 600) return cachedImmersiveKeepHeight;
      cachedImmersiveKeepAt = now;
      const tb = document.querySelector(".section > .container > .toolbar");
      let h = 152;
      if (tb) {
        const rect = tb.getBoundingClientRect();
        if (rect.height > 0 && rect.top > 0 && rect.top < vh) {
          h = Math.max(152, vh - rect.top + 24);
        }
      }
      cachedImmersiveKeepHeight = h;
      return h;
    };
    window.addEventListener("resize", () => { cachedImmersiveKeepAt = 0; }, { passive: true });
    window.addEventListener("mousemove", (e) => {
      const root = document.documentElement;
      if (!root || !root.classList.contains("dbemby-immersive")) return;
      immersiveLastPointerY = e.clientY;
      immersivePendingEvent = e;
      if (immersiveMoveRaf) return;
      immersiveMoveRaf = requestAnimationFrame(() => {
        immersiveMoveRaf = 0;
        const ev = immersivePendingEvent;
        immersivePendingEvent = null;
        if (!ev) return;
        const r = document.documentElement;
        if (!r || !r.classList.contains("dbemby-immersive")) return;
        const vh = window.innerHeight || 0;
        const distBottom = vh - ev.clientY;
        const isOpen = r.classList.contains("dbemby-imm-dock-open");
        const pop = document.getElementById("dbemby-layout-popover");
        const popOpen = Boolean(pop && !pop.hidden);
        const target = ev.target instanceof Element ? ev.target : null;
        const insideControls = Boolean(
          target && target.closest(".section > .container > .toolbar, nav.pagination, #dbemby-list-dock, #dbemby-layout-popover"),
        );
        if (popOpen || insideControls || distBottom <= 34) {
          setImmersiveDockOpen(true);
          return;
        }
        if (isOpen) {
          const keepHeight = measureKeepHeight(vh);
          if (distBottom <= keepHeight) {
            if (immersiveDockCloseTimer) {
              clearTimeout(immersiveDockCloseTimer);
              immersiveDockCloseTimer = null;
            }
          } else {
            scheduleImmersiveDockHide(260);
          }
        }
      });
    }, { passive: true });
    document.addEventListener("mouseleave", () => {
      scheduleImmersiveDockHide(340);
    }, { passive: true });
  }

  function hasListCardsOnPage() {
    if (getMovieId()) return false;
    return Boolean(document.querySelector(".movie-list .item, .movies .item, .grid .item"));
  }

  let coverUpgradeObserver = null;
  function upgradeSingleCoverImg(img) {
    if (!img || img.dataset.dbembyCoverUpgraded === "1") return;
    img.dataset.dbembyCoverUpgraded = "1";
    const src = String(img.getAttribute("src") || "").trim();
    if (!src || !/\/thumbs\//i.test(src)) return;
    img.decoding = "async";
    const hdSrc = src.replace(/\/thumbs\//i, "/covers/");
    img.addEventListener("error", () => {
      if (img.getAttribute("src") !== src) img.setAttribute("src", src);
    }, { once: true });
    img.setAttribute("src", hdSrc);
  }

  function upgradeListCoverImages() {
    const imgs = document.querySelectorAll(".movie-list .item .cover img, .movies .item .cover img, .grid .item .cover img");
    if (!imgs.length) return;
    if (typeof IntersectionObserver === "function" && !coverUpgradeObserver) {
      coverUpgradeObserver = new IntersectionObserver((entries) => {
        for (const ent of entries) {
          if (!ent.isIntersecting) continue;
          coverUpgradeObserver.unobserve(ent.target);
          upgradeSingleCoverImg(ent.target);
        }
      }, { rootMargin: "400px 0px" });
    }
    for (const img of imgs) {
      if (img.dataset.dbembyCoverChecked === "1") continue;
      img.dataset.dbembyCoverChecked = "1";
      const src = String(img.getAttribute("src") || "").trim();
      if (!src || !/\/thumbs\//i.test(src)) continue;
      if (coverUpgradeObserver) {
        coverUpgradeObserver.observe(img);
      } else {
        upgradeSingleCoverImg(img);
      }
    }
  }

  function applyListCardLayout(cfg = null) {
    const root = document.documentElement;
    if (!root) return;
    const c = cfg || getConfig();
    const onListPage = hasListCardsOnPage();
    const hasActorDirFilter = !onListPage && Boolean(document.querySelector(".box.actor-filter"));
    const hasNavPager = Boolean(document.querySelector("nav.pagination"));
    const immersive = Boolean(c.listImmersiveMode) && onListPage;
    const activeLayout = Boolean(c.listLayoutEnabled) && onListPage && !immersive;
    const hasCollapsibleTagPanel = Boolean(document.getElementById("tags") || document.querySelector(".section > .container > .actor-tags.tags"));
    root.classList.toggle("dbemby-immersive", immersive);
    root.classList.toggle("dbemby-list-dock-collapsed", !immersive && onListPage && Boolean(c.listDockCollapsed));
    root.classList.toggle("dbemby-tags-collapsed", onListPage && Boolean(c.listTagsCollapsed) && hasCollapsibleTagPanel);
    root.classList.toggle("dbemby-actor-dir-managed", hasActorDirFilter);
    root.classList.toggle("dbemby-actor-filter-collapsed", hasActorDirFilter && !c.listActorFilterOpen);
    root.classList.toggle("dbemby-hide-score", Boolean(c.listHideScore) && onListPage);
    root.classList.toggle("dbemby-list-layout", activeLayout);
    root.classList.toggle("dbemby-list-title-full", activeLayout && c.listTitleLines === 0);
    root.classList.toggle("dbemby-list-portrait", (activeLayout || immersive) && c.listCoverMode === "portrait");
    if (activeLayout || immersive) {
      root.style.setProperty("--dbemby-card-columns", String(c.listCardColumns));
      root.style.setProperty("--dbemby-page-width", `${c.listPageWidth}%`);
      if (c.listTitleLines > 0) {
        root.style.setProperty("--dbemby-card-title-lines", String(c.listTitleLines));
      }
      upgradeListCoverImages();
    } else {
      root.style.removeProperty("--dbemby-card-columns");
      root.style.removeProperty("--dbemby-page-width");
      root.style.removeProperty("--dbemby-card-title-lines");
    }
    const labelEl = document.querySelector("#dbemby-list-dock .dbemby-layout-btn-label");
    if (labelEl) {
      labelEl.textContent = c.listLayoutEnabled ? `布局 · ${c.listCardColumns}列` : "布局 · 原生";
    }
    const immBtn = document.querySelector("#dbemby-list-dock .dbemby-immersive-btn");
    const immLbl = document.querySelector("#dbemby-list-dock .dbemby-immersive-label");
    if (immBtn && immLbl) {
      immBtn.classList.toggle("is-primary", immersive);
      immLbl.textContent = immersive ? "退出沉浸" : "沉浸";
    }
    if (!immersive) {
      setImmersiveDockOpen(false);
    }
    ensureImmersiveControlsBound();
    ensureImmersiveBottomHint(immersive);
    ensureListSidePager(onListPage || (hasActorDirFilter && hasNavPager), immersive);
    ensureTagsFilterCollapseBar(onListPage, immersive, c);
  }

  // ---------------------------------------------------------------------------
  // v1.5.5: Collapsible JavDB #tags Filter Panel + Fix [missing "en.more" translation]
  // ---------------------------------------------------------------------------
  const MISSING_I18N_RE = /^\[\s*missing\s+"([^"]+)"\s+translation\s*\]$/i;
  const observedTagI18nRoots = new WeakSet();

  function fixJavdbMissingTranslations(scope = document) {
    const root = scope || document;
    const textEls = root.querySelectorAll("#tags a.tag-expand .text, .actor-tags a.tag-expand .text, a.tag-expand .text, #tags .button .text, .actor-tags .button .text");
    for (const el of textEls) {
      const raw = String(el.textContent || "").trim();
      const match = raw.match(MISSING_I18N_RE);
      if (!match) continue;
      const key = String(match[1] || "").toLowerCase();
      const btn = el.closest("a.tag-expand");
      const iconUp = Boolean(btn?.querySelector("i.icon-angle-double-up"));
      const isExpanded = btn?.dataset.active === "true" || iconUp || /(?:collapse|less|hide)$/.test(key);
      el.textContent = isExpanded ? "收起" : "更多";
    }
    const containers = root.querySelectorAll ? root.querySelectorAll("#tags, .actor-tags") : [];
    for (const box of containers) {
      if (observedTagI18nRoots.has(box)) continue;
      observedTagI18nRoots.add(box);
      if (typeof MutationObserver === "function") {
        let tagFixTimer = null;
        const obs = new MutationObserver(() => {
          if (tagFixTimer) return;
          tagFixTimer = setTimeout(() => {
            tagFixTimer = null;
            fixJavdbMissingTranslations(box);
          }, 50);
        });
        obs.observe(box, { childList: true, subtree: true });
      }
      box.addEventListener("click", (e) => {
        if (e.target instanceof Element && e.target.closest("a.tag-expand")) {
          setTimeout(() => fixJavdbMissingTranslations(box), 0);
          setTimeout(() => fixJavdbMissingTranslations(box), 60);
        }
      }, true);
    }
  }

  function extractActiveTagFilters(tagsBox, actorTagsBox) {
    const active = [];
    if (tagsBox) {
      const dts = tagsBox.querySelectorAll("dt.tag-category");
      for (const dt of dts) {
        const cat = String(dt.querySelector("strong")?.textContent || "").trim();
        const selectedNodes = dt.querySelectorAll("div.tag.is-info, span.tag.is-info, a.tag.is-info:not(.is-outlined)");
        for (const node of selectedNodes) {
          if (node.closest("a.tag-expand")) continue;
          const delBtn = node.querySelector("button.delete, a.delete");
          let label = "";
          for (const ch of node.childNodes) {
            if (ch.nodeType === 3) label += ch.textContent;
          }
          label = label.trim() || String(node.textContent || "").trim();
          if (!label || label === "全部") continue;
          active.push({ cat, label, delBtn, node });
        }
      }
      return active;
    }
    if (actorTagsBox) {
      const selectedNodes = actorTagsBox.querySelectorAll("div.tag.is-link, div.tag.is-info, span.tag.is-link, span.tag.is-info, a.tag.is-link:not(.is-outlined), a.tag.is-info:not(.is-outlined)");
      for (const node of selectedNodes) {
        if (node.closest("a.tag-expand")) continue;
        const delBtn = node.querySelector("button.delete, a.delete");
        let label = "";
        for (const ch of node.childNodes) {
          if (ch.nodeType === 3) label += ch.textContent;
        }
        label = label.trim() || String(node.textContent || "").trim();
        if (!label || label === "全部") continue;
        active.push({ cat: "", label, delBtn, node });
      }
    }
    return active;
  }

  function extractActorDirFilterChips() {
    const chips = [];
    try {
      const params = new URLSearchParams(location.search || "");
      if (params.get("t") !== "filter") return chips;
      const specs = [
        { key: "age", cat: "年齡", def: "19,65", suffix: "歲" },
        { key: "height", cat: "身高", def: "130,185", suffix: "cm" },
        { key: "cup", cat: "罩杯", def: "A,P", suffix: "" },
        { key: "chest", cat: "胸圍", def: "70,120", suffix: "" },
        { key: "waist", cat: "腰圍", def: "50,90", suffix: "" },
        { key: "hips", cat: "臀圍", def: "70,120", suffix: "" },
      ];
      for (const sp of specs) {
        const val = String(params.get(sp.key) || "").trim();
        if (!val || val === sp.def) continue;
        const parts = val.split(",").map((s) => s.trim()).filter(Boolean);
        const rangeText = parts.length === 2 ? `${parts[0]}-${parts[1]}${sp.suffix}` : `${val}${sp.suffix}`;
        chips.push({ cat: sp.cat, label: rangeText });
      }
      if (!chips.length) chips.push({ cat: "", label: "自訂篩選" });
    } catch (_) {
      // ignore invalid URL
    }
    return chips;
  }

  function extractSectionHeadingLabel() {
    const actorName = String(document.querySelector(".section-columns .actor-section-name")?.textContent || "").trim();
    const sectionMeta = String(document.querySelector(".section-columns .section-meta")?.textContent || "").trim();
    if (actorName) {
      const primary = actorName.split(",")[0].trim();
      return sectionMeta ? `${primary} · ${sectionMeta}` : primary;
    }
    const rawTitle = String(document.querySelector(".section-columns .title, .section > .container > .title")?.textContent || "").trim().replace(/\s+/g, " ");
    return rawTitle.slice(0, 36);
  }

  function ensureTagsFilterCollapseBar(onListPage, immersive = false, cfg = null) {
    const tagsBox = document.getElementById("tags");
    const actorTagsBox = document.querySelector(".section > .container > .actor-tags.tags");
    const actorDirFilterBox = !onListPage ? document.querySelector(".box.actor-filter") : null;
    const nativeTabs = [...document.querySelectorAll(".section > .container > .tabs li")]
      .map((li) => ({
        text: String(li.textContent || "").trim(),
        href: li.querySelector("a")?.getAttribute("href") || "",
        active: li.classList.contains("is-active"),
      }))
      .filter((t) => t.text && t.href);

    let mode = "";
    let anchorEl = null;
    if (onListPage && tagsBox) {
      mode = "tags";
      anchorEl = tagsBox;
    } else if (onListPage && actorTagsBox) {
      mode = "actor-tags";
      anchorEl = actorTagsBox;
    } else if (actorDirFilterBox) {
      mode = "actor-dir";
      anchorEl = actorDirFilterBox;
    } else if (onListPage && nativeTabs.length) {
      mode = "tabs-only";
      anchorEl = document.querySelector(".section > .container > .movie-list, .section > .container > .movies, .section > .container > .grid");
    }

    let bar = document.getElementById("dbemby-tags-collapse-bar");
    if (!mode || !anchorEl) {
      if (bar) bar.remove();
      return;
    }
    fixJavdbMissingTranslations(document);
    if (mode === "actor-dir" && actorDirFilterBox) {
      const filterForm = actorDirFilterBox.querySelector("form");
      if (filterForm && filterForm.dataset.dbembySubmitBound !== "1") {
        filterForm.dataset.dbembySubmitBound = "1";
        filterForm.addEventListener("submit", () => {
          saveConfig({ listActorFilterOpen: false });
        });
      }
    }
    const c = cfg || getConfig();
    const collapsed = mode === "actor-dir" ? !c.listActorFilterOpen : Boolean(c.listTagsCollapsed);
    const activeTags = mode === "actor-dir"
      ? extractActorDirFilterChips()
      : extractActiveTagFilters(mode === "tags" ? tagsBox : null, mode === "actor-tags" ? actorTagsBox : null);
    const headingLabel = (mode === "actor-tags" && immersive) || mode === "tabs-only"
      ? (extractSectionHeadingLabel() || (mode === "actor-tags" ? "演员筛选" : "分类筛选"))
      : (mode === "actor-tags" ? "演员标签筛选" : mode === "actor-dir" ? "演员条件筛选" : "标签筛选");
    const showTabsInBar = (mode === "tags" || mode === "tabs-only") && nativeTabs.length > 0;
    const sig = `${mode}|${immersive ? 1 : 0}|${collapsed ? 1 : 0}|${headingLabel}|${activeTags.map((x) => `${x.cat}:${x.label}`).join(",")}|${showTabsInBar ? nativeTabs.map((t) => `${t.text}:${t.active ? 1 : 0}`).join(",") : ""}`;
    if (bar && bar.dataset.sig === sig && bar.nextElementSibling === anchorEl) {
      return;
    }
    if (!bar) {
      bar = document.createElement("div");
      bar.id = "dbemby-tags-collapse-bar";
      anchorEl.parentElement?.insertBefore(bar, anchorEl);
    } else if (bar.nextElementSibling !== anchorEl) {
      anchorEl.parentElement?.insertBefore(bar, anchorEl);
    }
    bar.classList.toggle("is-immersive-only", mode === "tabs-only");
    bar.dataset.sig = sig;
    bar.innerHTML = "";

    const left = document.createElement("div");
    left.className = "dbemby-tcb-left";

    const title = document.createElement("span");
    title.className = "dbemby-tcb-title";
    title.innerHTML = `${UI_ICONS.filter}<span>${escapeHtml(headingLabel)}</span>`;
    left.append(title);

    if (showTabsInBar) {
      const tabsWrap = document.createElement("div");
      tabsWrap.className = "dbemby-tcb-tabs";
      tabsWrap.setAttribute("role", "tablist");
      for (const tab of nativeTabs) {
        const a = document.createElement("a");
        a.className = `dbemby-tcb-tab${tab.active ? " is-active" : ""}`;
        a.href = tab.href;
        a.textContent = tab.text;
        tabsWrap.append(a);
      }
      left.append(tabsWrap);
    }

    if (activeTags.length) {
      for (const item of activeTags) {
        const chip = document.createElement("span");
        chip.className = "dbemby-tcb-chip";
        if (item.cat) {
          const catEl = document.createElement("span");
          catEl.className = "dbemby-tcb-chip-cat";
          catEl.textContent = `${item.cat} ·`;
          chip.append(catEl);
        }
        const txtEl = document.createElement("span");
        txtEl.textContent = item.label;
        chip.append(txtEl);
        if (item.delBtn) {
          const del = document.createElement("button");
          del.type = "button";
          del.className = "dbemby-tcb-chip-del";
          del.title = `移除标签：${item.label}`;
          del.setAttribute("aria-label", `移除标签 ${item.label}`);
          del.textContent = "×";
          del.addEventListener("click", (e) => {
            e.preventDefault();
            e.stopPropagation();
            item.delBtn.click();
          });
          chip.append(del);
        }
        left.append(chip);
      }
    } else if (mode !== "tabs-only") {
      const muted = document.createElement("span");
      muted.className = "dbemby-tcb-muted";
      muted.textContent = mode === "actor-dir"
        ? (collapsed ? "点击展开按年龄 / 身高 / 罩杯 / 三围筛选" : "调整下方滑块后点击送出")
        : (collapsed ? "已收起（当前未筛选标签）" : "全部作品");
      left.append(muted);
    }

    const right = document.createElement("div");
    right.className = "dbemby-tcb-right";

    if (activeTags.length && mode !== "tabs-only") {
      const clearLink = document.createElement("a");
      clearLink.className = "dbemby-tcb-btn is-ghost";
      clearLink.href = location.pathname || "/tags";
      clearLink.textContent = "清空筛选";
      right.append(clearLink);
    }

    if (mode !== "tabs-only") {
      const toggleCollapse = () => {
        if (mode === "actor-dir") {
          const nextOpen = !getConfig().listActorFilterOpen;
          saveConfig({ listActorFilterOpen: nextOpen });
          applyListCardLayout();
          if (nextOpen) {
            setTimeout(() => window.dispatchEvent(new Event("resize")), 40);
          }
        } else {
          const next = !getConfig().listTagsCollapsed;
          saveConfig({ listTagsCollapsed: next });
          applyListCardLayout();
        }
      };
      const toggleBtn = document.createElement("button");
      toggleBtn.type = "button";
      toggleBtn.className = "dbemby-tcb-btn dbemby-tcb-toggle";
      const expandText = mode === "actor-dir" ? "展开筛选" : "展开标签";
      const collapseText = mode === "actor-dir" ? "收起筛选" : "收起标签";
      toggleBtn.title = collapsed ? `展开${mode === "actor-dir" ? "演员条件筛选面板" : "顶部标签筛选面板"}` : `收起${mode === "actor-dir" ? "演员条件筛选面板" : "顶部标签筛选面板"}（翻页自动记住状态）`;
      toggleBtn.innerHTML = `<span>${collapsed ? expandText : collapseText}</span><svg viewBox="0 0 24 24"><polyline points="18 15 12 9 6 15"/></svg>`;
      toggleBtn.addEventListener("click", (e) => {
        e.preventDefault();
        e.stopPropagation();
        toggleCollapse();
      });
      right.append(toggleBtn);
      bar.style.cursor = "pointer";
      bar.onclick = (e) => {
        if (e.target instanceof Element && e.target.closest("a, button")) return;
        e.preventDefault();
        toggleCollapse();
      };
    } else {
      bar.style.cursor = "default";
      bar.onclick = null;
    }

    bar.append(left, right);
  }

  function ensureListLayoutDock() {
    const show = hasListCardsOnPage();
    let dock = document.getElementById("dbemby-list-dock");
    let pop = document.getElementById("dbemby-layout-popover");
    if (!show) {
      if (dock) dock.remove();
      if (pop) pop.remove();
      return;
    }
    if (dock && pop) return;
    if (dock) dock.remove();
    if (pop) pop.remove();
    injectStyles();

    const cfg = getConfig();
    dock = document.createElement("div");
    dock.id = "dbemby-list-dock";
    dock.setAttribute("role", "toolbar");
    dock.setAttribute("aria-label", "列表布局与设置");

    const layoutBtn = document.createElement("button");
    layoutBtn.type = "button";
    layoutBtn.className = "dbemby-fab dbemby-layout-btn";
    layoutBtn.title = "实时调整卡片大小、列数、效率过滤与预览开关";
    layoutBtn.innerHTML = `${UI_ICONS.grid}<span class="dbemby-layout-btn-label">${cfg.listLayoutEnabled ? `布局 · ${cfg.listCardColumns}列` : "布局 · 原生"}</span>`;

    const immersiveBtn = document.createElement("button");
    immersiveBtn.type = "button";
    immersiveBtn.className = `dbemby-fab dbemby-immersive-btn${cfg.listImmersiveMode ? " is-primary" : ""}`;
    immersiveBtn.title = "沉浸海报墙模式（快捷键 Alt+I）：去除文字与杂乱模块，满屏纯图 + 悬浮大图与上滑功能栏";
    immersiveBtn.innerHTML = `${UI_ICONS.immersive}<span class="dbemby-immersive-label">${cfg.listImmersiveMode ? "退出沉浸" : "沉浸"}</span>`;
    immersiveBtn.addEventListener("click", (e) => {
      e.preventDefault();
      e.stopPropagation();
      const next = !getConfig().listImmersiveMode;
      saveConfig({ listImmersiveMode: next });
      applyListCardLayout();
      const popInput = document.querySelector('#dbemby-layout-popover input[data-pref="listImmersiveMode"]');
      if (popInput) popInput.checked = next;
      showToast(next ? "已开启沉浸海报墙模式（鼠标移至底部呼出控制栏，Alt+I 退出）" : "已退出沉浸模式");
    });

    const hideLibBtn = document.createElement("button");
    hideLibBtn.type = "button";
    hideLibBtn.className = `dbemby-fab dbemby-hide-lib-btn${cfg.listHideInLibrary ? " is-primary" : ""}`;
    hideLibBtn.title = "一键切换：隐藏已入库影片（仅看未入库新片）";
    hideLibBtn.innerHTML = `${UI_ICONS.filter}<span class="dbemby-hide-lib-label">隐藏已入库</span>`;
    hideLibBtn.addEventListener("click", (e) => {
      e.preventDefault();
      e.stopPropagation();
      const next = !getConfig().listHideInLibrary;
      saveConfig({ listHideInLibrary: next });
      syncListFiltersAndActors();
      const popInput = document.querySelector('#dbemby-layout-popover input[data-pref="listHideInLibrary"]');
      if (popInput) popInput.checked = next;
      showToast(next ? "已开启：隐藏已入库影片" : "已恢复显示全部影片");
    });

    const sep = document.createElement("span");
    sep.className = "dbemby-dock-sep";
    sep.setAttribute("aria-hidden", "true");

    const settingsBtn = document.createElement("button");
    settingsBtn.type = "button";
    settingsBtn.className = "dbemby-fab is-ghost";
    settingsBtn.title = "JavDB 助手设置";
    settingsBtn.setAttribute("aria-label", "JavDB 助手设置");
    settingsBtn.innerHTML = UI_ICONS.settings;
    settingsBtn.addEventListener("click", (e) => {
      e.preventDefault();
      e.stopPropagation();
      if (pop) pop.hidden = true;
      openSettingsModal();
    });

    dock.append(immersiveBtn, layoutBtn, hideLibBtn, sep, settingsBtn);
    document.body.append(dock);

    pop = document.createElement("div");
    pop.id = "dbemby-layout-popover";
    pop.hidden = true;

    const head = document.createElement("div");
    head.className = "dbemby-lp-head";
    const title = document.createElement("span");
    title.className = "dbemby-lp-title";
    title.textContent = "列表卡片布局";
    const headActions = document.createElement("div");
    headActions.className = "dbemby-lp-head-actions";
    const enableWrap = document.createElement("label");
    enableWrap.className = "dbemby-lp-switch";
    const enableInput = document.createElement("input");
    enableInput.type = "checkbox";
    enableInput.checked = cfg.listLayoutEnabled;
    const enableTxt = document.createElement("span");
    enableTxt.textContent = "启用";
    enableWrap.append(enableInput, enableTxt);
    const resetBtn = document.createElement("button");
    resetBtn.type = "button";
    resetBtn.className = "dbemby-mag-act is-ghost";
    resetBtn.textContent = "重置";
    headActions.append(enableWrap, resetBtn);
    head.append(title, headActions);

    // 1. Columns slider (2 - 8)
    const colRow = document.createElement("div");
    colRow.className = "dbemby-lp-row";
    const colLabel = document.createElement("div");
    colLabel.className = "dbemby-lp-label";
    const colTxt = document.createElement("span");
    colTxt.textContent = "每行卡片数量（越小卡片越大）";
    const colVal = document.createElement("span");
    colVal.className = "dbemby-lp-val";
    colLabel.append(colTxt, colVal);
    const colRange = document.createElement("input");
    colRange.type = "range";
    colRange.className = "dbemby-lp-range";
    colRange.min = "2";
    colRange.max = "8";
    colRange.step = "1";
    colRow.append(colLabel, colRange);

    // 2. Page width slider (60% - 100%)
    const widthRow = document.createElement("div");
    widthRow.className = "dbemby-lp-row";
    const widthLabel = document.createElement("div");
    widthLabel.className = "dbemby-lp-label";
    const widthTxt = document.createElement("span");
    widthTxt.textContent = "页面容器宽度";
    const widthVal = document.createElement("span");
    widthVal.className = "dbemby-lp-val";
    widthLabel.append(widthTxt, widthVal);
    const widthRange = document.createElement("input");
    widthRange.type = "range";
    widthRange.className = "dbemby-lp-range";
    widthRange.min = "60";
    widthRange.max = "100";
    widthRange.step = "2";
    widthRow.append(widthLabel, widthRange);

    // 3. Title lines segmented control (2 / 3 / 4 / Full)
    const linesRow = document.createElement("div");
    linesRow.className = "dbemby-lp-row";
    const linesLabel = document.createElement("div");
    linesLabel.className = "dbemby-lp-label";
    const linesTxt = document.createElement("span");
    linesTxt.textContent = "标题显示行数";
    linesLabel.append(linesTxt);
    const linesSeg = document.createElement("div");
    linesSeg.className = "dbemby-lp-seg";
    const lineBtns = [];
    for (const [val, lbl] of [[2, "2 行"], [3, "3 行"], [4, "4 行"], [0, "全部"]]) {
      const b = document.createElement("button");
      b.type = "button";
      b.className = "dbemby-lp-seg-btn";
      b.textContent = lbl;
      b.addEventListener("click", () => {
        saveConfig({ listTitleLines: val });
        syncControls();
      });
      lineBtns.push({ val, btn: b });
      linesSeg.append(b);
    }
    linesRow.append(linesLabel, linesSeg);

    // 4. Cover aspect ratio segmented control (Landscape / Portrait)
    const coverRow = document.createElement("div");
    coverRow.className = "dbemby-lp-row";
    const coverLabel = document.createElement("div");
    coverLabel.className = "dbemby-lp-label";
    const coverTxt = document.createElement("span");
    coverTxt.textContent = "封面形态";
    coverLabel.append(coverTxt);
    const coverSeg = document.createElement("div");
    coverSeg.className = "dbemby-lp-seg";
    const coverBtns = [];
    for (const [val, lbl] of [["landscape", "横图封面"], ["portrait", "竖图模式"]]) {
      const b = document.createElement("button");
      b.type = "button";
      b.className = "dbemby-lp-seg-btn";
      b.textContent = lbl;
      b.addEventListener("click", () => {
        saveConfig({ listCoverMode: val });
        syncControls();
      });
      coverBtns.push({ val, btn: b });
      coverSeg.append(b);
    }
    coverRow.append(coverLabel, coverSeg);

    // 5. Efficiency & filter toggles
    const togglesBox = document.createElement("div");
    togglesBox.className = "dbemby-lp-toggles";
    const toggleSpecs = [
      { key: "listImmersiveMode", label: "沉浸海报墙模式 (Alt+I)" },
      { key: "listHideScore", label: "隐藏卡片评分栏" },
      { key: "listHideInLibrary", label: "隐藏已入库影片" },
      { key: "listHideBlockedActors", label: "隐藏屏蔽演员作品" },
      { key: "listOpenNewTab", label: "卡片新标签页打开" },
      { key: "listReleaseSort", label: "默认按发行日期 + 含磁力排序" },
      { key: "listCoverHoverPreview", label: "封面悬浮高清大图预览" },
    ];
    const toggleInputs = new Map();
    for (const sp of toggleSpecs) {
      const row = document.createElement("div");
      row.className = "dbemby-lp-toggle-row";
      const lbl = document.createElement("span");
      lbl.textContent = sp.label;
      const sw = document.createElement("label");
      sw.className = "dbemby-lp-switch";
      const inp = document.createElement("input");
      inp.type = "checkbox";
      inp.dataset.pref = sp.key;
      inp.checked = Boolean(cfg[sp.key]);
      inp.addEventListener("change", () => {
        saveConfig({ [sp.key]: inp.checked });
        syncControls();
      });
      sw.append(inp);
      row.append(lbl, sw);
      togglesBox.append(row);
      toggleInputs.set(sp.key, inp);
    }

    const actorsFoot = document.createElement("div");
    actorsFoot.className = "dbemby-lp-actors-foot";
    const actorsSummary = document.createElement("span");
    actorsSummary.className = "dbemby-lp-actors-summary";
    const adminActorLink = document.createElement("a");
    adminActorLink.textContent = "管理演员名单";
    adminActorLink.target = "_blank";
    adminActorLink.rel = "noopener noreferrer";
    actorsFoot.append(actorsSummary, adminActorLink);

    pop.append(head, colRow, widthRow, linesRow, coverRow, togglesBox, actorsFoot);
    document.body.append(pop);

    const syncControls = () => {
      const live = getConfig();
      enableInput.checked = live.listLayoutEnabled;
      for (const [k, inp] of toggleInputs.entries()) inp.checked = Boolean(live[k]);
      colRange.value = String(live.listCardColumns);
      colVal.textContent = `${live.listCardColumns} 列`;
      widthRange.value = String(live.listPageWidth);
      widthVal.textContent = `${live.listPageWidth}%`;
      for (const item of lineBtns) item.btn.classList.toggle("is-active", item.val === live.listTitleLines);
      for (const item of coverBtns) item.btn.classList.toggle("is-active", item.val === live.listCoverMode);
      const disabled = !live.listLayoutEnabled;
      for (const r of [colRow, widthRow, linesRow, coverRow]) r.classList.toggle("is-disabled", disabled);
      actorsSummary.textContent = `收藏 ${actorsState.favorites.size} · 屏蔽 ${actorsState.blocked.size}`;
      const base = normalizeServerUrl(live.serverUrl);
      if (base) {
        adminActorLink.href = `${base}/admin#settings`;
        adminActorLink.hidden = false;
      } else {
        adminActorLink.hidden = true;
      }
      applyListCardLayout(live);
      syncCardNewTab(live);
      applyListReleaseSort(live, false);
      syncListFiltersAndActors(live);
      if (!live.listCoverHoverPreview) hideCoverHoverPreview();
    };

    enableInput.addEventListener("change", () => {
      saveConfig({ listLayoutEnabled: enableInput.checked });
      syncControls();
    });
    colRange.addEventListener("input", () => {
      const cols = Number(colRange.value);
      colVal.textContent = `${cols} 列`;
      document.documentElement.style.setProperty("--dbemby-card-columns", String(cols));
    });
    colRange.addEventListener("change", () => {
      saveConfig({ listCardColumns: Number(colRange.value) });
      syncControls();
    });
    widthRange.addEventListener("input", () => {
      const pct = Number(widthRange.value);
      widthVal.textContent = `${pct}%`;
      document.documentElement.style.setProperty("--dbemby-page-width", `${pct}%`);
    });
    widthRange.addEventListener("change", () => {
      saveConfig({ listPageWidth: Number(widthRange.value) });
      syncControls();
    });
    resetBtn.addEventListener("click", () => {
      saveConfig({
        listLayoutEnabled: DEFAULT_CONFIG.listLayoutEnabled,
        listCardColumns: DEFAULT_CONFIG.listCardColumns,
        listPageWidth: DEFAULT_CONFIG.listPageWidth,
        listTitleLines: DEFAULT_CONFIG.listTitleLines,
        listCoverMode: DEFAULT_CONFIG.listCoverMode,
        listHideScore: DEFAULT_CONFIG.listHideScore,
        listHideInLibrary: DEFAULT_CONFIG.listHideInLibrary,
        listHideBlockedActors: DEFAULT_CONFIG.listHideBlockedActors,
        listOpenNewTab: DEFAULT_CONFIG.listOpenNewTab,
        listReleaseSort: DEFAULT_CONFIG.listReleaseSort,
        listCoverHoverPreview: DEFAULT_CONFIG.listCoverHoverPreview,
        listImmersiveMode: DEFAULT_CONFIG.listImmersiveMode,
        listDockCollapsed: DEFAULT_CONFIG.listDockCollapsed,
        listTagsCollapsed: DEFAULT_CONFIG.listTagsCollapsed,
      });
      syncControls();
      showToast("已恢复默认布局与过滤设置");
    });

    layoutBtn.addEventListener("click", (e) => {
      e.preventDefault();
      e.stopPropagation();
      const willShow = pop.hidden;
      if (willShow) {
        syncControls();
        if (document.documentElement?.classList.contains("dbemby-immersive")) {
          setImmersiveDockOpen(true);
        }
      }
      pop.hidden = !willShow;
      layoutBtn.classList.toggle("is-primary", willShow);
      if (!willShow && document.documentElement?.classList.contains("dbemby-immersive")) {
        const vh = window.innerHeight || 0;
        if (vh - immersiveLastPointerY > 138) scheduleImmersiveDockHide(220);
      }
    });

    if (!layoutPopoverDocBound) {
      layoutPopoverDocBound = true;
      document.addEventListener("click", (e) => {
        const curPop = document.getElementById("dbemby-layout-popover");
        const curDock = document.getElementById("dbemby-list-dock");
        if (!curPop || curPop.hidden) return;
        if (curPop.contains(e.target) || (curDock && curDock.contains(e.target))) return;
        curPop.hidden = true;
        curDock?.querySelector(".dbemby-layout-btn")?.classList.remove("is-primary");
        if (document.documentElement?.classList.contains("dbemby-immersive")) {
          const vh = window.innerHeight || 0;
          if (vh - immersiveLastPointerY > 138) scheduleImmersiveDockHide(200);
        }
      });
      document.addEventListener("keydown", (e) => {
        if (e.altKey && !e.ctrlKey && !e.metaKey && String(e.key || "").toLowerCase() === "i" && hasListCardsOnPage()) {
          e.preventDefault();
          toggleImmersiveModeFromPager();
          return;
        }
        if (e.key !== "Escape") return;
        const curPop = document.getElementById("dbemby-layout-popover");
        const curDock = document.getElementById("dbemby-list-dock");
        if (curPop && !curPop.hidden) {
          curPop.hidden = true;
          curDock?.querySelector(".dbemby-layout-btn")?.classList.remove("is-primary");
          if (document.documentElement?.classList.contains("dbemby-immersive")) {
            scheduleImmersiveDockHide(180);
          }
          return;
        }
        if (document.documentElement?.classList.contains("dbemby-immersive") && document.documentElement.classList.contains("dbemby-imm-dock-open")) {
          immersiveDockPinned = false;
          setImmersiveDockOpen(false);
        }
      });
    }

    syncControls();
  }

  // ---------------------------------------------------------------------------
  // v1.3.0: External Subtitles Search (Xunlei + SubtitleCat) & 115 Direct Upload
  // ---------------------------------------------------------------------------
  async function openSubtitleModal(rawCode) {
    let code = "";
    try {
      code = normalizeCodeInput(rawCode || getPageCode());
    } catch (_) {
      code = "";
    }
    if (!code) {
      showToast("未能识别当前作品番号", "error");
      return;
    }
    const cfg = getConfig();
    if (!cfg.serverUrl) {
      showToast("请先在设置中配置 dbemby-115 服务地址", "error");
      openSettingsModal();
      return;
    }
    const modal = openModal("外挂字幕 · 115 直传", { wide: true, badge: code, withFooter: true });

    const metaBox = document.createElement("div");
    metaBox.className = "dbemby-sub-meta";
    const metaLeft = document.createElement("div");
    const metaRight = document.createElement("div");
    metaRight.style.display = "inline-flex";
    metaRight.style.alignItems = "center";
    metaRight.style.gap = "6px";
    const refreshBtn = document.createElement("button");
    refreshBtn.type = "button";
    refreshBtn.className = "dbemby-mag-act";
    refreshBtn.innerHTML = `${UI_ICONS.refresh}<span>刷新字幕源</span>`;
    metaRight.append(refreshBtn);
    metaBox.append(metaLeft, metaRight);

    const container = document.createElement("div");
    modal.body.append(metaBox, container);

    const footLeft = document.createElement("div");
    footLeft.className = "dbemby-foot-left";
    footLeft.textContent = "来源：迅雷字幕 + SubtitleCat · 一键直传至 115 同目录并自动对齐视频命名";
    const footRight = document.createElement("div");
    footRight.className = "dbemby-foot-right";
    const closeBtn = document.createElement("button");
    closeBtn.type = "button";
    closeBtn.className = "dbemby-ghost-btn";
    closeBtn.textContent = "关闭";
    closeBtn.addEventListener("click", () => modal.close());
    footRight.append(closeBtn);
    modal.footer.append(footLeft, footRight);

    const previewCache = new Map();

    const loadSubtitles = async (force = false) => {
      refreshBtn.disabled = true;
      metaLeft.innerHTML = `<span>正在检索 <strong>${escapeHtml(code)}</strong> 的外挂字幕…</span>`;
      container.innerHTML = '<div class="dbemby-loading"><span class="dbemby-spinner"></span><span>并发检索迅雷字幕与 SubtitleCat…</span></div>';
      try {
        const live = getConfig();
        const data = await dbembyServerJson(
          live.serverUrl,
          live.token,
          `/api/subtitles?code=${encodeURIComponent(code)}${force ? "&refresh=1" : ""}`,
          { timeout: 22000 },
        );
        const items = Array.isArray(data.items) ? data.items : [];
        const targetDir = data.targetDir || `/${serverRuntimeMeta.root || "nsfw/dbemby"}/${firstLetterForCode(code)}/${code}`;
        const stem = data.suggestedStem || code;
        const libBadge = data.inLibrary
          ? '<span class="dbemby-sub-pill is-zh">已入库 · 自动对齐主视频命名</span>'
          : '<span class="dbemby-sub-pill">未入库 · 将创建目录按番号命名</span>';
        metaLeft.innerHTML = `<div>目标目录：<span class="dbemby-sub-path">${escapeHtml(targetDir)}</span> ${libBadge}</div><div style="color:var(--dbemby-muted-fg);margin-top:2px;">共找到 ${items.length} 条字幕（${data.elapsedMs || 0}ms${data.cached ? " · 缓存" : ""}）· 默认命名如 <span class="dbemby-sub-path">${escapeHtml(stem)}.zh.srt</span></div>`;

        container.innerHTML = "";
        if (!items.length) {
          const empty = document.createElement("div");
          empty.className = "dbemby-empty";
          empty.textContent = `暂未在迅雷字幕或 SubtitleCat 检索到 ${code} 的外挂字幕。`;
          container.append(empty);
          return;
        }

        const list = document.createElement("div");
        list.className = "dbemby-sub-list";
        for (const item of items) {
          const row = document.createElement("div");
          row.className = "dbemby-sub-row";

          const main = document.createElement("div");
          main.className = "dbemby-sub-row-main";

          const info = document.createElement("div");
          info.className = "dbemby-sub-row-info";
          const nameEl = document.createElement("div");
          nameEl.className = "dbemby-sub-name";
          nameEl.textContent = item.name || `${code}.${item.ext || "srt"}`;
          nameEl.title = nameEl.textContent;

          const tags = document.createElement("div");
          tags.className = "dbemby-sub-tags";
          const srcPill = document.createElement("span");
          srcPill.className = "dbemby-sub-pill is-src";
          srcPill.textContent = item.sourceLabel || item.source || "字幕";
          tags.append(srcPill);
          const langs = Array.isArray(item.languages) ? item.languages : [];
          for (const lg of langs) {
            const lp = document.createElement("span");
            const isZh = /简|繁|中|zh|双语/i.test(String(lg));
            lp.className = `dbemby-sub-pill${isZh ? " is-zh" : ""}`;
            lp.textContent = String(lg);
            tags.append(lp);
          }
          const extPill = document.createElement("span");
          extPill.className = "dbemby-sub-pill";
          extPill.textContent = `.${String(item.ext || "srt").toLowerCase()}`;
          tags.append(extPill);
          info.append(nameEl, tags);

          const acts = document.createElement("div");
          acts.className = "dbemby-sub-row-acts";

          const previewBtn = document.createElement("button");
          previewBtn.type = "button";
          previewBtn.className = "dbemby-mag-act";
          previewBtn.innerHTML = `${UI_ICONS.eye}<span>预览</span>`;

          const dlBtn = document.createElement("a");
          dlBtn.className = "dbemby-mag-act";
          if (isSafeHttpOrRelativeUrl(item.url, { allowRelative: false })) {
            dlBtn.href = item.url;
          } else {
            dlBtn.href = "#";
            dlBtn.addEventListener("click", (ev) => ev.preventDefault());
          }
          dlBtn.target = "_blank";
          dlBtn.rel = "noopener noreferrer";
          dlBtn.download = item.name || `${code}.${item.ext || "srt"}`;
          dlBtn.innerHTML = `${UI_ICONS.download}<span>下载</span>`;

          const uploadBtn = document.createElement("button");
          uploadBtn.type = "button";
          uploadBtn.className = "dbemby-mag-act is-primary";
          uploadBtn.innerHTML = `${UI_ICONS.cloudPush}<span>115 直传</span>`;

          const previewBox = document.createElement("pre");
          previewBox.className = "dbemby-sub-preview-box";
          previewBox.hidden = true;

          previewBtn.addEventListener("click", async () => {
            if (!previewBox.hidden) {
              previewBox.hidden = true;
              return;
            }
            if (previewCache.has(item.url)) {
              previewBox.textContent = previewCache.get(item.url);
              previewBox.hidden = false;
              return;
            }
            previewBtn.disabled = true;
            previewBox.textContent = "正在加载字幕内容预览…";
            previewBox.hidden = false;
            try {
              const cur = getConfig();
              const pv = await dbembyServerJson(
                cur.serverUrl,
                cur.token,
                `/api/subtitles/preview?url=${encodeURIComponent(item.url)}`,
                { timeout: 18000 },
              );
              const txt = pv.preview || "(字幕内容为空)";
              previewCache.set(item.url, txt);
              previewBox.textContent = txt;
            } catch (err) {
              previewBox.textContent = `预览失败：${err.message || err}`;
            } finally {
              previewBtn.disabled = false;
            }
          });

          uploadBtn.addEventListener("click", async () => {
            const cur = getConfig();
            uploadBtn.disabled = true;
            uploadBtn.innerHTML = '<span class="dbemby-spinner" style="width:12px;height:12px;"></span><span>上传中…</span>';
            try {
              const langTag = inferSubtitleLangTag(item.languages, item.name);
              const res = await dbembyServerJson(cur.serverUrl, cur.token, "/api/subtitles/upload", {
                method: "POST",
                body: { code, url: item.url, langTag },
                timeout: 40000,
              });
              uploadBtn.classList.remove("is-primary");
              uploadBtn.style.color = "var(--dbemby-success-fg)";
              uploadBtn.style.borderColor = "var(--dbemby-success-border)";
              uploadBtn.innerHTML = `${UI_ICONS.check}<span>已传 115</span>`;
              showToast(`字幕已直传 115：${res.dirPath}/${res.fileName}${res.replaced ? "（已替换旧同名字幕）" : ""}`);
            } catch (err) {
              uploadBtn.disabled = false;
              uploadBtn.innerHTML = `${UI_ICONS.cloudPush}<span>115 直传</span>`;
              if (err && err.status === 401) {
                showToast("需要有效 API Token 才能上传字幕至 115，请在设置中填写", "error");
              } else {
                showToast(`上传字幕失败：${err.message || err}`, "error");
              }
            }
          });

          acts.append(previewBtn, dlBtn, uploadBtn);
          main.append(info, acts);
          row.append(main, previewBox);
          list.append(row);
        }
        container.append(list);
      } catch (err) {
        metaLeft.textContent = `字幕检索失败：${err.message || err}`;
        container.innerHTML = `<div class="dbemby-empty">无法连接字幕服务：${escapeHtml(err.message || String(err))}</div>`;
      } finally {
        refreshBtn.disabled = false;
      }
    };

    refreshBtn.addEventListener("click", () => loadSubtitles(true));
    loadSubtitles(false);
  }

  // ---------------------------------------------------------------------------
  // v1.3.0: Cross-Device Favorite & Blocked Actors (LE SQLite Synced)
  // ---------------------------------------------------------------------------
  const ACTORS_CACHE_KEY = "dbemby_actors_cache_v1";
  const actorsState = {
    favorites: new Map(),
    blocked: new Map(),
    loaded: false,
    syncing: false,
    lastSyncAt: 0,
  };

  function hydrateActorsCache() {
    try {
      const raw = GM_getValue(ACTORS_CACHE_KEY, "");
      if (!raw) return;
      const list = JSON.parse(raw);
      if (!Array.isArray(list)) return;
      actorsState.favorites.clear();
      actorsState.blocked.clear();
      for (const a of list) {
        if (!a || !a.name) continue;
        if (a.kind === "blocked") actorsState.blocked.set(a.name, a);
        else actorsState.favorites.set(a.name, a);
      }
      actorsState.loaded = true;
    } catch (_) {
      // ignore corrupted cache
    }
  }

  function persistActorsCache() {
    try {
      const all = [...actorsState.favorites.values(), ...actorsState.blocked.values()];
      GM_setValue(ACTORS_CACHE_KEY, JSON.stringify(all));
    } catch (_) {
      // ignore storage failure
    }
  }

  async function syncActorsFromServer(force = false) {
    const cfg = getConfig();
    if (!cfg.serverUrl) return;
    if (actorsState.syncing) return;
    if (!force && actorsState.lastSyncAt && Date.now() - actorsState.lastSyncAt < 90000) return;
    actorsState.syncing = true;
    try {
      const data = await dbembyServerJson(cfg.serverUrl, cfg.token, "/api/actors", { timeout: 10000 });
      const list = Array.isArray(data.actors) ? data.actors : [];
      actorsState.favorites.clear();
      actorsState.blocked.clear();
      for (const a of list) {
        if (!a || !a.name) continue;
        if (a.kind === "blocked") actorsState.blocked.set(a.name, a);
        else actorsState.favorites.set(a.name, a);
      }
      actorsState.loaded = true;
      actorsState.lastSyncAt = Date.now();
      persistActorsCache();
      onActorsStateChanged();
    } catch (_) {
      // silently keep local cache if LE is offline
    } finally {
      actorsState.syncing = false;
    }
  }

  async function upsertActorToServer({ name, kind, javdbId = "", avatar = "", note = "" }) {
    const cfg = getConfig();
    if (!cfg.serverUrl) throw new Error("尚未配置 dbemby-115 服务地址");
    const res = await dbembyServerJson(cfg.serverUrl, cfg.token, "/api/actors", {
      method: "POST",
      body: { name, kind, javdbId, avatar, note },
      timeout: 12000,
    });
    const rec = res.actor || { name, kind, javdbId, avatar, note };
    if (kind === "blocked") {
      actorsState.favorites.delete(name);
      actorsState.blocked.set(name, rec);
    } else {
      actorsState.blocked.delete(name);
      actorsState.favorites.set(name, rec);
    }
    persistActorsCache();
    onActorsStateChanged();
    return rec;
  }

  async function deleteActorFromServer(name) {
    const cfg = getConfig();
    if (!cfg.serverUrl) throw new Error("尚未配置 dbemby-115 服务地址");
    await dbembyServerJson(cfg.serverUrl, cfg.token, `/api/actors/${encodeURIComponent(name)}`, {
      method: "DELETE",
      timeout: 12000,
    });
    actorsState.favorites.delete(name);
    actorsState.blocked.delete(name);
    persistActorsCache();
    onActorsStateChanged();
  }

  function onActorsStateChanged() {
    syncListFiltersAndActors();
    refreshDetailActorBadges();
    const summaryEl = document.querySelector("#dbemby-layout-popover .dbemby-lp-actors-summary");
    if (summaryEl) {
      summaryEl.textContent = `收藏 ${actorsState.favorites.size} · 屏蔽 ${actorsState.blocked.size}`;
    }
  }

  // ---------------------------------------------------------------------------
  // v1.3.0: List Efficiency Duo (Release Sort + New Tab), Filters & HD Cover Preview
  // ---------------------------------------------------------------------------
  function applyListReleaseSort(cfg = null, allowRedirect = true) {
    const c = cfg || getConfig();
    if (c.listReleaseSort && allowRedirect) {
      const nextUrl = buildReleaseSortUrl(location.href, location.origin);
      if (nextUrl && nextUrl !== location.href) {
        location.replace(nextUrl);
        return true;
      }
    }
    const navLinks = document.querySelectorAll("nav a[href], .navbar a[href], .tabs a[href]");
    for (const a of navLinks) {
      if (a.closest(".dbemby-overlay, #dbemby-list-dock, #dbemby-layout-popover, #dbemby-dock")) continue;
      const orig = a.dataset.dbembyOrigHref || a.getAttribute("href") || "";
      if (!orig) continue;
      const sorted = buildReleaseSortUrl(orig, location.origin);
      if (!sorted) continue;
      if (!a.dataset.dbembyOrigHref) a.dataset.dbembyOrigHref = orig;
      if (c.listReleaseSort) {
        if (a.getAttribute("href") !== sorted) a.setAttribute("href", sorted);
      } else if (a.dataset.dbembyOrigHref && a.getAttribute("href") !== a.dataset.dbembyOrigHref) {
        a.setAttribute("href", a.dataset.dbembyOrigHref);
      }
    }
    return false;
  }

  function syncCardNewTab(cfg = null) {
    if (getMovieId()) return;
    const c = cfg || getConfig();
    const openNew = Boolean(c.listOpenNewTab);
    const links = document.querySelectorAll('.movie-list .item a.box[href*="/v/"], .movies .item a.box[href*="/v/"], .grid .item a.box[href*="/v/"]');
    for (const a of links) {
      if (a.closest(".dbemby-overlay")) continue;
      if (openNew) {
        if (a.getAttribute("target") !== "_blank") a.setAttribute("target", "_blank");
        if (a.getAttribute("rel") !== "noopener noreferrer") a.setAttribute("rel", "noopener noreferrer");
      } else if (a.getAttribute("target") === "_blank") {
        a.removeAttribute("target");
      }
    }
  }

  let listFilterTimer = null;
  function scheduleListFilterSync() {
    if (getMovieId()) return;
    if (listFilterTimer) return;
    listFilterTimer = setTimeout(() => {
      listFilterTimer = null;
      syncListFiltersAndActors();
    }, 40);
  }

  const compiledActorMatcherCache = { favSig: "", favList: [], blkSig: "", blkList: [] };

  function getCompiledActorMatchers(map, kind) {
    const names = [...map.keys()].sort((a, b) => b.length - a.length);
    const sig = names.join("\x00");
    if (kind === "fav" && compiledActorMatcherCache.favSig === sig) return compiledActorMatcherCache.favList;
    if (kind === "blk" && compiledActorMatcherCache.blkSig === sig) return compiledActorMatcherCache.blkList;
    const compiled = [];
    for (const name of names) {
      if (!name || name.length < 2) continue;
      const isAscii = /^[A-Za-z0-9 ._-]+$/.test(name);
      if (isAscii) {
        const escaped = name.replace(/[.*+?^${}()|[\]\\]/g, "\\$&");
        compiled.push({
          name,
          isAscii: true,
          allowInTitle: name.length >= 3,
          re: new RegExp(`(?:^|[^a-z0-9])${escaped.toLowerCase()}(?:$|[^a-z0-9])`),
        });
      } else {
        compiled.push({ name, isAscii: false, allowInTitle: true, re: null });
      }
    }
    if (kind === "fav") {
      compiledActorMatcherCache.favSig = sig;
      compiledActorMatcherCache.favList = compiled;
    } else {
      compiledActorMatcherCache.blkSig = sig;
      compiledActorMatcherCache.blkList = compiled;
    }
    return compiled;
  }

  function matchCompiledActorsInText(haystack, compiledList, explicitActors = "") {
    if ((!haystack && !explicitActors) || !compiledList.length) return "";
    const explicitLow = String(explicitActors || "").toLowerCase();
    const text = String(haystack || "");
    const textLow = text.toLowerCase();
    for (const item of compiledList) {
      if (item.isAscii) {
        if (explicitLow && item.re.test(explicitLow)) return item.name;
        if (item.allowInTitle && textLow && item.re.test(textLow)) return item.name;
      } else {
        if (explicitActors && explicitActors.includes(item.name)) return item.name;
        if (text && text.includes(item.name)) return item.name;
      }
    }
    return "";
  }

  function syncListFiltersAndActors(cfg = null) {
    if (getMovieId()) return;
    const c = cfg || getConfig();
    const cards = document.querySelectorAll(".movie-list .item, .movies .item, .grid .item");
    if (!cards.length) return;

    const favMatchers = getCompiledActorMatchers(actorsState.favorites, "fav");
    const blkMatchers = getCompiledActorMatchers(actorsState.blocked, "blk");
    const onActorPage = /^\/actors\//.test(location.pathname);

    let hiddenLibCount = 0;
    let hiddenBlkCount = 0;

    for (const card of cards) {
      if (card.closest(".dbemby-overlay")) continue;
      const info = getCardContext(card);
      const cached = info ? getCachedPlayRecord(info.code) : null;
      let inLib = false;
      if (cached) {
        inLib = Boolean(cached.found && cached.record);
      } else if (info && info.code) {
        // Cache expired (>2m): preserve existing UI in-library state so hidden cards never pop back in,
        // and silently re-queue a batched lookup to refresh smoothly!
        inLib = Boolean(card.querySelector(".dbemby-card-btn.is-in-library"));
        if (typeof scheduleBatchPlayLookup === "function") scheduleBatchPlayLookup(info.code);
      }
      const hideByLib = Boolean(c.listHideInLibrary) && inLib;
      card.classList.toggle("dbemby-card-hidden-lib", hideByLib);
      if (hideByLib) hiddenLibCount += 1;

      let actorText = "";
      let explicitActors = "";
      if (blkMatchers.length || favMatchers.length) {
        // Separate explicit actor links from original title text (stripping movie code & translated Chinese span to prevent false positives!).
        explicitActors = [...card.querySelectorAll('a[href*="/actors/"]')].map((a) => String(a.textContent || "").trim()).filter(Boolean).join(" | ");
        const titleEl = card.querySelector(".video-title");
        const rawTitleOnly = titleEl?.dataset?.dbembyOrigTitle
          || titleEl?.querySelector(".dbemby-orig-title-span")?.textContent
          || extractTranslatableTitle(titleEl?.textContent || "", info?.code || "")
          || "";
        const boxTitle = extractTranslatableTitle(card.querySelector("a.box")?.getAttribute("title") || "", info?.code || "");
        actorText = [rawTitleOnly, boxTitle].filter(Boolean).join(" ");
      }

      const matchedBlk = blkMatchers.length ? matchCompiledActorsInText(actorText, blkMatchers, explicitActors) : "";
      const hideByBlk = !onActorPage && Boolean(c.listHideBlockedActors) && Boolean(matchedBlk);
      card.classList.toggle("dbemby-card-hidden-blocked", hideByBlk);
      if (hideByBlk) hiddenBlkCount += 1;

      const matchedFav = !hideByBlk && favMatchers.length ? matchCompiledActorsInText(actorText, favMatchers, explicitActors) : "";
      card.classList.toggle("dbemby-card-has-fav", Boolean(matchedFav));
      const cover = card.querySelector(".cover, .item-image, a.box");
      let favBadge = cover ? cover.querySelector(".dbemby-fav-actor-badge") : null;
      if (matchedFav && cover) {
        if (!favBadge) {
          favBadge = document.createElement("span");
          favBadge.className = "dbemby-fav-actor-badge";
          if (!cover.classList.contains("cover")) cover.classList.add("dbemby-rel-host");
          cover.append(favBadge);
        }
        if (favBadge.dataset.actor !== matchedFav) {
          favBadge.dataset.actor = matchedFav;
          favBadge.innerHTML = `${UI_ICONS.star}<span>${escapeHtml(matchedFav)}</span>`;
          favBadge.title = `收藏演员：${matchedFav}`;
        }
      } else if (favBadge) {
        favBadge.remove();
      }
    }

    const hideBtn = document.querySelector("#dbemby-list-dock .dbemby-hide-lib-btn");
    const hideLbl = document.querySelector("#dbemby-list-dock .dbemby-hide-lib-label");
    if (hideBtn && hideLbl) {
      hideBtn.classList.toggle("is-primary", Boolean(c.listHideInLibrary));
      hideLbl.textContent = c.listHideInLibrary
        ? `已隐藏 ${hiddenLibCount} 部`
        : "隐藏已入库";
      hideBtn.title = hiddenBlkCount > 0
        ? `隐藏已入库影片（当前另已屏蔽 ${hiddenBlkCount} 部屏蔽演员作品）`
        : "一键切换：隐藏已入库影片（仅看未入库新片）";
    }
  }

  // ---- HD Cover Hover Preview (GPU translate3d + rAF batching + zero layout thrashing) ----
  let coverHoverBound = false;
  let coverHoverBox = null;
  let coverHoverTimer = null;
  let coverHoverAnchor = null;
  let coverHoverPointer = { x: 0, y: 0 };
  let coverHoverMoveRaf = 0;
  let coverHoverSize = { w: 0, h: 0 };
  let coverHoverSeq = 0;

  function ensureCoverHoverEl() {
    if (coverHoverBox && coverHoverBox.isConnected) return coverHoverBox;
    injectStyles();
    coverHoverBox = document.createElement("div");
    coverHoverBox.className = "dbemby-cover-hover-preview";
    coverHoverBox.hidden = true;
    coverHoverBox.innerHTML = '<img alt="" referrerpolicy="no-referrer" decoding="async" /><div class="dbemby-cover-hover-caption"><span class="dbemby-cover-hover-code"></span><span class="dbemby-cover-hover-title"></span></div>';
    document.body.append(coverHoverBox);
    return coverHoverBox;
  }

  function measureCoverHoverSize() {
    if (!coverHoverBox || coverHoverBox.hidden) return;
    const rect = coverHoverBox.getBoundingClientRect();
    if (rect.width > 0 && rect.height > 0) {
      coverHoverSize = { w: rect.width, h: rect.height };
    }
  }

  function positionCoverHoverBox(x, y, remeasure = false) {
    if (!coverHoverBox || coverHoverBox.hidden) return;
    const vw = window.innerWidth || 1280;
    const vh = window.innerHeight || 800;
    if (remeasure || !coverHoverSize.w || !coverHoverSize.h) {
      measureCoverHoverSize();
    }
    const bw = coverHoverSize.w || Math.min(540, vw * 0.44);
    const bh = coverHoverSize.h || Math.min(390, vh * 0.6);
    const gap = 20;
    let left = x + gap;
    if (left + bw > vw - 12) {
      left = x - bw - gap;
    }
    if (left < 12) left = Math.max(12, vw - bw - 12);
    let top = y - bh * 0.45;
    if (top + bh > vh - 12) top = vh - bh - 12;
    if (top < 12) top = 12;
    coverHoverBox.style.transform = `translate3d(${Math.round(left)}px, ${Math.round(top)}px, 0)`;
  }

  function hideCoverHoverPreview() {
    coverHoverSeq += 1;
    clearTimeout(coverHoverTimer);
    coverHoverTimer = null;
    if (coverHoverMoveRaf) {
      cancelAnimationFrame(coverHoverMoveRaf);
      coverHoverMoveRaf = 0;
    }
    coverHoverAnchor = null;
    if (coverHoverBox) coverHoverBox.hidden = true;
  }

  function ensureCoverHoverPreviewBound() {
    if (coverHoverBound) return;
    coverHoverBound = true;
    document.addEventListener("mouseover", (e) => {
      if (getMovieId()) return;
      const target = e.target;
      if (!target || typeof target.closest !== "function") return;
      const cfg = getConfig();
      if (!cfg.listCoverHoverPreview) return;
      const isImmersive = Boolean(cfg.listImmersiveMode) && document.documentElement.classList.contains("dbemby-immersive");
      if (target.closest(".dbemby-overlay, #dbemby-layout-popover, #dbemby-list-dock, .section > .container > .toolbar")) {
        hideCoverHoverPreview();
        return;
      }
      if (!isImmersive && target.closest(".dbemby-card-actions, .dbemby-lib-badge")) {
        hideCoverHoverPreview();
        return;
      }
      const cover = isImmersive
        ? target.closest(".movie-list .item, .movies .item, .grid .item")
        : target.closest(".movie-list .item .cover, .movies .item .cover, .grid .item .cover");
      if (!cover) return;
      if (coverHoverAnchor === cover) return;
      hideCoverHoverPreview();
      const img = cover.querySelector(".cover img, img");
      const rawSrc = img ? String(img.getAttribute("src") || img.getAttribute("data-src") || "").trim() : "";
      if (!rawSrc) return;
      coverHoverAnchor = cover;
      coverHoverPointer = { x: e.clientX, y: e.clientY };
      const card = cover.classList.contains("item") ? cover : cover.closest(".item");
      const info = card ? getCardContext(card) : null;
      const titleText = card?.querySelector(".video-title")?.textContent?.trim() || "";
      const mySeq = ++coverHoverSeq;
      coverHoverTimer = setTimeout(() => {
        const live = getConfig();
        if (mySeq !== coverHoverSeq || coverHoverAnchor !== cover || !cover.isConnected || !live.listCoverHoverPreview) return;
        const hdSrc = rawSrc.replace(/\/thumbs\//i, "/covers/");
        const showPreviewWithSrc = (finalSrc) => {
          if (mySeq !== coverHoverSeq || coverHoverAnchor !== cover || !cover.isConnected) return;
          const box = ensureCoverHoverEl();
          const pvImg = box.querySelector("img");
          pvImg.onerror = null;
          pvImg.onload = () => {
            if (mySeq !== coverHoverSeq) return;
            positionCoverHoverBox(coverHoverPointer.x, coverHoverPointer.y, true);
          };
          pvImg.setAttribute("src", finalSrc);
          box.querySelector(".dbemby-cover-hover-code").textContent = info?.code || "";
          box.querySelector(".dbemby-cover-hover-title").textContent = extractTranslatableTitle(titleText, info?.code || "") || titleText;
          box.hidden = false;
          positionCoverHoverBox(coverHoverPointer.x, coverHoverPointer.y, true);
        };
        // Preload off-screen to avoid flashing the previous movie's cover while switching fast.
        const pre = new Image();
        pre.referrerPolicy = "no-referrer";
        pre.onload = () => showPreviewWithSrc(hdSrc);
        pre.onerror = () => showPreviewWithSrc(rawSrc);
        pre.src = hdSrc;
      }, isImmersive ? 160 : 250);
    }, true);

    document.addEventListener("mousemove", (e) => {
      if (!coverHoverAnchor) return;
      coverHoverPointer = { x: e.clientX, y: e.clientY };
      if (!coverHoverBox || coverHoverBox.hidden || coverHoverMoveRaf) return;
      coverHoverMoveRaf = requestAnimationFrame(() => {
        coverHoverMoveRaf = 0;
        positionCoverHoverBox(coverHoverPointer.x, coverHoverPointer.y, false);
      });
    }, { passive: true });

    document.addEventListener("mouseout", (e) => {
      if (!coverHoverAnchor) return;
      const rel = e.relatedTarget;
      if (rel && coverHoverAnchor.contains(rel)) return;
      hideCoverHoverPreview();
    }, true);

    window.addEventListener("scroll", hideCoverHoverPreview, { passive: true });
    document.addEventListener("pointerdown", hideCoverHoverPreview, true);
    document.addEventListener("keydown", (e) => {
      if (e.key === "Escape") hideCoverHoverPreview();
    });
  }

  // ---------------------------------------------------------------------------
  // v1.3.0: Detail Page Actress Quick Profile Strip & Interactive Popover Card
  // ---------------------------------------------------------------------------
  const actorProfileCache = new Map();
  let detailActorState = { code: "", releaseDate: "", entries: [] };
  let actorPopoverEl = null;
  let actorPopoverDocBound = false;

  function getDetailReleaseDate() {
    const blocks = document.querySelectorAll(".movie-panel-info .panel-block");
    for (const blk of blocks) {
      const txt = blk.textContent || "";
      if (/日期|Date|發行/i.test(txt)) {
        const m = txt.match(/(\d{4}-\d{2}-\d{2})/);
        if (m) return m[1];
      }
    }
    return "";
  }

  function extractDetailFemaleActors() {
    const blocks = [...document.querySelectorAll(".movie-panel-info .panel-block")];
    let actorBlock = blocks.find((b) => /演員|演员|Actor/i.test(b.querySelector("strong")?.textContent || ""));
    if (!actorBlock) {
      actorBlock = blocks.find((b) => b.querySelector('a[href*="/actors/"]'));
    }
    if (!actorBlock) return { block: null, actors: [] };

    const links = [...actorBlock.querySelectorAll('a[href*="/actors/"]')];
    const female = [];
    const fallback = [];
    const seen = new Set();
    for (const a of links) {
      const name = String(a.textContent || "").trim();
      if (!name || seen.has(name)) continue;
      seen.add(name);
      const href = a.getAttribute("href") || "";
      const idMatch = href.match(/\/actors\/([^/?#]+)/);
      let javdbId = "";
      if (idMatch) {
        try {
          javdbId = decodeURIComponent(idMatch[1]);
        } catch (_) {
          javdbId = idMatch[1];
        }
      }
      const next = a.nextElementSibling;
      const nextCls = next ? String(next.className || "") : "";
      const nextTxt = next ? String(next.textContent || "") : "";
      const isMale = a.classList.contains("actor-male") || /\bmale\b/.test(nextCls) || nextTxt.includes("♂");
      const isFemale = a.classList.contains("actor-female") || /\bfemale\b/.test(nextCls) || nextTxt.includes("♀");
      const item = { name, javdbId, href, linkEl: a };
      if (isFemale) female.push(item);
      else if (!isMale) fallback.push(item);
    }
    return {
      block: actorBlock,
      actors: (female.length ? female : fallback).slice(0, 8),
    };
  }

  function ensureActorPopover() {
    if (actorPopoverEl && actorPopoverEl.isConnected) return actorPopoverEl;
    injectStyles();
    actorPopoverEl = document.createElement("div");
    actorPopoverEl.className = "dbemby-actor-popover";
    actorPopoverEl.hidden = true;
    document.body.append(actorPopoverEl);
    if (!actorPopoverDocBound) {
      actorPopoverDocBound = true;
      document.addEventListener("click", (e) => {
        if (!actorPopoverEl || actorPopoverEl.hidden) return;
        if (actorPopoverEl.contains(e.target)) return;
        if (e.target && typeof e.target.closest === "function" && e.target.closest(".dbemby-actor-chip")) return;
        actorPopoverEl.hidden = true;
      });
      document.addEventListener("keydown", (e) => {
        if (e.key === "Escape" && actorPopoverEl) actorPopoverEl.hidden = true;
      });
    }
    return actorPopoverEl;
  }

  function positionActorPopover(anchorEl) {
    if (!actorPopoverEl || actorPopoverEl.hidden || !anchorEl) return;
    const rect = anchorEl.getBoundingClientRect();
    const vw = window.innerWidth || 1280;
    const vh = window.innerHeight || 800;
    const pw = actorPopoverEl.offsetWidth || 340;
    const ph = actorPopoverEl.offsetHeight || 220;
    let left = rect.left;
    if (left + pw > vw - 14) left = vw - pw - 14;
    if (left < 14) left = 14;
    let top = rect.bottom + 8;
    if (top + ph > vh - 14) top = rect.top - ph - 8;
    if (top < 14) top = 14;
    actorPopoverEl.style.left = `${Math.round(left)}px`;
    actorPopoverEl.style.top = `${Math.round(top)}px`;
  }

  let actorPopoverReqSeq = 0;

  async function openActorProfilePopover(entry, anchorEl, forceRefresh = false) {
    const pop = ensureActorPopover();
    const name = entry.name;
    const releaseDate = detailActorState.releaseDate || "";
    const mySeq = ++actorPopoverReqSeq;

    const renderContent = (prof, loading = false) => {
      const isFav = actorsState.favorites.has(name);
      const isBlk = actorsState.blocked.has(name);
      const liveAge = prof?.birthday ? computeAgeAtDate(prof.birthday) : (prof?.age || 0);
      const relAge = (prof?.birthday && releaseDate) ? computeAgeAtDate(prof.birthday, releaseDate) : 0;

      pop.innerHTML = "";
      const top = document.createElement("div");
      top.className = "dbemby-ap-top";
      if (prof?.avatar) {
        const av = document.createElement("img");
        av.className = "dbemby-ap-avatar";
        av.src = prof.avatar;
        av.alt = name;
        av.referrerPolicy = "no-referrer";
        av.onerror = () => av.remove();
        top.append(av);
      }
      const info = document.createElement("div");
      info.className = "dbemby-ap-info";
      const head = document.createElement("div");
      head.className = "dbemby-ap-head";
      const nm = document.createElement("div");
      nm.className = "dbemby-ap-name";
      nm.textContent = name;
      const closeBtn = document.createElement("button");
      closeBtn.type = "button";
      closeBtn.className = "dbemby-ap-close";
      closeBtn.innerHTML = UI_ICONS.close;
      closeBtn.addEventListener("click", () => { pop.hidden = true; });
      head.append(nm, closeBtn);
      info.append(head);

      if (loading) {
        const ld = document.createElement("div");
        ld.style.fontSize = "12px";
        ld.style.color = "var(--dbemby-muted-fg)";
        ld.textContent = "正在查询 AVBase 演员百科资料…";
        info.append(ld);
      } else if (prof && prof.found) {
        const grid = document.createElement("div");
        grid.className = "dbemby-ap-grid";
        const rows = [];
        if (prof.birthday) {
          let ageNote = liveAge ? `（现 ${liveAge} 岁` : "";
          if (relAge && relAge !== liveAge) ageNote += ageNote ? ` / 本作发行时 ${relAge} 岁）` : `（本作发行时 ${relAge} 岁）`;
          else if (ageNote) ageNote += "）";
          rows.push(["出生日期", `${prof.birthday}${ageNote}`]);
        }
        if (prof.height) rows.push(["身高", prof.height]);
        if (prof.measurements) rows.push(["三围", prof.measurements]);
        if (prof.birthplace) rows.push(["出身地", prof.birthplace]);
        if (prof.bloodType) rows.push(["血型", prof.bloodType]);
        if (prof.hobby) rows.push(["兴趣", prof.hobby]);
        for (const [k, v] of rows) {
          const ke = document.createElement("span");
          ke.className = "dbemby-ap-k";
          ke.textContent = k;
          const ve = document.createElement("span");
          ve.className = "dbemby-ap-v";
          ve.textContent = v;
          grid.append(ke, ve);
        }
        info.append(grid);
      } else {
        const empty = document.createElement("div");
        empty.style.fontSize = "12px";
        empty.style.color = "var(--dbemby-muted-fg)";
        empty.textContent = "暂未在 AVBase 找到该演员的详细资料，仍可收藏或屏蔽此演员。";
        info.append(empty);
      }
      top.append(info);

      const acts = document.createElement("div");
      acts.className = "dbemby-ap-actions";

      const favBtn = document.createElement("button");
      favBtn.type = "button";
      favBtn.className = `dbemby-ap-btn${isFav ? " is-fav-on" : ""}`;
      favBtn.innerHTML = `${UI_ICONS.star}<span>${isFav ? "已收藏" : "收藏演员"}</span>`;
      favBtn.addEventListener("click", async () => {
        favBtn.disabled = true;
        try {
          if (actorsState.favorites.has(name)) {
            await deleteActorFromServer(name);
            showToast(`已取消收藏：${name}`);
          } else {
            await upsertActorToServer({ name, kind: "favorite", javdbId: entry.javdbId, avatar: prof?.avatar || "" });
            showToast(`已收藏演员：${name}（列表页将金色高亮）`);
          }
          renderContent(actorProfileCache.get(name) || prof, false);
        } catch (err) {
          showToast(err.status === 401 ? "需要配置 API Token 才能保存演员名单" : `操作失败：${err.message || err}`, "error");
        } finally {
          favBtn.disabled = false;
        }
      });

      const blkBtn = document.createElement("button");
      blkBtn.type = "button";
      blkBtn.className = `dbemby-ap-btn${isBlk ? " is-blk-on" : ""}`;
      blkBtn.innerHTML = `${UI_ICONS.ban}<span>${isBlk ? "已屏蔽" : "屏蔽演员"}</span>`;
      blkBtn.addEventListener("click", async () => {
        blkBtn.disabled = true;
        try {
          if (actorsState.blocked.has(name)) {
            await deleteActorFromServer(name);
            showToast(`已解除屏蔽：${name}`);
          } else {
            await upsertActorToServer({ name, kind: "blocked", javdbId: entry.javdbId, avatar: prof?.avatar || "" });
            showToast(`已屏蔽演员：${name}（列表页将自动隐藏）`);
          }
          renderContent(actorProfileCache.get(name) || prof, false);
        } catch (err) {
          showToast(err.status === 401 ? "需要配置 API Token 才能保存演员名单" : `操作失败：${err.message || err}`, "error");
        } finally {
          blkBtn.disabled = false;
        }
      });

      acts.append(favBtn, blkBtn);
      if (prof?.sourceUrl && isSafeHttpOrRelativeUrl(prof.sourceUrl, { allowRelative: false })) {
        const ext = document.createElement("a");
        ext.className = "dbemby-ap-btn";
        ext.href = prof.sourceUrl;
        ext.target = "_blank";
        ext.rel = "noopener noreferrer";
        ext.innerHTML = `${UI_ICONS.external}<span>AVBase</span>`;
        acts.append(ext);
      }
      if (!loading) {
        const refBtn = document.createElement("button");
        refBtn.type = "button";
        refBtn.className = "dbemby-ap-btn";
        refBtn.title = "强制刷新百科资料";
        refBtn.innerHTML = UI_ICONS.refresh;
        refBtn.addEventListener("click", () => openActorProfilePopover(entry, anchorEl, true));
        acts.append(refBtn);
      }

      pop.append(top, acts);
      pop.hidden = false;
      positionActorPopover(anchorEl);
    };

    const cached = !forceRefresh ? actorProfileCache.get(name) : null;
    if (cached) {
      renderContent(cached, false);
      return;
    }
    renderContent(null, true);
    const cfg = getConfig();
    if (!cfg.serverUrl) {
      renderContent({ name, found: false }, false);
      return;
    }
    try {
      const data = await dbembyServerJson(
        cfg.serverUrl,
        cfg.token,
        `/api/actor/profile?name=${encodeURIComponent(name)}${forceRefresh ? "&refresh=1" : ""}`,
        { timeout: 14000 },
      );
      const prof = data.profile || { name, found: false };
      actorProfileCache.set(name, prof);
      renderDetailActorChip(entry, prof);
      if (mySeq === actorPopoverReqSeq && !pop.hidden) renderContent(prof, false);
    } catch (_) {
      if (mySeq === actorPopoverReqSeq && !pop.hidden) renderContent({ name, found: false }, false);
    }
  }

  function renderDetailActorChip(entry, prof = null) {
    const chip = entry.chipEl;
    if (!chip || !chip.isConnected) return;
    const isFav = actorsState.favorites.has(entry.name);
    const isBlk = actorsState.blocked.has(entry.name);
    chip.classList.toggle("is-favorite", isFav);
    chip.classList.toggle("is-blocked", isBlk);
    if (entry.linkEl && entry.linkEl.isConnected) {
      entry.linkEl.classList.toggle("dbemby-actor-link-fav", isFav);
      entry.linkEl.classList.toggle("dbemby-actor-link-blocked", isBlk);
    }

    const parts = [];
    if (prof && prof.found) {
      const liveAge = prof.birthday ? computeAgeAtDate(prof.birthday) : (prof.age || 0);
      const relAge = (prof.birthday && detailActorState.releaseDate) ? computeAgeAtDate(prof.birthday, detailActorState.releaseDate) : 0;
      if (relAge && liveAge && relAge !== liveAge) parts.push(`${relAge}→${liveAge}岁`);
      else if (liveAge) parts.push(`${liveAge}岁`);
      if (prof.height) parts.push(prof.height.replace(/\s+/g, ""));
      if (prof.measurements) parts.push(prof.measurements);
    }
    const avatarUrl = prof?.avatar && isSafeHttpOrRelativeUrl(prof.avatar, { allowRelative: false }) ? prof.avatar : "";
    const sig = `${isFav ? 1 : 0}|${isBlk ? 1 : 0}|${parts.join(",")}|${avatarUrl}`;
    if (chip.dataset.renderSig === sig) return;
    chip.dataset.renderSig = sig;

    const statusPrefix = isFav ? "★ " : isBlk ? "⊘ " : "";
    const avatarHtml = avatarUrl
      ? `<img class="dbemby-actor-avatar-sm" src="${escapeHtml(avatarUrl)}" alt="" referrerpolicy="no-referrer" />`
      : `<span class="dbemby-actor-avatar-fallback">${escapeHtml(entry.name.slice(0, 1))}</span>`;
    chip.innerHTML = `${avatarHtml}<span class="dbemby-actor-chip-name">${escapeHtml(statusPrefix + entry.name)}</span>${parts.length ? `<span class="dbemby-actor-chip-meta">${escapeHtml(parts.join(" · "))}</span>` : ""}`;
    const img = chip.querySelector("img");
    if (img) {
      img.addEventListener("error", () => img.remove(), { once: true });
    }
  }

  function refreshDetailActorBadges() {
    for (const entry of detailActorState.entries) {
      renderDetailActorChip(entry, actorProfileCache.get(entry.name) || null);
    }
  }

  async function syncDetailActors() {
    const movieId = getMovieId();
    if (!movieId) {
      detailActorState = { code: "", releaseDate: "", entries: [] };
      if (actorPopoverEl) actorPopoverEl.hidden = true;
      return;
    }
    const code = getPageCode() || movieId;
    const { block, actors } = extractDetailFemaleActors();
    if (!block || !actors.length) return;
    let strip = block.querySelector(".dbemby-actor-strip");
    if (strip && strip.dataset.code === code) {
      refreshDetailActorBadges();
      return;
    }
    if (strip) strip.remove();
    injectStyles();

    const releaseDate = getDetailReleaseDate();
    strip = document.createElement("div");
    strip.className = "dbemby-actor-strip";
    strip.dataset.code = code;

    const entries = [];
    for (const a of actors) {
      const chip = document.createElement("button");
      chip.type = "button";
      chip.className = "dbemby-actor-chip";
      chip.title = `点击查看 ${a.name} 完整百科资料 · 收藏 / 屏蔽`;
      const entry = { ...a, chipEl: chip };
      chip.addEventListener("click", (ev) => {
        ev.preventDefault();
        ev.stopPropagation();
        openActorProfilePopover(entry, chip, false);
      });
      entries.push(entry);
      renderDetailActorChip(entry, actorProfileCache.get(a.name) || null);
      strip.append(chip);
    }
    block.append(strip);
    detailActorState = { code, releaseDate, entries };

    const cfg = getConfig();
    if (!cfg.serverUrl) return;
    const missing = entries.map((e) => e.name).filter((n) => !actorProfileCache.has(n));
    if (!missing.length) return;
    try {
      const data = await dbembyServerJson(cfg.serverUrl, cfg.token, "/api/actor/profiles", {
        method: "POST",
        body: { names: missing },
        timeout: 15000,
      });
      const profiles = data.profiles || {};
      for (const entry of entries) {
        if (profiles[entry.name]) {
          actorProfileCache.set(entry.name, profiles[entry.name]);
          renderDetailActorChip(entry, profiles[entry.name]);
        }
      }
    } catch (_) {
      // keep clickable chips even if profile fetch fails
    }
  }

  // ---------------------------------------------------------------------------
  // v1.4.0: Silently merge JavDB detail tags/actors/cover into LE work_metadata
  // ---------------------------------------------------------------------------
  const syncedJavdbMetaCodes = new Set();

  function collectJavdbDetailMetadata() {
    const movieId = getMovieId();
    const code = getPageCode();
    if (!movieId || !code) return null;
    const blocks = [...document.querySelectorAll(".movie-panel-info .panel-block")];
    const tags = [];
    let maker = "";
    let series = "";
    let releaseDate = getDetailReleaseDate();
    for (const blk of blocks) {
      const label = String(blk.querySelector("strong")?.textContent || "").trim();
      if (/類別|类别|Tags|Genre/i.test(label)) {
        for (const a of blk.querySelectorAll("a")) {
          const t = String(a.textContent || "").trim();
          if (t && !tags.includes(t)) tags.push(t);
        }
      } else if (/片商|發行|发行|Maker/i.test(label) && !maker) {
        maker = String(blk.querySelector("a")?.textContent || "").trim();
      } else if (/系列|Series/i.test(label) && !series) {
        series = String(blk.querySelector("a")?.textContent || "").trim();
      }
    }
    const { actors: femaleActors } = extractDetailFemaleActors();
    const actors = femaleActors.map((a) => a.name).filter(Boolean);
    const titleEl = document.querySelector(".video-detail .title.is-4 .current-title, h2.title .current-title, .video-detail .title");
    const rawTitle = extractTranslatableTitle(titleEl?.textContent || "", code);
    const coverImg = document.querySelector(".column-video-cover img.video-cover, .video-meta-panel img.video-cover, .video-cover");
    const coverUrl = String(coverImg?.getAttribute("src") || "").trim();
    return {
      code,
      javdbId: movieId,
      title: rawTitle,
      coverUrl,
      releaseDate,
      maker,
      series,
      actors,
      tags,
    };
  }

  function syncDetailMetadataToServer() {
    const cfg = getConfig();
    if (!cfg.serverUrl || !cfg.token) return;
    const payload = collectJavdbDetailMetadata();
    if (!payload || !payload.code) return;
    if (!payload.tags.length && !payload.actors.length && !payload.coverUrl) return;
    if (syncedJavdbMetaCodes.has(payload.code)) return;
    syncedJavdbMetaCodes.add(payload.code);
    dbembyServerJson(cfg.serverUrl, cfg.token, "/api/library/metadata/merge", {
      method: "POST",
      body: payload,
      timeout: 8000,
    }).catch(() => {
      syncedJavdbMetaCodes.delete(payload.code);
    });
  }

  if (typeof window !== "undefined" && window.__DBEMBY_JAVDB_HELPER__) return;
  if (typeof window !== "undefined") window.__DBEMBY_JAVDB_HELPER__ = true;

  hydrateActorsCache();
  if (applyListReleaseSort(null, true)) return;

  injectStyles();
  ensureCoverHoverPreviewBound();
  if (typeof GM_registerMenuCommand === "function") {
    GM_registerMenuCommand("JavDB 助手设置", openSettingsModal);
  }
  function refreshPageUi() {
    applyListReleaseSort(null, false);
    fixJavdbMissingTranslations(document);
    ensureDock();
    applyListCardLayout();
    ensureListLayoutDock();
    syncCardNewTab();
    ensureCardActions();
    syncListFiltersAndActors();
    syncDetailActors();
    syncDetailMetadataToServer();
    ensureNativeMagnetActions();
    ensureMagnetAggregatorPanel();
    syncTitleTranslations(false);
    syncPushTrayDockOffset();
  }
  let uiRefreshTimer = null;
  function scheduleRefreshPageUi() {
    if (uiRefreshTimer) return;
    uiRefreshTimer = setTimeout(() => {
      uiRefreshTimer = null;
      refreshPageUi();
    }, 150);
  }
  refreshPageUi();
  setTimeout(() => fixJavdbMissingTranslations(document), 180);
  setTimeout(() => fixJavdbMissingTranslations(document), 700);
  syncActorsFromServer(false);
  initPushQueuePersistence();
  if (typeof MutationObserver === "function" && document.body) {
    const observer = new MutationObserver((mutations) => {
      for (const m of mutations) {
        if (!m.addedNodes || !m.addedNodes.length) continue;
        // Ignore mutations inside our own injected containers so script innerHTML updates never self-trigger!
        if (m.target instanceof Element && m.target.closest('[id^="dbemby-"], [class*="dbemby-"]')) continue;
        for (const node of m.addedNodes) {
          if (node.nodeType !== 1) continue;
          const id = node.id || "";
          const cls = typeof node.className === "string" ? node.className : "";
          if (id.startsWith("dbemby-") || cls.includes("dbemby-")) continue;
          scheduleRefreshPageUi();
          return;
        }
      }
    });
    observer.observe(document.body, { childList: true, subtree: true });
  }
  // Gentle foreground-only fallback tick (skips hidden background tabs completely to keep idle CPU at 0%).
  setInterval(() => {
    if (!document.hidden) refreshPageUi();
  }, 12000);
  document.addEventListener("visibilitychange", () => {
    if (!document.hidden) scheduleRefreshPageUi();
  });
  window.addEventListener("popstate", refreshPageUi);
  document.addEventListener("turbo:load", refreshPageUi);
  document.addEventListener("pjax:end", refreshPageUi);
})();
