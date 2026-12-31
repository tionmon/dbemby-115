import fs from "node:fs";
import path from "node:path";
import vm from "node:vm";
import { fileURLToPath } from "node:url";

const here = path.dirname(fileURLToPath(import.meta.url));
const source = fs.readFileSync(path.join(here, "javdb-helper.user.js"), "utf8");
const logicStart = source.indexOf("// ==== DBEMBY_PURE_LOGIC_START ====");
const uiStart = source.indexOf("// UI base and players");
if (logicStart < 0 || uiStart < 0) throw new Error("source markers not found");

let requestLog = [];
let mockHandler = null;
const store = new Map([
  ["dbemby_server_url", "http://192.168.1.164:11513"],
]);

async function gmRequest(opts) {
  requestLog.push(opts);
  if (mockHandler) return mockHandler(opts);
  throw new Error("unexpected network call");
}

const sandbox = {
  GM_getValue: (k, d) => (store.has(k) ? store.get(k) : d),
  GM_setValue: (k, v) => store.set(k, v),
  GM_xmlhttpRequest: (details) => {
    gmRequest(details)
      .then((res) => details.onload(res))
      .catch((err) => details.onerror(err));
  },
  TextEncoder,
  btoa,
  URL,
  URLSearchParams,
  setTimeout,
  clearTimeout,
  console,
};
vm.createContext(sandbox);
vm.runInContext(
  `${source.slice(logicStart, uiStart)}\nthis.api = { resolveFanzaTrailer, clearTrailerRuntimeCache, getConfig, saveConfig };`,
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

// 1. Primary path calls dbemby-115 /api/trailer and caches in RAM
requestLog = [];
mockHandler = async ({ url }) => {
  if (url.includes("/api/trailer?code=JUR-963")) {
    return {
      status: 200,
      responseText: JSON.stringify({
        ok: true,
        code: "JUR-963",
        contentId: "jur00963",
        contentType: "TWO_DIMENSION",
        isVr: false,
        rawUrl: "https://cc3001.dmm.co.jp/pv/jur00963.mp4",
        url: "https://cc3001.dmm.co.jp/pv/jur00963.mp4",
        proxiedVideo: false,
        cacheHit: "db",
      }),
    };
  }
  return { status: 404, responseText: JSON.stringify({ ok: false, error: "not found" }) };
};

const r1 = await api.resolveFanzaTrailer("JUR-963");
check("primary server path returns video url", r1.url === "https://cc3001.dmm.co.jp/pv/jur00963.mp4" && !r1.isVR);
check("primary server path uses 1 request", requestLog.length === 1);
const r2 = await api.resolveFanzaTrailer("JUR-963");
check("RAM cache hit makes 0 extra requests", r2.url === r1.url && requestLog.length === 1);

// 2. HTTP 404 from dbemby-115 stops cleanly (does NOT double-query DMM!)
api.clearTrailerRuntimeCache();
requestLog = [];
mockHandler = async () => ({
  status: 404,
  responseText: JSON.stringify({ ok: false, error: "没有找到 NONE-999 的 FANZA 预告" }),
});
let err404 = null;
try {
  await api.resolveFanzaTrailer("NONE-999");
} catch (e) {
  err404 = e;
}
check("404 stops without direct fallback", Boolean(err404) && requestLog.length === 1, String(requestLog.length));

// 3. When dbemby-115 is unreachable (network error), smoothly falls back to 1-RTT direct DMM GraphQL!
api.clearTrailerRuntimeCache();
requestLog = [];
mockHandler = async ({ url }) => {
  if (url.startsWith("http://192.168.1.164:11513")) {
    throw new Error("connection refused");
  }
  if (url === "https://api.video.dmm.co.jp/graphql") {
    return {
      status: 200,
      responseText: JSON.stringify({
        data: {
          c0: null,
          c1: {
            id: "1stars00804",
            makerContentId: "STARS-804",
            contentType: "VR",
            sampleVRMovie: { highestMovieUrl: "https://cc3001.dmm.co.jp/pv/stars00804vr.mp4" },
          },
        },
      }),
    };
  }
  throw new Error("unexpected url " + url);
};
const r3 = await api.resolveFanzaTrailer("STARS-804");
check("network-error fallback succeeds via 1-RTT DMM", r3.url === "https://cc3001.dmm.co.jp/pv/stars00804vr.mp4" && r3.isVR === true);
check("fallback made 2 calls (1 server fail + 1 DMM)", requestLog.length === 2, String(requestLog.length));

console.log(`Passed ${passed}, failed ${failed}`);
if (failed > 0) process.exit(1);
