import fs from "node:fs";
import path from "node:path";
import vm from "node:vm";
import { fileURLToPath } from "node:url";

const token = process.env.LITE115_MCP_TOKEN || "";
if (!token) {
  console.log("SKIP: set LITE115_MCP_TOKEN to run the live MCP test");
  process.exit(0);
}
const mcpUrl = process.env.LITE115_MCP_URL || "http://192.168.1.164:11510/mcp-server";
const here = path.dirname(fileURLToPath(import.meta.url));
const source = fs.readFileSync(path.join(here, "javdb-helper.user.js"), "utf8");
const logicStart = source.indexOf("// ==== DBEMBY_PURE_LOGIC_START ====");
const logicEnd = source.indexOf("// ==== DBEMBY_PURE_LOGIC_END ====");
const networkStart = source.indexOf("const DEFAULT_CONFIG =");
const networkEnd = source.indexOf("// FANZA trailer resolver");
if (logicStart < 0 || logicEnd < 0 || networkStart < 0 || networkEnd < 0) {
  throw new Error("source markers not found");
}
const logic = source.slice(logicStart, logicEnd);
const network = source.slice(networkStart, networkEnd);

const store = new Map();
const sandbox = {
  console,
  URL,
  URLSearchParams,
  setTimeout,
  clearTimeout,
  AbortController,
  fetch,
  GM_getValue: (key, fallback) => (store.has(key) ? store.get(key) : fallback),
  GM_setValue: (key, value) => store.set(key, value),
  GM_addStyle: () => {},
  GM_registerMenuCommand: () => {},
  GM_xmlhttpRequest(details) {
    const controller = new AbortController();
    const timer = setTimeout(() => controller.abort(), details.timeout || 30000);
    fetch(details.url, {
      method: details.method || "GET",
      headers: details.headers || {},
      body: details.data,
      signal: controller.signal,
    })
      .then(async (response) => {
        clearTimeout(timer);
        const text = await response.text();
        details.onload?.({
          status: response.status,
          responseText: text,
          responseHeaders: [...response.headers.entries()].map(([key, value]) => `${key}: ${value}`).join("\r\n"),
          finalUrl: response.url,
        });
      })
      .catch((error) => {
        clearTimeout(timer);
        details.onerror?.(error);
      });
  },
};
vm.createContext(sandbox);
vm.runInContext(
  `${logic}\n${network}\nthis.api = { MCPClient, LiteTools, fetchAllTasks, selectFiles, magnetInfoHash };`,
  sandbox,
);

let passed = 0;
let failed = 0;
function check(name, condition, detail = "") {
  if (condition) passed += 1;
  else {
    failed += 1;
    console.error("FAIL", name, detail);
  }
}

try {
  const client = new sandbox.api.MCPClient(mcpUrl, token);
  const server = await client.initialize();
  check("MCP initialize", Boolean(server.name), JSON.stringify(server));
  console.log("MCP server", server.name, server.version);

  const quota = await client.callTool("get_offline_quota", {});
  check("MCP get_offline_quota", Number.isFinite(Number(quota?.data?.surplus)), JSON.stringify(quota).slice(0, 300));
  console.log("quota", quota?.data?.surplus, quota?.data?.count);

  const tools = new sandbox.api.LiteTools(client);
  const root = await tools.findFolderByPath("nsfw/dbemby");
  check("MCP findFolderByPath", Boolean(root), root);
  console.log("root cid", root);

  const files = await tools.listAllFiles("3520571532256479140");
  const picked = files.filter((item) => /juvr00221/i.test(item.name));
  check("MCP listAllFiles", picked.length === 2, JSON.stringify(picked.map((item) => item.name)));
  const plan = sandbox.api.selectFiles(picked, "JUVR-00221", { minSizeBytes: 1024 ** 3 });
  const targets = plan.videos.map((video) => video.targetName).sort();
  check("MCP + multipart plan", plan.multiPart && targets[0] === "JUVR-00221-CD1.mp4" && targets[1] === "JUVR-00221-CD2.mp4", JSON.stringify(targets));
  console.log("multipart targets", targets);

  const tasks = await sandbox.api.fetchAllTasks(tools, 1);
  check("MCP get_offline_tasks", Array.isArray(tasks), typeof tasks);
  console.log("offline tasks page 1", tasks.length);
} catch (error) {
  failed += 1;
  console.error("ERROR", error.message || error);
}

console.log(`${passed} passed, ${failed} failed`);
if (failed) process.exit(1);
