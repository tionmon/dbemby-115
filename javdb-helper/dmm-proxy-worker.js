/**
 * Minimal DMM / FANZA Trailer Proxy (Cloudflare Worker / Deno / Edge-compatible).
 *
 * Routes:
 *   POST /graphql               -> forwards GraphQL JSON to https://api.video.dmm.co.jp/graphql
 *   GET  /video?url=<mp4-url>   -> streams DMM preview video with Range + CORS headers
 *
 * Optional auth:
 *   Set Worker secret/env `PROXY_TOKEN` to require `Authorization: Bearer <token>`
 *   or `?token=<token>` on incoming requests.
 */

const FANZA_GRAPHQL = "https://api.video.dmm.co.jp/graphql";
const ALLOWED_VIDEO_HOST_RE = /(?:^|\.)(?:dmm\.co\.jp|dmm\.com)$/i;

function corsHeaders(extra = {}) {
  return {
    "Access-Control-Allow-Origin": "*",
    "Access-Control-Allow-Methods": "GET, HEAD, POST, OPTIONS",
    "Access-Control-Allow-Headers": "Content-Type, Accept, Authorization, Range",
    "Access-Control-Expose-Headers": "Content-Length, Content-Range, Accept-Ranges, Content-Type",
    ...extra,
  };
}

function authorized(request, env) {
  const expected = String(env?.PROXY_TOKEN || "").trim();
  if (!expected) return true;
  const auth = request.headers.get("Authorization") || "";
  if (auth === `Bearer ${expected}`) return true;
  const url = new URL(request.url);
  return url.searchParams.get("token") === expected;
}

export default {
  async fetch(request, env) {
    if (request.method === "OPTIONS") {
      return new Response(null, { status: 204, headers: corsHeaders() });
    }
    if (!authorized(request, env)) {
      return new Response(JSON.stringify({ error: "Unauthorized" }), {
        status: 401,
        headers: corsHeaders({ "Content-Type": "application/json" }),
      });
    }

    const reqUrl = new URL(request.url);
    const pathname = reqUrl.pathname.replace(/\/+$/, "") || "/";

    if (pathname === "/graphql" && request.method === "POST") {
      const body = await request.text();
      const upstream = await fetch(FANZA_GRAPHQL, {
        method: "POST",
        headers: {
          "Content-Type": "application/json",
          Accept: "application/json",
          Origin: "https://video.dmm.co.jp",
          Referer: "https://video.dmm.co.jp/av/list/",
          Cookie: "age_check_done=1",
          "User-Agent": "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 Chrome/130.0.0.0 Safari/537.36",
        },
        body,
      });
      return new Response(upstream.body, {
        status: upstream.status,
        headers: corsHeaders({
          "Content-Type": upstream.headers.get("Content-Type") || "application/json",
        }),
      });
    }

    if (pathname === "/video" && (request.method === "GET" || request.method === "HEAD")) {
      const target = reqUrl.searchParams.get("url") || "";
      let parsed;
      try {
        parsed = new URL(target);
      } catch (_) {
        return new Response("Invalid url", { status: 400, headers: corsHeaders() });
      }
      if (parsed.protocol !== "https:" || !ALLOWED_VIDEO_HOST_RE.test(parsed.hostname)) {
        return new Response("Host not allowed", { status: 403, headers: corsHeaders() });
      }
      const upstreamHeaders = new Headers();
      const range = request.headers.get("Range");
      if (range) upstreamHeaders.set("Range", range);
      upstreamHeaders.set("Referer", "https://video.dmm.co.jp/");
      upstreamHeaders.set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 Chrome/130.0.0.0 Safari/537.36");

      const upstream = await fetch(parsed.toString(), {
        method: request.method,
        headers: upstreamHeaders,
      });
      const respHeaders = new Headers(corsHeaders());
      for (const h of ["Content-Type", "Content-Length", "Content-Range", "Accept-Ranges", "Cache-Control", "ETag"]) {
        const val = upstream.headers.get(h);
        if (val) respHeaders.set(h, val);
      }
      return new Response(upstream.body, {
        status: upstream.status,
        headers: respHeaders,
      });
    }

    return new Response(JSON.stringify({ ok: true, endpoints: ["POST /graphql", "GET /video?url=..."] }), {
      status: 200,
      headers: corsHeaders({ "Content-Type": "application/json" }),
    });
  },
};
