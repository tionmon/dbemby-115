import fs from "node:fs";
import path from "node:path";
import vm from "node:vm";
import { fileURLToPath } from "node:url";

const here = path.dirname(fileURLToPath(import.meta.url));
const source = fs.readFileSync(path.join(here, "javdb-helper.user.js"), "utf8");
const logicStart = source.indexOf("// ==== DBEMBY_PURE_LOGIC_START ====");
const logicEnd = source.indexOf("// ==== DBEMBY_PURE_LOGIC_END ====");
const networkStart = source.indexOf("const DEFAULT_CONFIG =");
const networkEnd = source.indexOf("// FANZA trailer resolver");
if (logicStart < 0 || logicEnd < 0 || networkStart < 0 || networkEnd < 0) {
  throw new Error("source markers not found");
}

let gmRequestImpl = null;
const sandbox = {
  console,
  setTimeout,
  clearTimeout,
  GM_getValue: (_k, d) => d,
  GM_setValue: () => {},
  GM_xmlhttpRequest(details) {
    if (!gmRequestImpl) throw new Error("gmRequestImpl not set");
    gmRequestImpl(details);
  },
};
vm.createContext(sandbox);
vm.runInContext(
  `${source.slice(logicStart, logicEnd)}\n${source.slice(networkStart, networkEnd)}\nthis.api = { MCPClient, LiteTools, applyDirectPlan, run115Push, deleteFolderSafeWithRetry, preheat115Push, getSharedMcpClient, resetSharedMcpState, selectFiles, buildPlayerLaunchUrl, lookupPlayMedia, batchLookupPlayMedia, upsertPlayMedia, getCachedPlayRecord, clearPlayIndexCache, playIndexListeners };`,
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

const GB = 1024 ** 3;
const MB = 1024 ** 2;

function makeFsHarness({ failDirDeleteFirstN = 0, failDirDeleteAlways = false, initialTargetItems = [] } = {}) {
  const targetCid = "target-dir";
  const dirs = new Set(["0", "nsfw", "dbemby", "T", targetCid]);
  const children = new Map([
    ["0", [{ id: "nsfw", name: "nsfw", isDirectory: true }]],
    ["nsfw", [{ id: "dbemby", name: "dbemby", isDirectory: true }]],
    ["dbemby", [{ id: "T", name: "T", isDirectory: true }]],
    ["T", [{ id: targetCid, name: "TEST-001", isDirectory: true }]],
    [targetCid, initialTargetItems.map((item) => ({ ...item }))],
  ]);
  const calls = {
    createFolderPath: [],
    addOffline: [],
    getOfflineTasks: [],
    deleteOfflineTask: [],
    listFiles: [],
    listAllFiles: [],
    rename: [],
    batchRename: [],
    move: [],
    delete: [],
  };
  let failuresLeft = failDirDeleteFirstN;

  function listFiles(cid) {
    const id = String(cid);
    if (!dirs.has(id)) throw new Error("[70005] 文件不存在或已删除");
    return (children.get(id) || []).map((item) => ({ ...item, parentId: id }));
  }

  function listAll(cid) {
    const id = String(cid);
    if (!dirs.has(id)) throw new Error("[70005] 文件不存在或已删除");
    const out = [];
    const walk = (current) => {
      for (const item of children.get(current) || []) {
        if (dirs.has(item.id)) walk(item.id);
        else out.push({ ...item, parentId: current });
      }
    };
    walk(id);
    return out;
  }

  function removeTree(id) {
    const strId = String(id);
    for (const items of children.values()) {
      const idx = items.findIndex((item) => String(item.id) === strId);
      if (idx >= 0) items.splice(idx, 1);
    }
    if (dirs.has(strId)) {
      const sub = [...(children.get(strId) || [])];
      for (const child of sub) {
        if (dirs.has(child.id)) removeTree(child.id);
      }
      dirs.delete(strId);
      children.delete(strId);
    }
  }

  const fakeClient = {
    async callTool(name, args) {
      if (name === "delete_files") {
        const ids = (args.file_ids || []).map(String);
        calls.delete.push({ ids, parentId: args.parent_id ?? null });
        const deletingSubdir = ids.some((id) => dirs.has(id));
        if (deletingSubdir && (failDirDeleteAlways || failuresLeft > 0)) {
          if (!failDirDeleteAlways) failuresLeft -= 1;
          return {
            state: false,
            total: ids.length,
            batches: [{ batch: 1, count: ids.length, state: false, error: "[231011] 目录正在处理，请稍后重试" }],
            message: "部分文件删除失败，详见 batches",
          };
        }
        for (const id of ids) removeTree(id);
        return { state: true, total: ids.length, batches: [{ batch: 1, count: ids.length, state: true }] };
      }
      if (name === "batch_rename") {
        calls.batchRename.push(args.renames);
        for (const [id, newName] of Object.entries(args.renames || {})) {
          await tools.renameFile(id, newName);
        }
        return { state: true, success: Object.keys(args.renames || {}).length, failed: 0 };
      }
      throw new Error(`unexpected MCP tool ${name}`);
    },
  };
  const lite = new api.LiteTools(fakeClient);

  const tools = {
    createFolderPath: async (pid, folderPath) => {
      calls.createFolderPath.push({ pid: String(pid), path: String(folderPath) });
      return targetCid;
    },
    listFiles: async (cid) => {
      calls.listFiles.push(String(cid));
      return listFiles(cid);
    },
    listAllFiles: async (cid) => {
      calls.listAllFiles.push(String(cid));
      return listAll(cid);
    },
    getFileDetail: async (folderId) => {
      const id = String(folderId);
      if (!dirs.has(id)) return { error: "[70005] 文件不存在或已删除" };
      const entry = [...children.values()].flat().find((item) => String(item.id) === id);
      return { file_id: id, file_name: entry?.name || id };
    },
    renameFile: async (id, name) => {
      calls.rename.push({ id: String(id), name });
      for (const [pid, items] of children.entries()) {
        const item = items.find((entry) => String(entry.id) === String(id));
        if (item) {
          const conflict = items.find((entry) => String(entry.id) !== String(item.id) && entry.name === name);
          if (conflict) throw new Error(`重命名失败: 同名文件已存在 (${name} in ${pid})`);
          item.name = name;
          return;
        }
      }
      throw new Error(`未找到待改名文件 ${id}`);
    },
    batchRename: (renames) => lite.batchRename(renames),
    moveFiles: async (ids, toCid) => {
      calls.move.push({ ids: ids.map(String), toCid: String(toCid) });
      for (const id of ids.map(String)) {
        let moved = null;
        for (const items of children.values()) {
          const index = items.findIndex((item) => String(item.id) === id);
          if (index >= 0) moved = items.splice(index, 1)[0];
        }
        if (moved) {
          const dest = children.get(String(toCid));
          const dup = dest.find((entry) => entry.name === moved.name);
          if (dup) throw new Error(`移动冲突: ${moved.name} 已存在于 ${toCid}`);
          dest.push(moved);
        }
      }
    },
    deleteFiles: (ids, parentId) => lite.deleteFiles(ids, parentId),
    deleteOfflineTask: async (hash, delSource) => {
      calls.deleteOfflineTask.push({ hash, delSource });
      return { state: true };
    },
    findFolderByPath: async (folderPath) => {
      const segs = String(folderPath).replace(/^\/+|\/+$/g, "").split("/").filter(Boolean);
      let cur = "0";
      for (const s of segs) {
        const found = (children.get(cur) || []).find((item) => item.isDirectory && item.name === s);
        if (!found) return "";
        cur = found.id;
      }
      return cur;
    },
  };

  function addDir(parentId, id, name) {
    dirs.add(id);
    children.set(id, []);
    children.get(parentId).push({ id, name, isDirectory: true });
  }
  function addFile(parentId, id, name, size, pickCode = "") {
    children.get(parentId).push({ id, name, size, pickCode: pickCode || `pc_${id}`, isDirectory: false });
  }

  return { targetCid, dirs, children, calls, tools, listFiles, listAll, addDir, addFile };
}

const fastApplyOptions = {
  cleanupRetryDelaysMs: [0, 5, 5],
  cleanupVerifyDelayMs: 0,
  moveVerifyTimeoutMs: 200,
  moveVerifyPollMs: 10,
};

// 1. LiteTools.deleteFiles & batchRename & deleteOfflineTask
{
  let captured = null;
  const tool = new api.LiteTools({
    async callTool(name, args) {
      captured = { name, args };
      if (name === "batch_rename") return { state: true, success: 2, failed: 0 };
      return { state: true, total: 2, batches: [{ batch: 1, count: 2, state: true }] };
    },
  });
  await tool.deleteFiles(["a", 2], "parent-1");
  check("delete_files passes string ids and parent_id", captured?.name === "delete_files" && captured.args.file_ids.join(",") === "a,2" && captured.args.parent_id === "parent-1");
  await tool.batchRename({ 10: "A-CD1.mp4", 11: "A-CD2.mp4" });
  check("batchRename sends renames map", captured?.name === "batch_rename" && captured.args.renames["10"] === "A-CD1.mp4");
  await tool.deleteOfflineTask("abc123", false);
  check("deleteOfflineTask passes del_source_file=false", captured?.name === "delete_offline_task" && captured.args.info_hash === "abc123" && captured.args.del_source_file === false);

  const failing = new api.LiteTools({
    async callTool() {
      return {
        state: false,
        total: 2,
        batches: [
          { batch: 1, count: 1, state: true },
          { batch: 2, count: 1, state: false, error: "[231011] 目录正在处理" },
        ],
        message: "部分文件删除失败，详见 batches",
      };
    },
  });
  let caught = null;
  try {
    await failing.deleteFiles(["a", "b"]);
  } catch (error) {
    caught = error;
  }
  check("delete batch error includes readable reason", Boolean(caught) && caught.message.includes("批次 2") && caught.message.includes("[231011]"), caught?.message);
}

// 2. Direct flat landing: single large video + small junk (< 1GB incl. subtitle & promo) -> 0 moves, 0 _staging, 0 pre-submit task scan
{
  const h = makeFsHarness();
  const hash = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa";
  const magnet = `magnet:?xt=urn:btih:${hash}`;
  let offlineSubmitted = false;
  h.tools.addOfflineDownload = async (url, saveDirId) => {
    h.calls.addOffline.push({ url, saveDirId });
    offlineSubmitted = true;
    h.addFile(h.targetCid, "v1", "avfan.com@WRONG-999_4K.mp4", 5 * GB);
    h.addFile(h.targetCid, "j1", "promo.mp4", 15 * MB);
    h.addFile(h.targetCid, "j2", "sub.srt", 20 * 1024);
    return { state: true, info_hash: hash };
  };
  h.tools.getOfflineTasks = async (page) => {
    h.calls.getOfflineTasks.push({ page, beforeSubmit: !offlineSubmitted });
    return [{ infoHash: hash, name: "test", status: 2, displayStatus: "finished", percent: 100, size: 5 * GB, fileId: "", wpPathId: h.targetCid }];
  };

  const logs = [];
  const result = await api.run115Push({
    code: "TEST-001",
    magnet,
    onLog: (line) => logs.push(line),
    minSizeBytes: GB,
    tools: h.tools,
    configOverride: { mcpUrl: "http://local/mcp", token: "t", root: "nsfw/dbemby" },
    sourceStableMs: 0,
    sourcePollMs: 5,
    taskInitialDelayMs: 0,
    taskPollDelays: [5],
    applyOptions: fastApplyOptions,
  });
  check("flat push lands directly in /nsfw/dbemby/T/TEST-001 without _staging", h.calls.createFolderPath.length === 1 && h.calls.createFolderPath[0].path === "nsfw/dbemby/T/TEST-001", JSON.stringify(h.calls.createFolderPath));
  check("zero pre-submit get_offline_tasks calls", !h.calls.getOfflineTasks.some((c) => c.beforeSubmit), JSON.stringify(h.calls.getOfflineTasks));
  check("flat push uses zero move_files calls", h.calls.move.length === 0, JSON.stringify(h.calls.move));
  check("flat push renames directly to page code and deletes all <1GB junk", result.targetVideos[0] === "/nsfw/dbemby/T/TEST-001/TEST-001.mp4" && result.cleanupOk && h.listAll(h.targetCid).length === 1 && h.listAll(h.targetCid)[0].name === "TEST-001.mp4", JSON.stringify(h.listAll(h.targetCid)));
  check("completed offline task record cleaned in parallel with del_source_file=false", result.offlineTaskDeleted === true && h.calls.deleteOfflineTask.length === 1 && h.calls.deleteOfflineTask[0].delSource === false);
}

// 3. Deeply nested folders (A -> B -> C -> video.mp4) + junk across all levels -> lifts video & one-shot deletes A with transient retry
{
  const h = makeFsHarness({ failDirDeleteFirstN: 2 });
  const hash = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb";
  const magnet = `magnet:?xt=urn:btih:${hash}`;
  h.tools.addOfflineDownload = async () => {
    h.addDir(h.targetCid, "dir-A", "TorrentRoot-A");
    h.addDir("dir-A", "dir-B", "SubFolder-B");
    h.addDir("dir-B", "dir-C", "DeepFolder-C");
    h.addFile("dir-A", "junk-a", "ad.txt", 128);
    h.addFile("dir-B", "junk-b", "promo.mp4", 14 * MB);
    h.addFile("dir-C", "junk-c", "sub.srt", 40 * 1024);
    h.addFile("dir-C", "deep-video", "s169.com@RANDOM-888.mkv", 8 * GB);
    return { state: true, info_hash: hash };
  };
  h.tools.getOfflineTasks = async () => [
    { infoHash: hash, name: "TorrentRoot-A", status: 2, displayStatus: "finished", percent: 100, size: 8 * GB, fileId: "dir-A", wpPathId: h.targetCid },
  ];

  const logs = [];
  const result = await api.run115Push({
    code: "TEST-001",
    magnet,
    onLog: (line) => logs.push(line),
    minSizeBytes: GB,
    tools: h.tools,
    configOverride: { mcpUrl: "http://local/mcp", token: "t", root: "nsfw/dbemby" },
    sourceStableMs: 0,
    sourcePollMs: 5,
    taskInitialDelayMs: 0,
    taskPollDelays: [5],
    applyOptions: fastApplyOptions,
  });
  const topFiles = h.listFiles(h.targetCid);
  check("deep A/B/C video lifted and renamed to TEST-001.mkv", result.cleanupOk && topFiles.length === 1 && topFiles[0].name === "TEST-001.mkv" && !topFiles[0].isDirectory, JSON.stringify(topFiles));
  check("nested junk NOT individually deleted; dir-A one-shot deleted with retry", h.calls.delete.every((c) => c.ids.join(",") === "dir-A" && c.parentId === h.targetCid) && h.calls.delete.length === 3, JSON.stringify(h.calls.delete));
  check("dir-A, dir-B, dir-C all removed", !h.dirs.has("dir-A") && !h.dirs.has("dir-B") && !h.dirs.has("dir-C"));
  check("retry logged", logs.some((line) => line.includes("重试")));
}

// 4. Safety check: if dir-A still contains a kept file or unexpected >= threshold file, refuse to delete dir-A!
{
  const h = makeFsHarness();
  h.addDir(h.targetCid, "dir-A", "PackA");
  h.addFile("dir-A", "stray-big", "unexpected-extra.mkv", 2 * GB);
  const outcome = await api.deleteFolderSafeWithRetry(h.tools, {
    folderId: "dir-A",
    parentId: h.targetCid,
    label: "子目录 PackA",
    keptIdSet: new Set(["video-1"]),
    junkIdSet: new Set(["junk-1"]),
    minSizeBytes: GB,
    delays: [0, 5],
    verifyDelayMs: 0,
  });
  check("safety refuses to delete folder containing unexpected >=1GB file", !outcome.ok && outcome.error.message.includes("大文件或待保留文件") && h.dirs.has("dir-A") && h.calls.delete.length === 0, JSON.stringify({ outcome, deletes: h.calls.delete }));
}

// 5. Pre-existing file in targetCid is untouched and new video auto-numbered to TEST-001 (1).mp4 (A3)
{
  const h = makeFsHarness({
    initialTargetItems: [{ id: "old-v", name: "TEST-001.mp4", size: 6 * GB, isDirectory: false }],
  });
  const hash = "cccccccccccccccccccccccccccccccccccccccc";
  const magnet = `magnet:?xt=urn:btih:${hash}`;
  h.tools.addOfflineDownload = async () => {
    h.addDir(h.targetCid, "dir-new", "NewVersion");
    h.addFile("dir-new", "new-v", "TEST-001.mp4", 7 * GB);
    h.addFile("dir-new", "new-j", "ad.html", 200);
    return { state: true, info_hash: hash };
  };
  h.tools.getOfflineTasks = async () => [
    { infoHash: hash, name: "NewVersion", status: 2, displayStatus: "finished", percent: 100, size: 7 * GB, fileId: "dir-new", wpPathId: h.targetCid },
  ];

  const result = await api.run115Push({
    code: "TEST-001",
    magnet,
    onLog: () => {},
    minSizeBytes: GB,
    tools: h.tools,
    configOverride: { mcpUrl: "http://local/mcp", token: "t", root: "nsfw/dbemby" },
    sourceStableMs: 0,
    sourcePollMs: 5,
    taskInitialDelayMs: 0,
    taskPollDelays: [5],
    applyOptions: fastApplyOptions,
  });
  const names = h.listFiles(h.targetCid).map((f) => f.name).sort();
  check("old file untouched and new video auto-numbered (1)", result.cleanupOk && names.join(",") === "TEST-001 (1).mp4,TEST-001.mp4" && result.conflicts.length === 1, JSON.stringify({ names, conflicts: result.conflicts }));
}

// 6. Flat same-directory collision with a small junk file sharing the target filename
{
  const h = makeFsHarness();
  h.addFile(h.targetCid, "video-main", "TEST-001-HD.mp4", 5 * GB);
  h.addFile(h.targetCid, "junk-same", "TEST-001.mp4", 50 * MB);
  const newFiles = h.listFiles(h.targetCid);
  const plan = api.selectFiles(newFiles, "TEST-001", { minSizeBytes: GB });
  const result = await api.applyDirectPlan(h.tools, {
    plan,
    code: "TEST-001",
    root: "nsfw/dbemby",
    targetCid: h.targetCid,
    preExisting: [],
    newTopFiles: newFiles,
    newTopDirs: [],
    minSizeBytes: GB,
    onLog: () => {},
    ...fastApplyOptions,
  });
  const topFiles = h.listFiles(h.targetCid);
  check("flat collision with junk resolved via temp rename", result.cleanupOk && topFiles.length === 1 && topFiles[0].id === "video-main" && topFiles[0].name === "TEST-001.mp4", JSON.stringify(topFiles));
}

// 7. Multi-P inside nested folder uses batch_rename + moves both + deletes folder
{
  const h = makeFsHarness();
  h.addDir(h.targetCid, "dir-mp", "MultiPart");
  h.addDir("dir-mp", "cd1-sub", "Disc1");
  h.addDir("dir-mp", "cd2-sub", "Disc2");
  h.addFile("cd1-sub", "p1", "av.com@TEST-001.part1.mp4", 3 * GB);
  h.addFile("cd2-sub", "p2", "av.com@TEST-001.part2.mp4", 3 * GB);
  h.addFile("dir-mp", "j-srt", "TEST-001.srt", 1024);

  const nestedFiles = h.listAll("dir-mp");
  const plan = api.selectFiles(nestedFiles, "TEST-001", { minSizeBytes: GB });
  const result = await api.applyDirectPlan(h.tools, {
    plan,
    code: "TEST-001",
    root: "nsfw/dbemby",
    targetCid: h.targetCid,
    preExisting: [],
    newTopFiles: [],
    newTopDirs: [{ id: "dir-mp", name: "MultiPart", isDirectory: true }],
    minSizeBytes: GB,
    onLog: () => {},
    ...fastApplyOptions,
  });
  const topNames = h.listFiles(h.targetCid).map((f) => f.name).sort();
  check("multi-P uses batch_rename and cleans nested folder", result.cleanupOk && h.calls.batchRename.length === 1 && topNames.join(",") === "TEST-001-CD1.mp4,TEST-001-CD2.mp4" && !h.dirs.has("dir-mp"), JSON.stringify({ batch: h.calls.batchRename, topNames }));
}

// 8. Strict threshold abort leaves files untouched when nothing >= 1GB (A2)
{
  const h = makeFsHarness();
  const hash = "dddddddddddddddddddddddddddddddddddddddd";
  h.tools.addOfflineDownload = async () => {
    h.addFile(h.targetCid, "small-v", "TEST-001.mp4", 600 * MB);
    return { state: true, info_hash: hash };
  };
  h.tools.getOfflineTasks = async () => [
    { infoHash: hash, name: "TEST-001.mp4", status: 2, displayStatus: "finished", percent: 100, size: 600 * MB, fileId: "small-v", wpPathId: h.targetCid },
  ];
  let threw = false;
  try {
    await api.run115Push({
      code: "TEST-001",
      magnet: `magnet:?xt=urn:btih:${hash}`,
      onLog: () => {},
      minSizeBytes: GB,
      tools: h.tools,
      configOverride: { mcpUrl: "http://local/mcp", token: "t", root: "nsfw/dbemby" },
      sourceStableMs: 0,
      sourcePollMs: 5,
      taskPollDelays: [5],
      applyOptions: fastApplyOptions,
    });
  } catch (err) {
    threw = /没有任何文件达到阈值/.test(err.message);
  }
  check("strict threshold abort throws and deletes nothing", threw && h.calls.delete.length === 0 && h.listFiles(h.targetCid).length === 1);
}

// 9. MCPClient skips notifications/initialized, deduplicates concurrent initialize(), and allows concurrent calls with zero 350ms throttle
{
  const requests = [];
  gmRequestImpl = (details) => {
    const body = JSON.parse(details.data);
    requests.push({ method: body.method, sid: details.headers["Mcp-Session-Id"] || "" });
    setTimeout(() => {
      if (body.method === "initialize") {
        details.onload({
          status: 200,
          responseHeaders: "mcp-session-id: sess-123\r\n",
          responseText: JSON.stringify({ jsonrpc: "2.0", id: body.id, result: { serverInfo: { name: "115lite", version: "1.29.1" } } }),
        });
      } else {
        details.onload({
          status: 200,
          responseHeaders: "",
          responseText: JSON.stringify({ jsonrpc: "2.0", id: body.id, result: { content: [{ type: "text", text: JSON.stringify({ ok: true }) }] } }),
        });
      }
    }, 10);
  };
  api.resetSharedMcpState();
  const client = api.getSharedMcpClient("http://local/mcp", "tok");
  const t0 = Date.now();
  await Promise.all([
    client.callTool("get_offline_quota", {}),
    client.callTool("list_files", { cid: "0" }),
    client.callTool("get_offline_tasks", { page: 1 }),
  ]);
  const elapsed = Date.now() - t0;
  const initCount = requests.filter((r) => r.method === "initialize").length;
  const notifCount = requests.filter((r) => r.method === "notifications/initialized").length;
  check("MCPClient dedups concurrent initialize to 1 and skips notifications/initialized", initCount === 1 && notifCount === 0, JSON.stringify(requests));
  check("MCPClient runs 3 concurrent calls without 350ms serial throttle", elapsed < 250 && requests.filter((r) => r.method === "tools/call").every((r) => r.sid === "sess-123"), `elapsed=${elapsed}ms`);
}

// 10. Play service client, buildPlayerLaunchUrl, batch lookup listener, and early onPlayReady during run115Push
{
  check("buildPlayerLaunchUrl potplayer", api.buildPlayerLaunchUrl("http://192.168.1.164:11512/p/abc/A.mp4", "potplayer") === "potplayer://http://192.168.1.164:11512/p/abc/A.mp4");
  check("buildPlayerLaunchUrl mpv", api.buildPlayerLaunchUrl("http://192.168.1.164:11512/p/abc/A.mp4", "mpv") === "mpv://http://192.168.1.164:11512/p/abc/A.mp4");
  check("buildPlayerLaunchUrl copy returns raw url", api.buildPlayerLaunchUrl("http://192.168.1.164:11512/p/abc/A.mp4", "copy") === "http://192.168.1.164:11512/p/abc/A.mp4");

  const events = [];
  const upsertedPayloads = [];
  gmRequestImpl = (details) => {
    const reqUrl = String(details.url || "");
    if (reqUrl.endsWith("/api/upsert")) {
      const body = JSON.parse(details.data);
      upsertedPayloads.push(body);
      const first = body.items[0];
      details.onload({
        status: 200,
        responseHeaders: "",
        responseText: JSON.stringify({
          ok: true,
          code: body.code,
          saved: body.items.length,
          shortUrl: `http://192.168.1.164:11512/p/${first.pickCode}/${encodeURIComponent(first.fileName)}`,
          m3uUrl: "",
          items: body.items.map((it) => ({ ...it, shortUrl: `http://192.168.1.164:11512/p/${it.pickCode}/${encodeURIComponent(it.fileName)}` })),
        }),
      });
      return;
    }
    if (reqUrl.endsWith("/api/lookup/batch")) {
      details.onload({
        status: 200,
        responseHeaders: "",
        responseText: JSON.stringify({
          ok: true,
          found: {
            "GVG-816": {
              count: 1,
              isMultiPart: false,
              shortUrl: "http://192.168.1.164:11512/p/pc816/GVG-816.mp4",
              m3uUrl: "",
              items: [{ pickCode: "pc816", fileName: "GVG-816.mp4", shortUrl: "http://192.168.1.164:11512/p/pc816/GVG-816.mp4" }],
            },
          },
        }),
      });
      return;
    }
    throw new Error(`unexpected URL ${reqUrl}`);
  };

  api.clearPlayIndexCache();
  const notified = [];
  const listener = (code, entry) => notified.push({ code, found: entry.found });
  api.playIndexListeners.add(listener);
  await api.batchLookupPlayMedia(["GVG-816", "MISS-001"], { baseUrl: "http://192.168.1.164:11512" });
  api.playIndexListeners.delete(listener);
  check(
    "batchLookupPlayMedia caches hits/misses and notifies listeners",
    api.getCachedPlayRecord("GVG-816")?.found === true
      && api.getCachedPlayRecord("MISS-001")?.found === false
      && notified.some((n) => n.code === "GVG-816" && n.found === true),
    JSON.stringify(notified),
  );

  // Verify early onPlayReady fires BEFORE slow subdirectory delete finishes!
  const h = makeFsHarness();
  const hash = "eeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee";
  h.tools.addOfflineDownload = async () => {
    h.addDir(h.targetCid, "dir-slow", "SlowDir");
    h.addFile("dir-slow", "vid-99", "TEST-001.mp4", 6 * GB, "pc99xyz");
    h.addFile("dir-slow", "junk-99", "ad.txt", 100);
    return { state: true, info_hash: hash };
  };
  h.tools.getOfflineTasks = async () => [
    { infoHash: hash, name: "SlowDir", status: 2, displayStatus: "finished", percent: 100, size: 6 * GB, fileId: "dir-slow", wpPathId: h.targetCid },
  ];
  const origDelete = h.tools.deleteFiles;
  h.tools.deleteFiles = async (ids, pid) => {
    await new Promise((r) => setTimeout(r, 40));
    const res = await origDelete(ids, pid);
    events.push("dir-deleted");
    return res;
  };
  let readyRec = null;
  const result = await api.run115Push({
    code: "TEST-001",
    magnet: `magnet:?xt=urn:btih:${hash}`,
    onLog: () => {},
    minSizeBytes: GB,
    tools: h.tools,
    configOverride: { mcpUrl: "http://local/mcp", token: "t", root: "nsfw/dbemby", playServiceUrl: "http://192.168.1.164:11512" },
    sourceStableMs: 0,
    sourcePollMs: 5,
    taskInitialDelayMs: 0,
    taskPollDelays: [5],
    applyOptions: fastApplyOptions,
    onPlayReady: (rec) => {
      readyRec = rec;
      events.push("play-ready");
    },
  });
  check(
    "run115Push upserts pickCode and triggers onPlayReady BEFORE slow dir cleanup completes",
    Boolean(readyRec)
      && readyRec.shortUrl === "http://192.168.1.164:11512/p/pc99xyz/TEST-001.mp4"
      && result.playRecord?.shortUrl === readyRec.shortUrl
      && upsertedPayloads.length === 1
      && upsertedPayloads[0].items[0].webdavPath === "/nsfw/dbemby/T/TEST-001/TEST-001.mp4"
      && events.indexOf("play-ready") === 0
      && events.indexOf("dir-deleted") === 1,
    JSON.stringify({ events, readyRec, upsertedPayloads }),
  );
}

// 11. add_offline_download ConnectTimeout batch failure is detected & auto-retried; never-appeared task aborts quickly
{
  const h = makeFsHarness();
  const hash = "ffffffffffffffffffffffffffffffffffffffff";
  let submitAttempts = 0;
  h.tools.addOfflineDownload = async () => {
    submitAttempts += 1;
    if (submitAttempts === 1) {
      return { state: true, failed: 1, results: [{ state: false, error: "POST https://clouddownload.115.com ConnectTimeout" }] };
    }
    h.addFile(h.targetCid, "v-retry", "TEST-001.mp4", 4 * GB, "pcretry1");
    return { state: true, info_hash: hash };
  };
  h.tools.getOfflineTasks = async () => [
    { infoHash: hash, name: "TEST-001.mp4", status: 2, displayStatus: "finished", percent: 100, size: 4 * GB, fileId: "v-retry", wpPathId: h.targetCid },
  ];
  const logs = [];
  const res = await api.run115Push({
    code: "TEST-001",
    magnet: `magnet:?xt=urn:btih:${hash}`,
    onLog: (line) => logs.push(line),
    minSizeBytes: GB,
    tools: h.tools,
    configOverride: { mcpUrl: "http://local/mcp", token: "t", root: "nsfw/dbemby" },
    skipPlayUpsert: true,
    sourceStableMs: 0,
    sourcePollMs: 5,
    taskInitialDelayMs: 0,
    taskPollDelays: [5],
    applyOptions: fastApplyOptions,
  });
  check("transient ConnectTimeout on add_offline_download auto-retries and succeeds", submitAttempts === 2 && res.cleanupOk && logs.some((l) => l.includes("自动重试")), JSON.stringify({ submitAttempts, logs }));

  // Never-appeared task aborts after notFoundTimeoutMs instead of waiting 30 min
  const h2 = makeFsHarness();
  h2.tools.addOfflineDownload = async () => ({ state: true, info_hash: hash });
  h2.tools.getOfflineTasks = async () => [];
  let fastAborted = false;
  const t0 = Date.now();
  try {
    await api.run115Push({
      code: "TEST-001",
      magnet: `magnet:?xt=urn:btih:${hash}`,
      onLog: () => {},
      minSizeBytes: GB,
      tools: h2.tools,
      configOverride: { mcpUrl: "http://local/mcp", token: "t", root: "nsfw/dbemby" },
      skipPlayUpsert: true,
      taskInitialDelayMs: 0,
      taskPollDelays: [15],
      applyOptions: { ...fastApplyOptions, notFoundTimeoutMs: 60 },
    });
  } catch (err) {
    fastAborted = /未出现在 115 任务列表中/.test(err.message);
  }
  check("never-appeared task aborts quickly via notFoundTimeoutMs", fastAborted && Date.now() - t0 < 500, `fastAborted=${fastAborted} elapsed=${Date.now() - t0}ms`);
}

// 12. Empty-dir single-scan uses listAllFiles directly (no extra listFiles before move) & respects gentle taskInitialDelayMs
{
  const h = makeFsHarness();
  const hash = "1111111111111111111111111111111111111111";
  let firstPollAt = 0;
  let submittedAt = 0;
  h.tools.addOfflineDownload = async () => {
    submittedAt = Date.now();
    h.addDir(h.targetCid, "dir-single", "SingleDir");
    h.addFile("dir-single", "v-s", "TEST-001.mp4", 5 * GB, "pcsingle1");
    h.addFile("dir-single", "j-s", "ad.txt", 64);
    return { state: true, info_hash: hash };
  };
  h.tools.getOfflineTasks = async () => {
    if (!firstPollAt) firstPollAt = Date.now();
    return [{ infoHash: hash, name: "SingleDir", status: 2, displayStatus: "finished", percent: 100, size: 5 * GB, fileId: "dir-single", wpPathId: h.targetCid }];
  };
  const preheat = {
    at: Date.now(),
    root: "nsfw/dbemby",
    code: "TEST-001",
    first: "T",
    letterCid: "T",
    targetCid: "",
    targetExists: false,
    existingItems: [],
  };
  const res = await api.run115Push({
    code: "TEST-001",
    magnet: `magnet:?xt=urn:btih:${hash}`,
    onLog: () => {},
    minSizeBytes: GB,
    tools: h.tools,
    configOverride: { mcpUrl: "http://local/mcp", token: "t", root: "nsfw/dbemby" },
    preheat,
    skipPlayUpsert: true,
    sourceStableMs: 0,
    sourcePollMs: 5,
    taskInitialDelayMs: 45,
    taskPollDelays: [5],
    applyOptions: fastApplyOptions,
  });
  check(
    "preheated new-dir push skips preExisting listFiles and discovery listFiles (only 1 post-move listFiles total!)",
    res.cleanupOk && h.calls.listFiles.length === 1 && !h.dirs.has("dir-single"),
    JSON.stringify({ listFiles: h.calls.listFiles, listAll: h.calls.listAllFiles }),
  );
  check(
    "gentle taskInitialDelayMs waits before first offline poll",
    firstPollAt - submittedAt >= 35,
    `delta=${firstPollAt - submittedAt}ms`,
  );
}

// 13. Checkpoint emit + cross-page resume skips createFolderPath & addOfflineDownload (zero duplicate offline submit)
{
  const h = makeFsHarness();
  const hash = "2222222222222222222222222222222222222222";
  const magnet = `magnet:?xt=urn:btih:${hash}`;
  const checkpoints = [];
  let offlineStatus = "downloading";
  h.tools.addOfflineDownload = async (url, saveDirId) => {
    h.calls.addOffline.push({ url, saveDirId });
    return { state: true, info_hash: hash };
  };
  h.tools.getOfflineTasks = async () => [
    {
      infoHash: hash,
      name: "SlowTorrent",
      status: offlineStatus === "finished" ? 2 : 1,
      displayStatus: offlineStatus,
      percent: offlineStatus === "finished" ? 100 : 12.5,
      size: 5 * GB,
      fileId: offlineStatus === "finished" ? "dir-slow-resume" : "",
      wpPathId: h.targetCid,
    },
  ];

  // Phase 1: Task is still downloading past suspendAfterMs -> returns { suspended: true, checkpoint } without deleting offline task!
  const suspendedRes = await api.run115Push({
    code: "TEST-001",
    magnet,
    onLog: () => {},
    minSizeBytes: GB,
    tools: h.tools,
    configOverride: { mcpUrl: "http://local/mcp", token: "t", root: "nsfw/dbemby" },
    skipPlayUpsert: true,
    suspendAfterMs: 40,
    onCheckpoint: (cp) => checkpoints.push(cp),
    taskInitialDelayMs: 0,
    taskPollDelays: [15],
    applyOptions: fastApplyOptions,
  });
  check(
    "slow offline auto-suspends cleanly with checkpoint and preserves 115 offline task",
    suspendedRes.suspended === true
      && suspendedRes.targetCid === h.targetCid
      && suspendedRes.targetHash === hash
      && checkpoints.length >= 1
      && checkpoints[0].targetCid === h.targetCid
      && checkpoints[0].offlineFinished === false
      && h.calls.deleteOfflineTask.length === 0
      && h.calls.addOffline.length === 1,
    JSON.stringify({ suspendedRes, checkpoints, deletes: h.calls.deleteOfflineTask }),
  );

  // Phase 2: Later, 115 finishes offline in background & we resume from checkpoint with preResolvedTask -> ZERO duplicate createFolderPath / addOfflineDownload!
  offlineStatus = "finished";
  h.addDir(h.targetCid, "dir-slow-resume", "SlowTorrent");
  h.addFile("dir-slow-resume", "v-resumed", "TEST-001.mp4", 5 * GB, "pcresumed1");
  h.addFile("dir-slow-resume", "j-resumed", "ad.txt", 128);
  const preResolvedTask = {
    infoHash: hash,
    name: "SlowTorrent",
    status: 2,
    displayStatus: "finished",
    percent: 100,
    size: 5 * GB,
    fileId: "dir-slow-resume",
    wpPathId: h.targetCid,
  };
  const createBefore = h.calls.createFolderPath.length;
  const addBefore = h.calls.addOffline.length;
  const logs = [];
  const resumedRes = await api.run115Push({
    code: "TEST-001",
    magnet,
    onLog: (l) => logs.push(l),
    minSizeBytes: GB,
    tools: h.tools,
    configOverride: { mcpUrl: "http://local/mcp", token: "t", root: "nsfw/dbemby" },
    skipPlayUpsert: true,
    resumeCheckpoint: suspendedRes.checkpoint,
    preResolvedTask,
    sourceStableMs: 0,
    sourcePollMs: 5,
    applyOptions: fastApplyOptions,
  });
  check(
    "resuming from checkpoint skips createFolderPath & addOfflineDownload and completes organizing",
    !resumedRes.suspended
      && resumedRes.cleanupOk
      && h.calls.createFolderPath.length === createBefore
      && h.calls.addOffline.length === addBefore
      && h.calls.deleteOfflineTask.length === 1
      && h.listFiles(h.targetCid).length === 1
      && h.listFiles(h.targetCid)[0].name === "TEST-001.mp4"
      && logs.some((l) => l.includes("续接已提交")),
    JSON.stringify({ createBefore, createAfter: h.calls.createFolderPath.length, addBefore, addAfter: h.calls.addOffline.length, files: h.listFiles(h.targetCid) }),
  );
}

// 14. Cross-page resume when offlineFinished checkpoint was already saved (skips waitForTask even if offline record was deleted)
{
  const h = makeFsHarness();
  const hash = "3333333333333333333333333333333333333333";
  h.addFile(h.targetCid, "v-landed", "s123.com@TEST-001.mp4", 6 * GB, "pclanded1");
  h.addFile(h.targetCid, "j-landed", "promo.mp4", 10 * MB);
  h.tools.addOfflineDownload = async () => {
    throw new Error("should not call addOfflineDownload on resume");
  };
  h.tools.getOfflineTasks = async () => [];
  const res = await api.run115Push({
    code: "TEST-001",
    magnet: `magnet:?xt=urn:btih:${hash}`,
    onLog: () => {},
    minSizeBytes: GB,
    tools: h.tools,
    configOverride: { mcpUrl: "http://local/mcp", token: "t", root: "nsfw/dbemby" },
    skipPlayUpsert: true,
    resumeCheckpoint: {
      targetCid: h.targetCid,
      targetDir: "/nsfw/dbemby/T/TEST-001",
      targetHash: hash,
      preExisting: [],
      submittedAt: Date.now() - 2000,
      offlineFinished: true,
      taskFileId: "",
    },
    sourceStableMs: 0,
    sourcePollMs: 5,
    applyOptions: fastApplyOptions,
  });
  check(
    "offlineFinished checkpoint resumes directly into file organizing without needing offline task list",
    res.cleanupOk && h.listFiles(h.targetCid).length === 1 && h.listFiles(h.targetCid)[0].name === "TEST-001.mp4",
    JSON.stringify(h.listFiles(h.targetCid)),
  );
}

console.log(`${passed} passed, ${failed} failed`);
if (failed) process.exit(1);
