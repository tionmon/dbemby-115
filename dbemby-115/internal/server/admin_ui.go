package server

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"strings"
)

var (
	adminHTMLBytes     []byte
	adminHTMLGzipBytes []byte
	adminHTMLETag      string
)

func init() {
	adminHTMLBytes = []byte(adminHTML)
	sum := sha256.Sum256(adminHTMLBytes)
	adminHTMLETag = `"` + hex.EncodeToString(sum[:12]) + `"`
	var buf bytes.Buffer
	if gw, err := gzip.NewWriterLevel(&buf, gzip.BestCompression); err == nil {
		_, _ = gw.Write(adminHTMLBytes)
		_ = gw.Close()
		adminHTMLGzipBytes = buf.Bytes()
	}
}

func (s *Server) handleAdminUI(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("ETag", adminHTMLETag)
	w.Header().Add("Vary", "Accept-Encoding")
	if inm := strings.TrimSpace(r.Header.Get("If-None-Match")); inm != "" && inm == adminHTMLETag {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	if len(adminHTMLGzipBytes) > 0 && strings.Contains(r.Header.Get("Accept-Encoding"), "gzip") {
		w.Header().Set("Content-Encoding", "gzip")
		w.WriteHeader(http.StatusOK)
		if r.Method == http.MethodHead {
			return
		}
		_, _ = w.Write(adminHTMLGzipBytes)
		return
	}
	w.WriteHeader(http.StatusOK)
	if r.Method == http.MethodHead {
		return
	}
	_, _ = w.Write(adminHTMLBytes)
}

const adminHTML = `<!doctype html>
<html lang="zh-CN">
<head>
  <meta charset="utf-8" />
  <meta name="viewport" content="width=device-width,initial-scale=1" />
  <link rel="icon" href="data:image/svg+xml,%3Csvg xmlns='http://www.w3.org/2000/svg' viewBox='0 0 32 32'%3E%3Crect width='32' height='32' rx='8' fill='%23171717'/%3E%3Ctext x='16' y='21' text-anchor='middle' font-family='monospace' font-weight='700' font-size='13' fill='%23fafafa'%3E115%3C/text%3E%3C/svg%3E" />
  <title>dbemby-115 控制台</title>
  <style>
    :root {
      --bg: #ffffff;
      --sidebar: #fafafa;
      --surface: #f5f5f5;
      --card: #ffffff;
      --fg: #262626;
      --fg-strong: #171717;
      --muted: #6e6e6e;
      --subtle: #8c8c8c;
      --border: rgba(0, 0, 0, 0.085);
      --border-strong: rgba(0, 0, 0, 0.16);
      --primary: #171717;
      --primary-hover: #2e2e2e;
      --primary-fg: #fafafa;
      --accent: rgba(0, 0, 0, 0.045);
      --accent-strong: rgba(0, 0, 0, 0.075);
      --success: #10b981;
      --success-bg: rgba(16, 185, 129, 0.09);
      --success-border: rgba(16, 185, 129, 0.28);
      --success-fg: #047857;
      --warning: #f59e0b;
      --warning-bg: rgba(245, 158, 11, 0.10);
      --warning-border: rgba(245, 158, 11, 0.28);
      --warning-fg: #b45309;
      --danger: #ef4444;
      --danger-bg: rgba(239, 68, 68, 0.08);
      --danger-border: rgba(239, 68, 68, 0.28);
      --danger-fg: #b91c1c;
      --info: #2563eb;
      --info-bg: rgba(37, 99, 235, 0.08);
      --info-border: rgba(37, 99, 235, 0.26);
      --info-fg: #1d4ed8;
      --shadow-xs: 0 1px 2px rgba(0, 0, 0, 0.04);
      --ctrl-h: 34px;
      --ctrl-sm: 28px;
      --radius-md: 8px;
      --radius-lg: 12px;
      --mono: "Geist Mono", ui-monospace, SFMono-Regular, Menlo, Consolas, monospace;
      --sans: "Geist", -apple-system, BlinkMacSystemFont, "PingFang SC", "Microsoft YaHei", sans-serif;
    }
    @media (prefers-color-scheme: dark) {
      :root {
        --bg: #0a0a0a;
        --sidebar: #0f0f0f;
        --surface: #171717;
        --card: #121212;
        --fg: #e5e5e5;
        --fg-strong: #fafafa;
        --muted: #9a9a9a;
        --subtle: #737373;
        --border: rgba(255, 255, 255, 0.085);
        --border-strong: rgba(255, 255, 255, 0.16);
        --primary: #f5f5f5;
        --primary-hover: #e5e5e5;
        --primary-fg: #171717;
        --accent: rgba(255, 255, 255, 0.055);
        --accent-strong: rgba(255, 255, 255, 0.095);
        --success-bg: rgba(16, 185, 129, 0.14);
        --success-fg: #34d399;
        --warning-bg: rgba(245, 158, 11, 0.14);
        --warning-fg: #fbbf24;
        --danger-bg: rgba(239, 68, 68, 0.14);
        --danger-fg: #f87171;
        --info-bg: rgba(59, 130, 246, 0.16);
        --info-border: rgba(96, 165, 250, 0.34);
        --info-fg: #93c5fd;
        --shadow-xs: 0 1px 2px rgba(0, 0, 0, 0.3);
      }
    }

    *, *::before, *::after { box-sizing: border-box; }
    html, body { margin: 0; padding: 0; min-height: 100%; }
    body {
      background: var(--bg);
      color: var(--fg);
      font: 400 13.5px/1.5 var(--sans);
      -webkit-font-smoothing: antialiased;
      text-wrap: pretty;
    }
    [hidden] { display: none !important; }

    /* Shell Layout */
    .shell {
      display: grid;
      grid-template-columns: 240px minmax(0, 1fr);
      min-height: 100vh;
    }

    /* Sidebar */
    .sidebar {
      background: var(--sidebar);
      border-right: 1px solid var(--border);
      padding: 16px 12px;
      display: flex;
      flex-direction: column;
      gap: 16px;
      position: sticky;
      top: 0;
      height: 100vh;
      overflow-y: auto;
    }
    .brand {
      display: flex;
      align-items: center;
      gap: 10px;
      height: 32px;
      padding: 0 8px;
    }
    .brand-mark {
      width: 24px;
      height: 24px;
      border-radius: 7px;
      background: var(--primary);
      color: var(--primary-fg);
      display: grid;
      place-items: center;
      font: 700 11px/1 var(--mono);
      letter-spacing: -0.04em;
      flex: none;
    }
    .brand-title {
      font-size: 14.5px;
      font-weight: 600;
      color: var(--fg-strong);
      letter-spacing: -0.02em;
      white-space: nowrap;
    }
    .brand-ver {
      margin-left: auto;
      font: 500 11px/1 var(--mono);
      color: var(--subtle);
      white-space: nowrap;
    }

    .nav {
      display: flex;
      flex-direction: column;
      gap: 2px;
    }
    .nav-btn {
      appearance: none;
      width: 100%;
      height: 36px;
      padding: 0 11px;
      border: 1px solid transparent;
      border-radius: 9px;
      background: transparent;
      color: var(--muted);
      font: 500 13.5px/1 var(--sans);
      display: flex;
      align-items: center;
      justify-content: flex-start;
      gap: 10px;
      cursor: pointer;
      text-align: left;
      white-space: nowrap;
      transition: background-color 120ms ease, color 120ms ease, border-color 120ms ease;
    }
    .nav-btn svg {
      width: 16px;
      height: 16px;
      flex: none;
      opacity: 0.8;
    }
    .nav-btn:hover {
      background: var(--accent);
      color: var(--fg-strong);
    }
    .nav-btn.is-active {
      background: var(--card);
      color: var(--fg-strong);
      border-color: var(--border);
      box-shadow: var(--shadow-xs);
    }
    .nav-btn.is-active svg { opacity: 1; }
    .nav-badge {
      margin-left: auto;
      min-width: 22px;
      height: 18px;
      padding: 0 6px;
      border-radius: 999px;
      font: 600 11px/18px var(--mono);
      text-align: center;
      background: var(--surface);
      color: var(--muted);
      border: 1px solid var(--border);
      flex: none;
    }
    .nav-badge.is-danger {
      background: var(--danger-bg);
      color: var(--danger-fg);
      border-color: var(--danger-border);
    }
    .nav-badge.is-warn {
      background: var(--warning-bg);
      color: var(--warning-fg);
      border-color: var(--warning-border);
    }

    .sidebar-foot {
      margin-top: auto;
      display: flex;
      flex-direction: column;
      gap: 10px;
      padding-top: 14px;
      border-top: 1px solid var(--border);
    }
    .sys-card {
      display: flex;
      flex-direction: column;
      gap: 7px;
      padding: 10px 11px;
      border-radius: 10px;
      border: 1px solid var(--border);
      background: var(--card);
    }
    .sys-line {
      display: flex;
      align-items: center;
      justify-content: space-between;
      gap: 8px;
      font-size: 12px;
      min-height: 20px;
    }
    .sys-key { color: var(--muted); white-space: nowrap; }
    .sys-val { color: var(--fg-strong); white-space: nowrap; font: 500 12px/1 var(--mono); }

    /* Main Column (Header & Content share exact max-width container!) */
    .main {
      display: flex;
      flex-direction: column;
      min-width: 0;
    }
    .header {
      height: 58px;
      border-bottom: 1px solid var(--border);
      background: var(--bg);
      position: sticky;
      top: 0;
      z-index: 20;
      display: flex;
      align-items: center;
    }
    .header-inner {
      max-width: 1180px;
      width: 100%;
      margin: 0 auto;
      padding: 0 28px;
      display: flex;
      align-items: center;
      justify-content: space-between;
      gap: 16px;
    }
    .header-title {
      font-size: 15.5px;
      font-weight: 600;
      color: var(--fg-strong);
      margin: 0;
      letter-spacing: -0.015em;
      white-space: nowrap;
    }
    .header-actions {
      display: flex;
      align-items: center;
      gap: 8px;
      flex: none;
    }
    .token-row {
      display: flex;
      align-items: center;
      gap: 8px;
      flex-wrap: nowrap;
    }
    .token-row input {
      flex: 1 1 220px;
      width: auto;
      min-width: 0;
    }
    .token-row .btn {
      flex: none;
    }

    .content {
      max-width: 1180px;
      width: 100%;
      margin: 0 auto;
      padding: 24px 28px 56px;
    }
    .section { display: none; flex-direction: column; gap: 18px; }
    .section.is-active { display: flex; }

    /* Typography & Badges */
    .mono { font-family: var(--mono); font-variant-numeric: tabular-nums; }
    .sub { font-size: 12.5px; color: var(--muted); margin: 0; }
    .pill {
      display: inline-flex;
      align-items: center;
      gap: 6px;
      height: 22px;
      padding: 0 8px;
      border-radius: 999px;
      font: 500 11.5px/1 var(--sans);
      border: 1px solid var(--border);
      background: var(--surface);
      color: var(--muted);
      white-space: nowrap;
      flex: none;
    }
    .pill.ok { background: var(--success-bg); border-color: var(--success-border); color: var(--success-fg); }
    .pill.warn { background: var(--warning-bg); border-color: var(--warning-border); color: var(--warning-fg); }
    .pill.err { background: var(--danger-bg); border-color: var(--danger-border); color: var(--danger-fg); }
    .pill.vr {
      background: var(--primary);
      border-color: var(--primary);
      color: var(--primary-fg);
      font-family: var(--mono);
      font-size: 10.5px;
      height: 19px;
      padding: 0 6px;
    }
    .pill.cd {
      font-family: var(--mono);
      font-size: 10.5px;
      height: 19px;
      padding: 0 6px;
    }
    .dot { width: 6px; height: 6px; border-radius: 999px; background: currentColor; flex: none; }

    /* Cards & Grids */
    .card {
      background: var(--card);
      border: 1px solid var(--border);
      border-radius: var(--radius-lg);
      padding: 18px 20px;
      display: flex;
      flex-direction: column;
      gap: 14px;
      box-shadow: var(--shadow-xs);
    }
    .card-head {
      display: flex;
      align-items: center;
      justify-content: space-between;
      gap: 12px;
      flex-wrap: wrap;
      min-height: 28px;
    }
    .card-head h2 {
      margin: 0;
      font-size: 14.5px;
      font-weight: 600;
      color: var(--fg-strong);
      letter-spacing: -0.01em;
    }
    .card-foot {
      display: flex;
      align-items: center;
      justify-content: flex-end;
      gap: 8px;
      margin-top: auto;
      padding-top: 4px;
    }

    .kpi-grid { display: grid; grid-template-columns: repeat(4, minmax(0, 1fr)); gap: 14px; }
    .grid-2 { display: grid; grid-template-columns: repeat(2, minmax(0, 1fr)); gap: 18px; align-items: stretch; }
    .form-grid-3 { display: grid; grid-template-columns: repeat(3, minmax(0, 1fr)); gap: 12px; }
    .form-grid-2 { display: grid; grid-template-columns: repeat(2, minmax(0, 1fr)); gap: 12px; }

    .kpi {
      background: var(--card);
      border: 1px solid var(--border);
      border-radius: var(--radius-lg);
      padding: 16px 18px;
      display: flex;
      flex-direction: column;
      justify-content: space-between;
      gap: 6px;
      box-shadow: var(--shadow-xs);
    }
    .kpi-label { font-size: 12px; font-weight: 500; color: var(--muted); }
    .kpi-val { font: 600 24px/1.15 var(--mono); color: var(--fg-strong); letter-spacing: -0.025em; }
    .kpi-foot { font-size: 12px; color: var(--subtle); white-space: nowrap; overflow: hidden; text-overflow: ellipsis; }

    /* Unified Form & Toolbar Controls (strict 34px / 28px rhythm) */
    .toolbar {
      display: flex;
      align-items: center;
      justify-content: space-between;
      gap: 10px;
      flex-wrap: wrap;
    }
    .row { display: flex; align-items: center; gap: 8px; flex-wrap: wrap; }
    .row-nowrap { display: flex; align-items: center; gap: 8px; flex-wrap: nowrap; }
    .field { display: flex; flex-direction: column; gap: 6px; min-width: 0; }
    .field label { font-size: 12px; font-weight: 500; color: var(--muted); }

    input, select, textarea {
      height: var(--ctrl-h);
      padding: 0 11px;
      border-radius: var(--radius-md);
      border: 1px solid var(--border-strong);
      background: var(--bg);
      color: var(--fg-strong);
      font: 400 13px/1.4 var(--sans);
      outline: none;
      min-width: 0;
      transition: border-color 120ms ease;
    }
    .field input:not([type="checkbox"]),
    .field select { width: 100%; }
    input:focus, select:focus, textarea:focus { border-color: var(--fg-strong); }
    input[type="checkbox"] {
      width: 15px;
      height: 15px;
      padding: 0;
      margin: 0;
      accent-color: var(--primary);
      cursor: pointer;
      flex: none;
    }
    textarea {
      height: 82px;
      padding: 9px 11px;
      width: 100%;
      resize: vertical;
      font-family: var(--mono);
      font-size: 12px;
      line-height: 1.5;
    }

    /* Scoped Button Component (NEVER stomps .nav-btn or .tab-btn) */
    .btn {
      appearance: none;
      height: var(--ctrl-h);
      padding: 0 13px;
      border-radius: var(--radius-md);
      border: 1px solid var(--border-strong);
      background: var(--card);
      color: var(--fg-strong);
      font: 500 13px/1 var(--sans);
      cursor: pointer;
      display: inline-flex;
      align-items: center;
      justify-content: center;
      gap: 6px;
      text-decoration: none;
      white-space: nowrap;
      flex: none;
      transition: background-color 120ms ease, border-color 120ms ease, opacity 120ms ease;
    }
    .btn:hover { background: var(--accent); }
    .btn.btn-primary {
      background: var(--primary);
      border-color: var(--primary);
      color: var(--primary-fg);
    }
    .btn.btn-primary:hover { background: var(--primary-hover); border-color: var(--primary-hover); }
    .btn.btn-subtle {
      background: var(--surface);
      border-color: var(--border);
      color: var(--fg-strong);
    }
    .btn.btn-subtle:hover { background: var(--accent-strong); border-color: var(--border-strong); }
    .btn.btn-danger {
      color: var(--danger-fg);
      border-color: var(--danger-border);
      background: transparent;
    }
    .btn.btn-danger:hover { background: var(--danger-bg); }
    .btn.btn-sm {
      height: var(--ctrl-sm);
      padding: 0 10px;
      font-size: 12px;
      border-radius: 7px;
    }
    .btn.btn-block { width: 100%; }
    .btn:disabled { opacity: 0.45; cursor: not-allowed; }

    /* Segmented Tabs (exact 34px outer height to match inputs & buttons) */
    .tabs {
      display: inline-flex;
      align-items: center;
      height: var(--ctrl-h);
      padding: 3px;
      border-radius: 9px;
      border: 1px solid var(--border);
      background: var(--surface);
      gap: 2px;
      width: fit-content;
      flex: none;
    }
    .tab-btn {
      appearance: none;
      height: 26px;
      padding: 0 11px;
      border: none;
      border-radius: 6px;
      background: transparent;
      color: var(--muted);
      font: 500 12.5px/1 var(--sans);
      display: inline-flex;
      align-items: center;
      justify-content: center;
      cursor: pointer;
      white-space: nowrap;
      transition: background-color 120ms ease, color 120ms ease;
    }
    .tab-btn:hover { color: var(--fg-strong); }
    .tab-btn.active {
      background: var(--card);
      color: var(--fg-strong);
      box-shadow: var(--shadow-xs);
    }

    .check-chip {
      display: inline-flex;
      align-items: center;
      gap: 7px;
      height: var(--ctrl-h);
      padding: 0 11px;
      border-radius: var(--radius-md);
      border: 1px solid var(--border);
      background: var(--surface);
      font-size: 12.5px;
      color: var(--fg);
      cursor: pointer;
      white-space: nowrap;
      user-select: none;
    }
    .check-line {
      display: flex;
      align-items: center;
      justify-content: space-between;
      gap: 14px;
      padding: 11px 13px;
      border: 1px solid var(--border);
      border-radius: 10px;
      background: var(--surface);
      cursor: pointer;
    }

    .alert-banner {
      display: flex;
      align-items: center;
      justify-content: space-between;
      gap: 12px;
      padding: 11px 14px;
      border-radius: 10px;
      border: 1px solid var(--danger-border);
      background: var(--danger-bg);
      color: var(--danger-fg);
      font-size: 13px;
    }
    .qr-box {
      display: flex;
      align-items: center;
      gap: 14px;
      padding: 12px;
      border-radius: 10px;
      border: 1px dashed var(--border-strong);
      background: var(--surface);
    }
    .qr-box img { width: 132px; height: 132px; border-radius: 8px; background: #fff; padding: 6px; flex: none; }

    /* Actor Favorites & Blocklist Card */
    .actor-cols { display: grid; grid-template-columns: repeat(2, minmax(0, 1fr)); gap: 12px; }
    @media (max-width: 780px) { .actor-cols { grid-template-columns: 1fr; } }
    .actor-col { border: 1px solid var(--border); border-radius: 10px; background: var(--surface); padding: 11px 12px; display: flex; flex-direction: column; gap: 9px; min-height: 92px; }
    .actor-col-head { display: flex; align-items: center; justify-content: space-between; font-size: 12.5px; font-weight: 600; color: var(--fg-strong); }
    .actor-chip-list { display: flex; flex-wrap: wrap; gap: 7px; }
    .actor-chip { display: inline-flex; align-items: center; gap: 6px; padding: 4px 8px 4px 10px; border-radius: 999px; font-size: 12px; font-weight: 500; border: 1px solid var(--border); background: var(--card); color: var(--fg-strong); }
    .actor-chip.is-fav { border-color: var(--warning-border); background: var(--warning-bg); color: var(--warning-fg); }
    .actor-chip.is-blk { border-color: var(--danger-border); background: var(--danger-bg); color: var(--danger-fg); }
    .actor-chip-del { border: 0; background: transparent; color: currentColor; opacity: 0.72; cursor: pointer; font-size: 14px; line-height: 1; padding: 0 2px; border-radius: 4px; }
    .actor-chip-del:hover { opacity: 1; background: rgba(0, 0, 0, 0.08); }
    .actor-empty { font-size: 12px; color: var(--subtle); }

    /* Magnet Auto-Select Priority Rules */
    .prio-rule-list { display: flex; flex-direction: column; gap: 8px; }
    .prio-rule-row {
      display: flex;
      align-items: center;
      gap: 8px;
      padding: 8px 10px;
      border-radius: 10px;
      border: 1px solid var(--border);
      background: var(--surface);
      flex-wrap: wrap;
    }
    .prio-rank {
      display: inline-flex;
      align-items: center;
      justify-content: center;
      min-width: 28px;
      height: 24px;
      padding: 0 7px;
      border-radius: 999px;
      background: var(--primary);
      color: var(--primary-fg);
      font-size: 11.5px;
      font-weight: 600;
      font-family: var(--mono);
      flex: none;
    }
    .prio-rule-row select { flex: 0 1 220px; min-width: 170px; }
    .prio-rule-row input { flex: 1 1 180px; min-width: 150px; }
    .prio-rule-acts { display: inline-flex; align-items: center; gap: 4px; margin-left: auto; }
    .prio-presets { display: flex; align-items: center; flex-wrap: wrap; gap: 6px; }
    .prio-empty {
      padding: 12px 14px;
      border-radius: 10px;
      border: 1px dashed var(--border-strong);
      background: var(--surface);
      font-size: 12.5px;
      color: var(--subtle);
    }

    /* Media Library Card Gallery (JavDB-inspired on StorageUI tokens) */
    .content.is-wide, .header-inner.is-wide { max-width: 1420px; }
    .gal-toolbar {
      display: flex;
      flex-direction: column;
      gap: 10px;
    }
    .gal-top-row {
      display: flex;
      align-items: center;
      justify-content: space-between;
      flex-wrap: wrap;
      gap: 10px;
    }
    .gal-search-wrap {
      display: flex;
      align-items: center;
      gap: 8px;
      flex: 1 1 320px;
      min-width: 240px;
    }
    .gal-search-wrap input { flex: 1; min-width: 180px; }
    .gal-active-filters {
      display: flex;
      align-items: center;
      flex-wrap: wrap;
      gap: 6px;
    }
    .gal-active-chip {
      display: inline-flex;
      align-items: center;
      gap: 6px;
      padding: 3px 9px;
      border-radius: 999px;
      font-size: 12px;
      font-weight: 500;
      background: var(--primary);
      color: var(--primary-fg);
    }
    .gal-active-chip button {
      border: 0;
      background: transparent;
      color: inherit;
      cursor: pointer;
      font-size: 13px;
      line-height: 1;
      padding: 0 2px;
      opacity: 0.82;
    }
    .gal-active-chip button:hover { opacity: 1; }
    .gal-facets {
      border-top: 1px solid var(--border);
      padding-top: 10px;
      display: flex;
      flex-direction: column;
      gap: 8px;
    }
    .gal-facet-row {
      display: flex;
      align-items: flex-start;
      gap: 10px;
    }
    .gal-facet-label {
      flex: none;
      width: 58px;
      padding-top: 4px;
      font-size: 11.5px;
      font-weight: 600;
      color: var(--muted);
    }
    .gal-facet-chips {
      display: flex;
      flex-wrap: wrap;
      gap: 6px;
      flex: 1;
      max-height: 54px;
      overflow: hidden;
    }
    .gal-facet-chips.is-expanded { max-height: none; }
    .gal-facet-btn {
      appearance: none;
      border: 1px solid var(--border);
      background: var(--surface);
      color: var(--fg);
      border-radius: 999px;
      padding: 3px 9px;
      font: 400 11.5px/1.25 var(--sans);
      cursor: pointer;
      display: inline-flex;
      align-items: center;
      gap: 4px;
      transition: border-color 0.12s ease, background 0.12s ease;
    }
    .gal-facet-btn:hover { border-color: var(--border-strong); background: var(--card); }
    .gal-facet-btn.is-fav { border-color: var(--warning-border); background: var(--warning-bg); color: var(--warning-fg); }
    .gal-facet-btn.is-active { background: var(--primary); color: var(--primary-fg); border-color: var(--primary); }
    .gal-facet-cnt { font: 500 10.5px/1 var(--mono); opacity: 0.68; }
    .gal-grid {
      display: grid;
      grid-template-columns: repeat(auto-fill, minmax(260px, 1fr));
      gap: 14px;
    }
    .gal-card {
      background: var(--card);
      border: 1px solid var(--border);
      border-radius: 12px;
      overflow: hidden;
      display: flex;
      flex-direction: column;
      transition: border-color 0.16s ease, box-shadow 0.16s ease, transform 0.14s ease;
    }
    .gal-card:hover {
      border-color: var(--border-strong);
      box-shadow: 0 10px 28px rgba(0, 0, 0, 0.08);
      transform: translateY(-1px);
    }
    .gal-card.has-fav {
      box-shadow: 0 0 0 1px var(--warning-border);
    }
    .gal-cover {
      position: relative;
      aspect-ratio: 16 / 10.6;
      background: #141414;
      overflow: hidden;
    }
    .gal-cover img {
      width: 100%;
      height: 100%;
      object-fit: cover;
      display: block;
      transition: transform 0.25s ease;
    }
    .gal-card:hover .gal-cover img { transform: scale(1.025); }
    .gal-cover-placeholder {
      width: 100%;
      height: 100%;
      display: flex;
      flex-direction: column;
      align-items: center;
      justify-content: center;
      gap: 6px;
      color: #a3a3a3;
      background: linear-gradient(135deg, #1b1b1b 0%, #262626 100%);
      font: 600 15px/1 var(--mono);
    }
    .gal-cover-placeholder span { font: 400 11px/1 var(--sans); opacity: 0.72; }
    .gal-badges-tl {
      position: absolute;
      top: 8px;
      left: 8px;
      display: flex;
      align-items: center;
      gap: 4px;
      pointer-events: none;
    }
    .gal-code-badge {
      padding: 3px 7px;
      border-radius: 6px;
      background: rgba(12, 12, 12, 0.86);
      color: #fafafa;
      font: 600 11.5px/1.1 var(--mono);
      letter-spacing: 0.01em;
    }
    .gal-vr-badge {
      padding: 3px 6px;
      border-radius: 6px;
      background: rgba(37, 99, 235, 0.88);
      color: #fff;
      font: 600 10.5px/1.1 var(--mono);
    }
    .gal-part-badge {
      padding: 3px 6px;
      border-radius: 6px;
      background: rgba(16, 185, 129, 0.88);
      color: #fff;
      font: 600 10.5px/1.1 var(--mono);
    }
    .gal-badges-tr {
      position: absolute;
      top: 8px;
      right: 8px;
      display: flex;
      align-items: center;
      gap: 5px;
    }
    .gal-fav-badge {
      padding: 3px 7px;
      border-radius: 999px;
      background: rgba(180, 83, 9, 0.9);
      color: #fffbeb;
      font: 600 10.5px/1.1 var(--sans);
      max-width: 112px;
      overflow: hidden;
      text-overflow: ellipsis;
      white-space: nowrap;
    }
    .gal-ref-btn {
      appearance: none;
      width: 24px;
      height: 24px;
      border-radius: 6px;
      border: 1px solid rgba(255, 255, 255, 0.22);
      background: rgba(12, 12, 12, 0.82);
      color: #f5f5f5;
      cursor: pointer;
      display: inline-flex;
      align-items: center;
      justify-content: center;
      font-size: 12px;
      opacity: 0;
      transition: opacity 0.14s ease, background 0.14s ease;
    }
    .gal-card:hover .gal-ref-btn, .gal-ref-btn:focus-visible { opacity: 1; }
    .gal-ref-btn:hover { background: rgba(10, 10, 10, 0.94); }
    .gal-cover-bar {
      position: absolute;
      left: 0;
      right: 0;
      bottom: 0;
      padding: 18px 8px 8px;
      background: linear-gradient(to top, rgba(0, 0, 0, 0.82) 0%, rgba(0, 0, 0, 0.4) 58%, transparent 100%);
      display: flex;
      align-items: center;
      gap: 6px;
    }
    .gal-act-btn {
      appearance: none;
      height: 27px;
      padding: 0 9px;
      border-radius: 7px;
      border: 1px solid rgba(255, 255, 255, 0.24);
      background: rgba(18, 18, 18, 0.84);
      color: #ffffff;
      font: 500 11.5px/1 var(--sans);
      cursor: pointer;
      text-decoration: none;
      display: inline-flex;
      align-items: center;
      gap: 4px;
      transition: background 0.12s ease, border-color 0.12s ease;
    }
    .gal-act-btn:hover { background: rgba(255, 255, 255, 0.2); border-color: rgba(255, 255, 255, 0.48); }
    .gal-act-btn.is-primary {
      background: #ffffff;
      color: #171717;
      border-color: #ffffff;
      font-weight: 600;
    }
    .gal-act-btn.is-primary:hover { background: #e5e5e5; }
    .gal-act-btn:disabled { opacity: 0.6; cursor: wait; }
    .gal-body {
      padding: 10px 11px 11px;
      display: flex;
      flex-direction: column;
      gap: 7px;
      flex: 1;
    }
    .gal-title {
      font: 500 13px/1.4 var(--sans);
      color: var(--fg-strong);
      display: -webkit-box;
      -webkit-line-clamp: 2;
      -webkit-box-orient: vertical;
      overflow: hidden;
      min-height: 36px;
    }
    .gal-meta-line {
      display: flex;
      align-items: center;
      justify-content: space-between;
      gap: 6px;
      font: 400 11.5px/1.25 var(--sans);
      color: var(--muted);
    }
    .gal-meta-line .mono {
      font-size: 11px;
      overflow: hidden;
      text-overflow: ellipsis;
      white-space: nowrap;
      min-width: 0;
    }
    .gal-src-pill {
      margin-left: auto;
      font: 500 10px/1.2 var(--mono);
      padding: 2px 5px;
      border-radius: 4px;
      background: var(--surface);
      border: 1px solid var(--border);
      color: var(--subtle);
    }
    .gal-actors, .gal-tags {
      display: flex;
      flex-wrap: wrap;
      gap: 4px;
    }
    .gal-actor-tag {
      appearance: none;
      border: 1px solid var(--info-border);
      background: var(--info-bg);
      color: var(--info-fg);
      border-radius: 6px;
      padding: 2px 7px;
      font: 500 11px/1.35 var(--sans);
      cursor: pointer;
    }
    .gal-actor-tag:hover { filter: brightness(0.95); }
    .gal-actor-tag.is-fav {
      border-color: var(--warning-border);
      background: var(--warning-bg);
      color: var(--warning-fg);
    }
    .gal-tag-pill {
      appearance: none;
      border: 1px solid var(--border);
      background: var(--surface);
      color: var(--muted);
      border-radius: 6px;
      padding: 2px 6px;
      font: 400 11px/1.3 var(--sans);
      cursor: pointer;
    }
    .gal-tag-pill:hover { color: var(--fg-strong); border-color: var(--border-strong); }
    .gal-tag-pill.is-active { background: var(--primary); color: var(--primary-fg); border-color: var(--primary); }
    .gal-series-pill {
      appearance: none;
      border: 1px solid var(--success-border);
      background: var(--success-bg);
      color: var(--success-fg);
      border-radius: 6px;
      padding: 2px 7px;
      font: 500 11px/1.3 var(--sans);
      cursor: pointer;
      max-width: 100%;
      overflow: hidden;
      text-overflow: ellipsis;
      white-space: nowrap;
    }
    .gal-series-pill:hover { filter: brightness(0.95); }
    .gal-series-pill.is-active { background: var(--primary); color: var(--primary-fg); border-color: var(--primary); }

    /* Disciplined Emby STRM Table (single-line ellipsis titles + pinned actions) */
    .emby-table {
      width: 100%;
      table-layout: fixed;
      border-collapse: collapse;
    }
    .emby-table th, .emby-table td {
      vertical-align: middle;
    }
    .emby-col-code { width: 110px; }
    .emby-col-status { width: 108px; }
    .emby-col-files { width: 248px; }
    .emby-col-ms { width: 72px; text-align: right; }
    .emby-col-act { width: 196px; }
    .emby-cell-ellipsis {
      display: flex;
      align-items: center;
      gap: 6px;
      min-width: 0;
    }
    .emby-title-text {
      flex: 1 1 auto;
      min-width: 0;
      overflow: hidden;
      text-overflow: ellipsis;
      white-space: nowrap;
      color: var(--fg-strong);
    }
    .emby-src-tag {
      flex: none;
      font: 500 10.5px/1.2 var(--mono);
      padding: 2px 6px;
      border-radius: 5px;
      background: var(--surface);
      border: 1px solid var(--border);
      color: var(--muted);
    }
    .emby-files-text {
      display: block;
      overflow: hidden;
      text-overflow: ellipsis;
      white-space: nowrap;
      font-size: 12px;
      color: var(--muted);
    }
    .emby-act-row {
      display: flex;
      align-items: center;
      gap: 6px;
      flex-wrap: nowrap;
      white-space: nowrap;
    }

    .del-opt-list {
      display: flex;
      flex-direction: column;
      gap: 8px;
    }
    .del-opt-item {
      display: flex;
      align-items: flex-start;
      gap: 9px;
      padding: 9px 11px;
      border-radius: 8px;
      border: 1px solid var(--border);
      background: var(--surface);
      cursor: pointer;
      font-size: 13px;
      color: var(--fg-strong);
    }
    .del-opt-item.is-danger {
      border-color: var(--danger-border);
      background: var(--danger-bg);
    }
    .del-opt-item input { margin-top: 2px; }
    .del-opt-sub { font-size: 11.5px; color: var(--muted); margin-top: 2px; }
    .del-opt-item.is-danger .del-opt-sub { color: var(--danger-fg); }

    /* Frameless Cinema Trailer Modal inside /admin */
    .trailer-modal-backdrop {
      position: fixed;
      inset: 0;
      z-index: 200;
      background: rgba(0, 0, 0, 0.78);
      backdrop-filter: blur(6px);
      display: flex;
      align-items: center;
      justify-content: center;
      padding: 20px;
    }
    .trailer-modal-backdrop[hidden] { display: none; }
    .trailer-modal-box {
      position: relative;
      width: min(960px, 92vw);
      max-height: 86vh;
      background: #000;
      border-radius: 14px;
      overflow: hidden;
      box-shadow: 0 28px 80px rgba(0, 0, 0, 0.6);
      display: flex;
      flex-direction: column;
    }
    .trailer-modal-bar {
      position: absolute;
      top: 10px;
      left: 12px;
      right: 12px;
      z-index: 5;
      display: flex;
      align-items: center;
      justify-content: space-between;
      gap: 10px;
      pointer-events: none;
    }
    .trailer-modal-title {
      pointer-events: auto;
      padding: 4px 10px;
      border-radius: 999px;
      background: rgba(0, 0, 0, 0.65);
      color: #fafafa;
      font: 500 12.5px/1.3 var(--sans);
      max-width: 78%;
      overflow: hidden;
      text-overflow: ellipsis;
      white-space: nowrap;
    }
    .trailer-modal-close {
      pointer-events: auto;
      appearance: none;
      width: 32px;
      height: 32px;
      border-radius: 999px;
      border: 1px solid rgba(255, 255, 255, 0.22);
      background: rgba(0, 0, 0, 0.68);
      color: #fff;
      font-size: 18px;
      line-height: 1;
      cursor: pointer;
    }
    .trailer-modal-close:hover { background: rgba(255, 255, 255, 0.2); }
    .trailer-modal-video {
      width: 100%;
      max-height: 84vh;
      display: block;
      background: #000;
    }
    .trailer-modal-status {
      padding: 48px 24px;
      text-align: center;
      color: #e5e5e5;
      font-size: 13.5px;
    }

    /* NSFW Privacy Mode (Eye Toggle) */
    #sec-gallery.is-nsfw-hidden .gal-cover img,
    #sec-playlog.is-nsfw-hidden .pl-thumb {
      display: none !important;
    }
    #sec-gallery.is-nsfw-hidden .gal-cover {
      background: linear-gradient(135deg, #1e1e20 0%, #2b2b2f 100%) !important;
    }
    #sec-gallery.is-nsfw-hidden .gal-cover::after {
      content: "NSFW 已隐藏图片";
      position: absolute;
      inset: 0;
      display: flex;
      align-items: center;
      justify-content: center;
      color: rgba(255, 255, 255, 0.45);
      font: 500 12px/1 var(--sans);
      pointer-events: none;
    }
    .nsfw-eye-btn {
      display: inline-flex;
      align-items: center;
      gap: 5px;
    }
    .nsfw-eye-btn svg {
      width: 15px;
      height: 15px;
      flex: none;
    }
    .nsfw-eye-btn.is-active {
      background: var(--primary);
      color: var(--primary-fg);
      border-color: var(--primary);
    }

    /* Custom Library Groups & Manual DMM Bind Modal */
    .gal-group-pill {
      appearance: none;
      border: 1px solid rgba(139, 92, 246, 0.34);
      background: rgba(139, 92, 246, 0.09);
      color: #6d28d9;
      border-radius: 6px;
      padding: 2px 7px;
      font: 500 11px/1.3 var(--sans);
      cursor: pointer;
    }
    @media (prefers-color-scheme: dark) {
      .gal-group-pill { color: #c4b5fd; background: rgba(139, 92, 246, 0.16); }
    }
    .gal-group-pill:hover { filter: brightness(0.95); }
    .gal-group-pill.is-add {
      border-style: dashed;
      border-color: var(--border-strong);
      background: transparent;
      color: var(--muted);
    }
    .gal-group-pill.is-add:hover { color: var(--fg-strong); border-color: var(--fg-strong); }
    .gal-year-pill {
      appearance: none;
      border: 1px solid var(--border);
      background: var(--surface);
      color: var(--fg);
      border-radius: 5px;
      padding: 1px 6px;
      font: 600 11px/1.3 var(--mono);
      cursor: pointer;
    }
    .gal-year-pill:hover { border-color: var(--border-strong); }
    .gal-facet-btn .facet-del {
      margin-left: 2px;
      opacity: 0.6;
      font-size: 13px;
      line-height: 1;
    }
    .gal-facet-btn .facet-del:hover { opacity: 1; color: var(--danger-fg); }
    .gal-bind-quick {
      margin-top: 4px;
      appearance: none;
      border: 1px solid rgba(255, 255, 255, 0.28);
      background: rgba(255, 255, 255, 0.1);
      color: #fafafa;
      border-radius: 7px;
      padding: 4px 10px;
      font: 500 11.5px/1.2 var(--sans);
      cursor: pointer;
    }
    .gal-bind-quick:hover { background: rgba(255, 255, 255, 0.2); }

    .mini-modal-backdrop {
      position: fixed;
      inset: 0;
      z-index: 210;
      background: rgba(0, 0, 0, 0.45);
      backdrop-filter: blur(4px);
      display: flex;
      align-items: center;
      justify-content: center;
      padding: 18px;
    }
    .mini-modal-backdrop[hidden] { display: none; }
    .mini-modal-card {
      width: min(480px, 94vw);
      background: var(--card);
      border: 1px solid var(--border-strong);
      border-radius: 13px;
      box-shadow: 0 24px 64px rgba(0, 0, 0, 0.25);
      padding: 18px;
      display: flex;
      flex-direction: column;
      gap: 12px;
    }
    .mini-modal-head {
      display: flex;
      align-items: center;
      justify-content: space-between;
      gap: 10px;
    }
    .mini-modal-head h3 { margin: 0; font-size: 15px; font-weight: 600; color: var(--fg-strong); }
    .grp-check-list {
      display: flex;
      flex-direction: column;
      gap: 6px;
      max-height: 240px;
      overflow-y: auto;
    }
    .grp-check-item {
      display: flex;
      align-items: center;
      justify-content: space-between;
      gap: 8px;
      padding: 7px 10px;
      border: 1px solid var(--border);
      border-radius: 8px;
      background: var(--surface);
      cursor: pointer;
      font-size: 13px;
    }

    /* Integrated Playback History Section */
    .pl-list { display: flex; flex-direction: column; gap: 10px; }
    .pl-item {
      border: 1px solid var(--border);
      border-radius: 10px;
      padding: 11px 13px;
      background: var(--card);
      display: flex;
      align-items: center;
      gap: 12px;
    }
    .pl-thumb {
      width: 96px;
      height: 64px;
      border-radius: 7px;
      object-fit: cover;
      background: #171717;
      border: 1px solid var(--border);
      flex: none;
    }
    .pl-body {
      flex: 1 1 auto;
      min-width: 0;
      display: flex;
      flex-direction: column;
      gap: 7px;
    }
    .pl-top {
      display: flex;
      align-items: center;
      justify-content: space-between;
      gap: 12px;
      flex-wrap: nowrap;
      min-width: 0;
    }
    .pl-top-left {
      display: flex;
      align-items: center;
      gap: 8px;
      flex: 1 1 auto;
      min-width: 0;
      overflow: hidden;
    }
    .pl-top-left > .mono,
    .pl-top-left > .pill {
      flex: 0 0 auto;
      white-space: nowrap;
    }
    .pl-title {
      flex: 1 1 auto;
      min-width: 0;
      overflow: hidden;
      text-overflow: ellipsis;
      white-space: nowrap;
    }
    .pl-top-right {
      display: flex;
      align-items: center;
      justify-content: flex-end;
      gap: 6px;
      flex: 0 0 auto;
      white-space: nowrap;
    }
    .pl-resume-btn {
      min-width: 146px;
      justify-content: center;
      white-space: nowrap;
      font-variant-numeric: tabular-nums;
    }
    .pl-del-btn {
      flex: 0 0 auto;
      white-space: nowrap;
    }
    @media (max-width: 600px) {
      .pl-top { flex-wrap: wrap; }
      .pl-top-right { width: 100%; justify-content: flex-end; }
    }
    .pl-bar-bg {
      height: 6px;
      border-radius: 999px;
      background: var(--surface);
      overflow: hidden;
    }
    .pl-bar-fg {
      height: 100%;
      border-radius: 999px;
      background: var(--primary);
    }
    .pl-bar-fg.completed { background: #10b981; }
    .pl-bar-fg.quick_preview { background: #f59e0b; }
    .pl-meta {
      font-size: 12px;
      color: var(--muted);
      display: flex;
      flex-wrap: wrap;
      gap: 10px;
    }
    .cron-bar {
      display: grid;
      grid-template-columns: 160px 130px 1fr auto;
      gap: 10px;
      align-items: end;
    }
    @media (max-width: 820px) { .cron-bar { grid-template-columns: 1fr; } }

    /* Push Queue List */
    .queue-list { display: flex; flex-direction: column; gap: 8px; }
    .job-card {
      border: 1px solid var(--border);
      border-radius: 10px;
      padding: 11px 14px;
      background: var(--card);
      display: flex;
      flex-direction: column;
      gap: 9px;
    }
    .job-card.is-error { border-color: var(--danger-border); background: var(--card); }
    .job-card.is-suspended { border-color: var(--warning-border); background: var(--card); }
    .job-head {
      display: flex;
      align-items: center;
      justify-content: space-between;
      gap: 12px;
      min-height: 28px;
    }
    .job-meta {
      display: flex;
      align-items: center;
      gap: 8px;
      min-width: 0;
      flex: 1;
    }
    .job-code {
      font: 600 13.5px/1 var(--mono);
      color: var(--fg-strong);
      min-width: 96px;
      white-space: nowrap;
    }
    .job-summary {
      font-size: 12px;
      color: var(--subtle);
      overflow: hidden;
      text-overflow: ellipsis;
      white-space: nowrap;
      min-width: 0;
    }
    .job-actions {
      display: flex;
      align-items: center;
      gap: 6px;
      flex: none;
    }
    .job-err {
      font-size: 12.5px;
      color: var(--danger-fg);
      background: var(--danger-bg);
      border: 1px solid var(--danger-border);
      border-radius: 8px;
      padding: 7px 10px;
      word-break: break-word;
    }
    .job-repair {
      display: flex;
      align-items: center;
      gap: 8px;
      flex-wrap: wrap;
    }
    .job-repair input {
      flex: 1;
      min-width: 240px;
      height: var(--ctrl-h);
      font-family: var(--mono);
      font-size: 12px;
    }
    .logs {
      font: 11.5px/1.55 var(--mono);
      color: var(--muted);
      background: var(--surface);
      border: 1px solid var(--border);
      border-radius: 8px;
      padding: 8px 10px;
      max-height: 150px;
      overflow-y: auto;
      white-space: pre-wrap;
      word-break: break-all;
    }

    /* Media Library Table */
    .table-wrap {
      overflow-x: auto;
      border: 1px solid var(--border);
      border-radius: 10px;
    }
    table {
      width: 100%;
      border-collapse: collapse;
      table-layout: fixed;
      font-size: 13px;
    }
    th, td {
      padding: 10px 14px;
      border-bottom: 1px solid var(--border);
      vertical-align: middle;
    }
    tbody tr:last-child td { border-bottom: none; }
    tbody tr:hover { background: var(--accent); }
    th {
      font-size: 12px;
      font-weight: 500;
      color: var(--muted);
      background: var(--surface);
      text-align: left;
      white-space: nowrap;
    }
    th.col-code, td.col-code { width: 178px; }
    th.col-pick, td.col-pick { width: 180px; }
    th.col-size, td.col-size { width: 98px; text-align: right; white-space: nowrap; }
    th.col-act, td.col-act { width: 224px; text-align: right; }
    td.col-file {
      overflow: hidden;
      text-overflow: ellipsis;
      white-space: nowrap;
    }
    td.col-pick {
      color: var(--muted);
      overflow: hidden;
      text-overflow: ellipsis;
      white-space: nowrap;
    }
    .code-cell {
      display: inline-flex;
      align-items: center;
      gap: 6px;
      max-width: 100%;
      white-space: nowrap;
    }
    .row-actions {
      display: inline-flex;
      align-items: center;
      justify-content: flex-end;
      gap: 6px;
      white-space: nowrap;
    }
    .pager {
      display: flex;
      align-items: center;
      justify-content: space-between;
      gap: 12px;
      flex-wrap: wrap;
      padding-top: 2px;
    }
    .pager-controls {
      display: flex;
      align-items: center;
      gap: 6px;
    }
    .pager-controls .btn { height: 30px; padding: 0 10px; font-size: 12px; }
    .pager-controls input {
      width: 58px;
      height: 30px;
      padding: 0 6px;
      text-align: center;
      font-size: 12px;
    }

    .probe-out {
      font: 12px/1.55 var(--mono);
      padding: 10px 12px;
      border-radius: 8px;
      border: 1px solid var(--border);
      background: var(--surface);
      white-space: pre-wrap;
      word-break: break-all;
    }
    .ua-strip {
      display: flex;
      align-items: center;
      gap: 8px;
      padding-top: 2px;
      font-size: 12px;
      color: var(--subtle);
      overflow: hidden;
    }
    .ua-strip span {
      overflow: hidden;
      text-overflow: ellipsis;
      white-space: nowrap;
    }

    .toast {
      position: fixed;
      right: 20px;
      bottom: 20px;
      z-index: 99;
      background: var(--primary);
      color: var(--primary-fg);
      padding: 9px 14px;
      border-radius: 10px;
      font-size: 13px;
      display: none;
      box-shadow: 0 10px 28px rgba(0, 0, 0, 0.22);
    }

    @media (max-width: 960px) {
      .shell { grid-template-columns: 1fr; }
      .sidebar {
        position: static;
        height: auto;
        border-right: none;
        border-bottom: 1px solid var(--border);
        padding: 12px 14px;
        gap: 10px;
      }
      .nav { flex-direction: row; overflow-x: auto; gap: 4px; }
      .nav-btn { width: auto; flex: none; }
      .sidebar-foot { display: none; }
      .header-inner { padding: 0 16px; }
      .content { padding: 18px 16px 40px; }
      .kpi-grid { grid-template-columns: repeat(2, minmax(0, 1fr)); }
      .grid-2, .form-grid-3, .form-grid-2 { grid-template-columns: 1fr; }
      table { table-layout: auto; }
    }

    /* AVScan & MTT Panels */
    .av-dropzone {
      border: 1.5px dashed var(--border-strong);
      border-radius: 12px;
      padding: 20px 16px;
      background: var(--surface);
      display: flex;
      flex-direction: column;
      align-items: center;
      justify-content: center;
      gap: 8px;
      text-align: center;
      cursor: pointer;
      transition: border-color 0.15s ease, background 0.15s ease;
    }
    .av-dropzone:hover, .av-dropzone.is-drag {
      border-color: var(--primary);
      background: var(--accent-strong);
    }
    .av-preview-wrap {
      display: flex;
      align-items: center;
      gap: 14px;
      padding: 10px 12px;
      border-radius: 10px;
      border: 1px solid var(--border);
      background: var(--surface);
    }
    .av-preview-img {
      width: 112px;
      height: 74px;
      object-fit: cover;
      border-radius: 8px;
      border: 1px solid var(--border);
      background: var(--card);
    }
    .av-hot-bar { display: flex; flex-wrap: wrap; gap: 7px; align-items: center; }
    .av-hot-item {
      display: inline-flex;
      align-items: stretch;
      border-radius: 999px;
      border: 1px solid var(--border);
      background: var(--surface);
      overflow: hidden;
      transition: border-color 0.15s ease, background 0.15s ease;
    }
    .av-hot-item:hover { border-color: var(--border-strong); }
    .av-hot-item.is-selected {
      border-color: var(--primary);
      background: var(--accent-strong);
      box-shadow: 0 0 0 1px var(--primary);
    }
    .av-hot-play {
      border: none;
      background: transparent;
      color: var(--fg);
      padding: 4px 7px 4px 9px;
      cursor: pointer;
      display: inline-flex;
      align-items: center;
      justify-content: center;
      font-size: 11px;
      border-right: 1px solid var(--border);
    }
    .av-hot-play:hover { background: var(--primary); color: var(--primary-fg); }
    .av-hot-main {
      border: none;
      background: transparent;
      color: var(--fg);
      padding: 4px 10px 4px 8px;
      cursor: pointer;
      display: inline-flex;
      align-items: center;
      gap: 5px;
      font-size: 12px;
    }
    .av-hot-main:hover { background: var(--accent-strong); }
    .av-hot-dot {
      width: 7px;
      height: 7px;
      border-radius: 999px;
      background: var(--success);
      flex: none;
    }
    .av-hot-watched {
      font-size: 10px;
      color: var(--success-fg);
      font-weight: 700;
    }
    .av-hot-preview {
      margin-top: 10px;
      padding: 12px;
      border-radius: 12px;
      border: 1px solid var(--border);
      background: var(--surface);
      display: flex;
      flex-direction: column;
      gap: 10px;
    }
    .av-hot-preview-body {
      display: flex;
      gap: 14px;
      align-items: flex-start;
      flex-wrap: wrap;
    }
    .av-hot-cover {
      width: 156px;
      aspect-ratio: 3 / 2;
      object-fit: cover;
      border-radius: 8px;
      border: 1px solid var(--border);
      background: var(--card);
      flex: none;
    }
    .av-actor-list { display: flex; flex-wrap: wrap; gap: 5px; align-items: center; }
    .av-actor-chip {
      display: inline-flex;
      align-items: center;
      gap: 3px;
      padding: 2px 8px;
      border-radius: 999px;
      border: 1px solid var(--border);
      background: var(--surface);
      color: var(--fg);
      font-size: 11.5px;
    }
    .av-actor-fav {
      border-color: var(--warning-border);
      background: var(--warning-bg);
      color: var(--warning-fg);
      font-weight: 600;
    }
    .av-actor-blk {
      opacity: 0.62;
      text-decoration: line-through;
      border-color: var(--danger-border);
      background: var(--danger-bg);
      color: var(--danger-fg);
    }
    .av-job-bar {
      padding: 7px 10px;
      border-radius: 8px;
      border: 1px solid var(--border);
      background: var(--surface);
      display: flex;
      align-items: center;
      justify-content: space-between;
      gap: 8px;
      font-size: 12px;
      flex-wrap: wrap;
    }
    .av-job-bar.is-ok { border-color: var(--success-border); background: var(--success-bg); color: var(--success-fg); }
    .av-job-bar.is-warn { border-color: var(--warning-border); background: var(--warning-bg); color: var(--warning-fg); }
    .av-job-bar.is-err { border-color: var(--danger-border); background: var(--danger-bg); color: var(--danger-fg); }
    .av-mag-drawer {
      padding: 10px 12px;
      border-radius: 10px;
      border: 1px solid var(--border);
      background: var(--surface);
      display: flex;
      flex-direction: column;
      gap: 8px;
    }
    .av-mag-row {
      display: flex;
      align-items: center;
      justify-content: space-between;
      gap: 10px;
      padding: 7px 9px;
      border-radius: 8px;
      border: 1px solid var(--border);
      background: var(--card);
      flex-wrap: wrap;
    }
    .av-mag-title {
      font-size: 12.5px;
      color: var(--fg-strong);
      word-break: break-all;
      flex: 1;
      min-width: 220px;
    }
    .av-mag-tags { display: flex; flex-wrap: wrap; gap: 4px; margin-top: 3px; }
    .av-tag-mini {
      padding: 1px 6px;
      border-radius: 5px;
      font-size: 11px;
      border: 1px solid var(--border);
      background: var(--surface);
      color: var(--muted);
    }
    .av-tag-mini.is-hi { border-color: var(--success-border); background: var(--success-bg); color: var(--success-fg); font-weight: 600; }
    .av-result-card {
      border: 1px solid var(--border);
      border-radius: 12px;
      padding: 14px;
      background: var(--card);
      display: flex;
      flex-direction: column;
      gap: 10px;
    }
    .av-frame-grid {
      display: grid;
      grid-template-columns: repeat(auto-fill, minmax(170px, 1fr));
      gap: 10px;
    }
    .av-frame-item {
      border: 1px solid var(--border);
      border-radius: 10px;
      overflow: hidden;
      background: var(--surface);
      display: flex;
      flex-direction: column;
    }
    .av-frame-item img {
      width: 100%;
      aspect-ratio: 16 / 9;
      object-fit: cover;
      background: var(--accent);
      display: block;
    }
    .av-frame-meta {
      padding: 6px 8px;
      display: flex;
      justify-content: space-between;
      align-items: center;
      font-size: 12px;
      color: var(--muted);
    }
    .mtt-url-row {
      display: flex;
      gap: 8px;
      align-items: center;
    }
    .mtt-url-row input { flex: 1; }
    .mtt-pre {
      margin: 0;
      padding: 10px 12px;
      border-radius: 10px;
      border: 1px solid var(--border);
      background: var(--surface);
      font-size: 12px;
      line-height: 1.5;
      overflow-x: auto;
      white-space: pre-wrap;
      word-break: break-all;
    }
    .mtt-tag-list { display: flex; flex-wrap: wrap; gap: 6px; }
  </style>
</head>
<body>
  <div class="shell">
    <aside class="sidebar">
      <div class="brand">
        <span class="brand-mark">115</span>
        <span class="brand-title">dbemby-115</span>
        <span id="verPill" class="brand-ver">v0.1.0</span>
      </div>

      <nav class="nav" aria-label="控制台板块">
        <button type="button" class="nav-btn is-active" data-nav="overview">
          <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"><rect x="3" y="3" width="7" height="7" rx="1.5"/><rect x="14" y="3" width="7" height="7" rx="1.5"/><rect x="14" y="14" width="7" height="7" rx="1.5"/><rect x="3" y="14" width="7" height="7" rx="1.5"/></svg>
          <span>概览</span>
        </button>
        <button type="button" class="nav-btn" data-nav="gallery">
          <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"><rect x="2.5" y="4" width="19" height="16" rx="2"/><path d="M2.5 15l5-5 4 4 3-3 7 7"/><circle cx="8.5" cy="8.5" r="1.4"/></svg>
          <span>媒体库</span>
          <span id="navGalleryBadge" class="nav-badge">0</span>
        </button>
        <button type="button" class="nav-btn" data-nav="playlog">
          <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"><circle cx="12" cy="12" r="9"/><polyline points="12 7 12 12 15.5 14"/></svg>
          <span>播放记录</span>
          <span id="navPlaylogBadge" class="nav-badge">0</span>
        </button>
        <button type="button" class="nav-btn" data-nav="queue">
          <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"><path d="M12 13v8"/><path d="M4 14.9A7 7 0 1 1 15.7 8h1.8a4.5 4.5 0 0 1 2.5 8.2"/><path d="m8 17 4-4 4 4"/></svg>
          <span>推送队列</span>
          <span id="navQueueBadge" class="nav-badge" hidden>0</span>
        </button>
        <button type="button" class="nav-btn" data-nav="library">
          <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"><path d="M4 19.5v-15A2.5 2.5 0 0 1 6.5 2H20v20H6.5a2.5 2.5 0 0 1 0-5H20"/></svg>
          <span>媒体索引</span>
          <span id="navLibBadge" class="nav-badge">0</span>
        </button>
        <button type="button" class="nav-btn" data-nav="trailers">
          <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"><polygon points="6 4 20 12 6 20 6 4"/></svg>
          <span>预告片库</span>
          <span id="navTrailerBadge" class="nav-badge">0</span>
        </button>
        <button type="button" class="nav-btn" data-nav="avscan">
          <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"><circle cx="11" cy="11" r="7"/><path d="m20 20-3.5-3.5"/><path d="M8.5 11h5"/><path d="M11 8.5v5"/></svg>
          <span>以图搜番</span>
          <span id="navAvscanBadge" class="nav-badge" hidden>0</span>
        </button>
        <button type="button" class="nav-btn" data-nav="mttlite">
          <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"><polygon points="12 2 2 7 12 12 22 7 12 2"/><polyline points="2 17 12 22 22 17"/><polyline points="2 12 12 17 22 12"/></svg>
          <span>MTT</span>
          <span id="navMttBadge" class="nav-badge" hidden>-</span>
        </button>
        <button type="button" class="nav-btn" data-nav="emby">
          <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"><polygon points="12 2 21 7 21 17 12 22 3 17 3 7 12 2"/><polygon points="10 8.5 16.5 12 10 15.5 10 8.5" fill="currentColor"/></svg>
          <span>Emby 对接</span>
          <span id="navEmbyBadge" class="nav-badge" hidden>0</span>
        </button>
        <button type="button" class="nav-btn" data-nav="settings">
          <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"><circle cx="12" cy="12" r="3"/><path d="M19.4 15a1.65 1.65 0 0 0 .33 1.82l.06.06a2 2 0 1 1-2.83 2.83l-.06-.06a1.65 1.65 0 0 0-1.82-.33 1.65 1.65 0 0 0-1 1.51V21a2 2 0 1 1-4 0v-.09A1.65 1.65 0 0 0 9 19.4a1.65 1.65 0 0 0-1.82.33l-.06.06a2 2 0 1 1-2.83-2.83l.06-.06a1.65 1.65 0 0 0 .33-1.82 1.65 1.65 0 0 0-1.51-1H3a2 2 0 1 1 0-4h.09A1.65 1.65 0 0 0 4.6 9a1.65 1.65 0 0 0-.33-1.82l-.06-.06a2 2 0 1 1 2.83-2.83l.06.06a1.65 1.65 0 0 0 1.82.33H9a1.65 1.65 0 0 0 1-1.51V3a2 2 0 1 1 4 0v.09a1.65 1.65 0 0 0 1 1.51 1.65 1.65 0 0 0 1.82-.33l.06-.06a2 2 0 1 1 2.83 2.83l-.06.06a1.65 1.65 0 0 0-.33 1.82V9c.26.6.85 1 1.51 1H21a2 2 0 1 1 0 4h-.09a1.65 1.65 0 0 0-1.51 1z"/></svg>
          <span>系统与账号</span>
        </button>
      </nav>

      <div class="sidebar-foot">
        <div class="sys-card">
          <div class="sys-line">
            <span id="authPill" class="pill warn"><span class="dot"></span>检测中</span>
            <span id="authModeTag" class="sys-key mono">-</span>
          </div>
          <div class="sys-line">
            <span class="sys-key">内存占用</span>
            <span id="memPill" class="sys-val">-- MB</span>
          </div>
        </div>
        <a id="installScriptBtn" class="btn btn-primary btn-block" href="/javdb-helper.user.js" target="_blank" rel="noopener">安装 / 更新油猴</a>
      </div>
    </aside>

    <div class="main">
      <header class="header">
        <div class="header-inner">
          <h1 id="pageTitle" class="header-title">概览</h1>
          <div class="header-actions">
            <button id="headerTokenWarnBtn" type="button" class="btn btn-sm btn-danger" hidden>需填对接 Token · 前往设置</button>
          </div>
        </div>
      </header>

      <main class="content">
        <!-- SECTION 1: OVERVIEW -->
        <section id="sec-overview" class="section is-active">
          <div id="overviewAlert" class="alert-banner" hidden>
            <span id="overviewAlertText">有异常任务待处理</span>
            <button id="jumpQueueErrBtn" type="button" class="btn btn-sm btn-danger">前往处理</button>
          </div>

          <div class="kpi-grid">
            <div class="kpi">
              <span class="kpi-label">已索引视频 / 番号</span>
              <span id="stCount" class="kpi-val">-</span>
              <span id="stCodesSub" class="kpi-foot">-</span>
            </div>
            <div class="kpi">
              <span class="kpi-label">302 / 预告热缓存</span>
              <span id="stCache" class="kpi-val">-</span>
              <span id="stTrailerSub" class="kpi-foot">-</span>
            </div>
            <div class="kpi">
              <span class="kpi-label">115 离线配额</span>
              <span id="stQuota" class="kpi-val">-</span>
              <span id="stAccountSub" class="kpi-foot">-</span>
            </div>
            <div class="kpi">
              <span class="kpi-label">推送队列</span>
              <span id="stQueueSummary" class="kpi-val">0</span>
              <span id="stQueueSub" class="kpi-foot">全部空闲</span>
            </div>
          </div>

          <div class="card">
            <div class="card-head">
              <h2>快速提交推送</h2>
              <div class="row">
                <span id="ovRootBadge" class="pill mono">/nsfw/dbemby</span>
                <button id="ovSyncBtn" type="button" class="btn btn-sm">全库同步 115</button>
              </div>
            </div>
            <div class="row">
              <input id="pushCode" placeholder="番号，如 JUR-952" style="width:168px" class="mono" />
              <input id="pushMagnet" placeholder="粘贴 magnet:?xt=urn:btih:... 或 ed2k:// 链接" style="flex:1;min-width:240px" class="mono" />
              <button id="pushBtn" type="button" class="btn btn-primary">提交推送</button>
            </div>
            <div class="ua-strip mono">
              <span id="uaInfo">已学习播放器 UA：-</span>
            </div>
          </div>
        </section>

        <!-- SECTION 1B: MEDIA GALLERY (CARD VIEW) -->
        <section id="sec-gallery" class="section">
          <div class="card gal-toolbar">
            <div class="gal-top-row">
              <div class="gal-search-wrap">
                <input id="galSearchInput" placeholder="搜索番号 / 标题 / 演员 / 标签 / 片商（空格可多词组合）" />
                <div class="tabs" id="galFilterTabs">
                  <button type="button" class="tab-btn active" data-gfilter="all">全部</button>
                  <button type="button" class="tab-btn" data-gfilter="vr">VR</button>
                  <button type="button" class="tab-btn" data-gfilter="multipart">多 P</button>
                  <button type="button" class="tab-btn" data-gfilter="fav_actor">收藏演员</button>
                  <button type="button" class="tab-btn" data-gfilter="missing_meta">缺元数据</button>
                </div>
              </div>
              <div class="row">
                <select id="galSortSelect" style="width:112px">
                  <option value="updated">最新入库</option>
                  <option value="release">发售日期</option>
                  <option value="code">番号排序</option>
                  <option value="size">体积优先</option>
                </select>
                <select id="galPageSizeSelect" style="width:102px">
                  <option value="12">12 部 / 页</option>
                  <option value="24" selected>24 部 / 页</option>
                  <option value="48">48 部 / 页</option>
                </select>
                <span id="galMetaCoverage" class="pill mono">元数据 0/0</span>
                <button id="galNsfwBtn" type="button" class="btn nsfw-eye-btn" title="NSFW 隐私开关：开启后隐藏媒体库全部图片"></button>
                <button id="galRefreshMissingBtn" type="button" class="btn btn-primary" title="并发抓取缺失作品的 DMM 封面直链、演员与标签（不存本地图片）">补全元数据</button>
                <button id="galRefreshAllBtn" type="button" class="btn btn-sm" title="全量重新拉取并合并所有入库作品的 DMM 元数据">全量刷新</button>
              </div>
            </div>

            <div id="galActiveFilters" class="gal-active-filters" hidden></div>

            <div id="galFacetsBox" class="gal-facets" hidden>
              <div class="gal-facet-row">
                <span class="gal-facet-label">年份</span>
                <div id="galYearFacets" class="gal-facet-chips is-expanded"></div>
              </div>
              <div class="gal-facet-row">
                <span class="gal-facet-label">分组</span>
                <div id="galGroupFacets" class="gal-facet-chips is-expanded"></div>
                <button id="galCreateGroupBtn" type="button" class="btn btn-sm">+ 新建分组</button>
              </div>
              <div class="gal-facet-row">
                <span class="gal-facet-label">演员</span>
                <div id="galActorFacets" class="gal-facet-chips"></div>
                <button id="galToggleActorsBtn" type="button" class="btn btn-sm">展开</button>
              </div>
              <div id="galSeriesFacetRow" class="gal-facet-row" hidden>
                <span class="gal-facet-label">系列</span>
                <div id="galSeriesFacets" class="gal-facet-chips"></div>
                <button id="galToggleSeriesBtn" type="button" class="btn btn-sm">展开</button>
              </div>
              <div class="gal-facet-row">
                <span class="gal-facet-label">标签</span>
                <div id="galTagFacets" class="gal-facet-chips"></div>
                <button id="galToggleTagsBtn" type="button" class="btn btn-sm">展开</button>
              </div>
            </div>
          </div>

          <div id="galGrid" class="gal-grid">
            <div class="card"><p class="sub">正在加载媒体库…</p></div>
          </div>

          <div class="card">
            <div class="pager">
              <span id="galPagerInfo" class="sub mono">-</span>
              <div class="pager-controls">
                <button id="galPgFirst" type="button" class="btn">首页</button>
                <button id="galPgPrev" type="button" class="btn">上一页</button>
                <input id="galPgJump" type="number" min="1" class="mono" aria-label="跳转页码" />
                <button id="galPgNext" type="button" class="btn">下一页</button>
                <button id="galPgLast" type="button" class="btn">末页</button>
              </div>
            </div>
          </div>
        </section>

        <!-- SECTION 1C: INTEGRATED PLAYBACK HISTORY (PAGINATED + 5-FIELD CRON AUTO-CLEAN) -->
        <section id="sec-playlog" class="section">
          <div class="kpi-grid">
            <div class="kpi">
              <span class="kpi-label">累计记录作品</span>
              <span id="plTotal" class="kpi-val">0</span>
              <span class="kpi-foot">MPV 实时对齐</span>
            </div>
            <div class="kpi">
              <span class="kpi-label">继续观看（支持续播）</span>
              <span id="plInProg" class="kpi-val">0</span>
              <span class="kpi-foot">实看 ≥12s 且未播完</span>
            </div>
            <div class="kpi">
              <span class="kpi-label">已看完 (≥88%)</span>
              <span id="plDone" class="kpi-val">0</span>
              <span class="kpi-foot">完整观看</span>
            </div>
            <div class="kpi">
              <span class="kpi-label">快览 / 瞬关 (&lt;12s)</span>
              <span id="plQuick" class="kpi-val">0</span>
              <span class="kpi-foot">支持一键清理</span>
            </div>
          </div>

          <div class="card">
            <div class="card-head">
              <h2>自动定期清理播放记录（天 / 周 / 月 / 5 字段 Cron）</h2>
              <span id="plCronNextPill" class="pill mono">未启用</span>
            </div>
            <div class="cron-bar">
              <div class="field">
                <label for="plCleanMode">清理周期</label>
                <select id="plCleanMode">
                  <option value="off">关闭自动清理</option>
                  <option value="daily">每天（0 4 * * *）</option>
                  <option value="weekly">每周（0 4 * * 1）</option>
                  <option value="monthly">每月（0 4 1 * *）</option>
                  <option value="cron">自定义 5 字段 Cron</option>
                </select>
              </div>
              <div class="field">
                <label for="plKeepDays">保留天数（0=全删）</label>
                <input id="plKeepDays" type="number" min="0" max="3650" value="30" class="mono" />
              </div>
              <div class="field">
                <label for="plCronExpr">5 字段 Cron（分 时 日 月 周）</label>
                <input id="plCronExpr" class="mono" placeholder="0 4 * * *" />
              </div>
              <div class="row">
                <button id="plSaveCronBtn" type="button" class="btn btn-primary">保存策略</button>
                <button id="plRunCronBtn" type="button" class="btn">立即清理</button>
              </div>
            </div>
            <div id="plCronMeta" class="sub">提示：5 字段依次为「分钟(0-59) 小时(0-23) 日(1-31) 月(1-12) 星期(0-6, 0=周日)」，如每天凌晨 4 点为 <code>0 4 * * *</code>。</div>
          </div>

          <div class="card">
            <div class="toolbar">
              <div class="row">
                <span id="plSsePill" class="pill warn"><span class="dot"></span>连接中</span>
                <input id="plSearchInput" placeholder="搜索番号 / 文件名…" style="width:210px" />
                <div class="tabs" id="plStatusTabs">
                  <button type="button" class="tab-btn active" data-plst="all">全部</button>
                  <button type="button" class="tab-btn" data-plst="in_progress">继续观看</button>
                  <button type="button" class="tab-btn" data-plst="completed">已看完</button>
                  <button type="button" class="tab-btn" data-plst="quick_preview">快览 / 瞬关</button>
                </div>
              </div>
              <div class="row">
                <select id="plPageSizeSelect" style="width:106px">
                  <option value="20" selected>20 条 / 页</option>
                  <option value="50">50 条 / 页</option>
                  <option value="100">100 条 / 页</option>
                </select>
                <button id="plClearQuickBtn" type="button" class="btn">清理快览</button>
                <button id="plClearAllBtn" type="button" class="btn btn-danger">一键删除全部</button>
              </div>
            </div>

            <div id="plList" class="pl-list"><p class="sub">加载中…</p></div>

            <div class="pager">
              <span id="plPagerInfo" class="sub mono">-</span>
              <div class="pager-controls">
                <button id="plPgFirst" type="button" class="btn">首页</button>
                <button id="plPgPrev" type="button" class="btn">上一页</button>
                <input id="plPgJump" type="number" min="1" class="mono" aria-label="播放记录跳转页码" />
                <button id="plPgNext" type="button" class="btn">下一页</button>
                <button id="plPgLast" type="button" class="btn">末页</button>
              </div>
            </div>
          </div>
        </section>

        <!-- SECTION 2: QUEUE & ERRORS -->
        <section id="sec-queue" class="section">
          <div class="card">
            <div class="toolbar">
              <div class="tabs" id="queueFilterTabs">
                <button type="button" class="tab-btn active" data-qfilter="all">全部</button>
                <button type="button" class="tab-btn" data-qfilter="active">运行 / 排队</button>
                <button type="button" class="tab-btn" data-qfilter="suspended">挂起中</button>
                <button type="button" class="tab-btn" data-qfilter="error">失败待处理</button>
                <button type="button" class="tab-btn" data-qfilter="done">已完成</button>
              </div>
              <div class="row">
                <button id="pollSuspBtn" type="button" class="btn">检查挂起进度</button>
                <button id="clearDoneJobsBtn" type="button" class="btn">清理已完成</button>
              </div>
            </div>
            <div id="jobsList" class="queue-list"><p class="sub">暂无任务</p></div>
          </div>
        </section>

        <!-- SECTION 3: MEDIA LIBRARY (PAGINATED) -->
        <section id="sec-library" class="section">
          <div class="card">
            <div class="toolbar">
              <div class="row">
                <input id="searchInput" placeholder="搜索番号 / 文件名 / PickCode" style="width:240px" />
                <div class="tabs" id="libFilterTabs">
                  <button type="button" class="tab-btn active" data-lfilter="all">全部</button>
                  <button type="button" class="tab-btn" data-lfilter="vr">VR</button>
                  <button type="button" class="tab-btn" data-lfilter="2d">2D</button>
                  <button type="button" class="tab-btn" data-lfilter="multipart">多 P</button>
                </div>
              </div>
              <div class="row">
                <select id="pageSizeSelect" style="width:106px">
                  <option value="20">20 条 / 页</option>
                  <option value="50" selected>50 条 / 页</option>
                  <option value="100">100 条 / 页</option>
                </select>
                <button id="syncBtn" type="button" class="btn">全库同步 115</button>
              </div>
            </div>

            <div class="table-wrap">
              <table>
                <thead>
                  <tr>
                    <th class="col-code">番号</th>
                    <th>文件名</th>
                    <th class="col-pick">PickCode</th>
                    <th class="col-size">大小</th>
                    <th class="col-act">操作</th>
                  </tr>
                </thead>
                <tbody id="itemsBody"><tr><td colspan="5" class="sub">加载中…</td></tr></tbody>
              </table>
            </div>

            <div class="pager">
              <span id="pagerInfo" class="sub mono">-</span>
              <div class="pager-controls">
                <button id="pgFirst" type="button" class="btn">首页</button>
                <button id="pgPrev" type="button" class="btn">上一页</button>
                <input id="pgJump" type="number" min="1" class="mono" aria-label="跳转页码" />
                <button id="pgNext" type="button" class="btn">下一页</button>
                <button id="pgLast" type="button" class="btn">末页</button>
              </div>
            </div>
          </div>
        </section>

        <!-- SECTION 4: TRAILERS DB -->
        <section id="sec-trailers" class="section">
          <div class="kpi-grid">
            <div class="kpi">
              <span class="kpi-label">已索引预告作品</span>
              <span id="trItems" class="kpi-val">-</span>
              <span class="kpi-foot">SQLite 持久化目录</span>
            </div>
            <div class="kpi">
              <span class="kpi-label">有效热链接</span>
              <span id="trWarm" class="kpi-val">-</span>
              <span class="kpi-foot">命中缓存直接起播</span>
            </div>
            <div class="kpi">
              <span class="kpi-label">官方无预告 (24h)</span>
              <span id="trNoSample" class="kpi-val">-</span>
              <span class="kpi-foot">负缓存自动熔断</span>
            </div>
            <div class="kpi">
              <span class="kpi-label">厂牌前缀库</span>
              <span id="trPrefixes" class="kpi-val">-</span>
              <span id="trLearnedSub" class="kpi-foot">-</span>
            </div>
          </div>

          <div class="card">
            <div class="card-head">
              <h2>即时查测番号预告</h2>
              <button id="testTrailerBtn" type="button" class="btn btn-sm">测试 DMM 连通</button>
            </div>
            <div class="row">
              <input id="probeCodeInput" class="mono" placeholder="输入番号，如 DSVR-1650" style="width:260px" />
              <label class="check-chip"><input id="probeForce" type="checkbox" /><span>强制刷新</span></label>
              <button id="probeRunBtn" type="button" class="btn btn-primary">查测</button>
            </div>
            <div id="probeOut" class="probe-out" hidden></div>
          </div>

          <div class="card">
            <div class="card-head">
              <h2>DMM 预告代理与缓存</h2>
              <button id="clearTrailerCacheBtn" type="button" class="btn btn-sm">清空热缓存与负缓存</button>
            </div>
            <div class="form-grid-2">
              <div class="field">
                <label for="cfgTrailerProxy">DMM 上游代理地址（留空由 LE 直连）</label>
                <input id="cfgTrailerProxy" class="mono" placeholder="留空直连；支持正向代理 http://IP:端口 / socks5h://... 或反代模板" />
              </div>
              <div class="field">
                <label for="cfgTrailerToken">上游代理 Token（可选）</label>
                <div class="row-nowrap">
                  <input id="cfgTrailerToken" class="mono" type="password" style="flex:1" autocomplete="off" placeholder="留空不鉴权" />
                  <button id="clearProxyTokenBtn" type="button" class="btn" hidden>清除</button>
                </div>
              </div>
            </div>
            <label class="check-line">
              <div>
                <div style="font-weight:500;font-size:13px;color:var(--fg-strong)">服务端代理预告片视频流</div>
                <div class="sub">经本机 /api/trailer/video 转发 DMM MP4（JavDB 为 HTTPS 页面，局域网纯 HTTP 地址需配合 HTTPS 反代或 127.0.0.1 转发才能在网页端生效）</div>
              </div>
              <input id="cfgTrailerProxyVideo" type="checkbox" />
            </label>
            <div class="card-foot">
              <button id="saveTrailerCfgBtn" type="button" class="btn btn-primary">保存预告设置</button>
            </div>
          </div>
        </section>

        <!-- SECTION 5: SETTINGS & ACCOUNT -->
        <section id="sec-settings" class="section">
          <div id="tokenCard" class="card">
            <div class="card-head">
              <div>
                <h2>对接 Token</h2>
                <div class="sub" style="margin-top:2px">由服务端配置（DBEMBY_API_TOKEN 或首次启动自动生成），控制台、JavDB 油猴脚本、MTT / Emby Webhook 与 MCP 共用这同一个 Token。</div>
              </div>
              <span id="tokenStatusPill" class="pill warn"><span class="dot"></span>检测中</span>
            </div>
            <div class="token-row">
              <input id="tokenInput" type="password" autocomplete="off" placeholder="输入服务端 API Token" class="mono" />
              <button id="toggleTokenVisBtn" type="button" class="btn" title="显示或隐藏 Token">显隐</button>
              <button id="copyTokenBtn" type="button" class="btn" title="复制 Token">复制</button>
              <button id="saveTokenBtn" type="button" class="btn btn-primary">保存 Token</button>
            </div>
          </div>

          <div class="grid-2">
            <!-- 115 Auth -->
            <div class="card">
              <div class="card-head">
                <h2>115 账号登录</h2>
                <div class="row">
                  <button id="refreshAuthBtn" type="button" class="btn btn-sm">刷新</button>
                  <button id="logoutBtn" type="button" class="btn btn-sm btn-danger">退出</button>
                </div>
              </div>
              <p id="authInfo" class="sub">-</p>
              <div class="tabs">
                <button id="tabQR" type="button" class="tab-btn active">扫码登录</button>
                <button id="tabCookie" type="button" class="tab-btn">手动 Cookie</button>
              </div>
              <div id="paneQR" style="display:flex;flex-direction:column;gap:12px;flex:1">
                <div class="field">
                  <label for="qrApp">扫码登录通道</label>
                  <div class="row-nowrap">
                    <select id="qrApp" style="flex:1">
                      <option value="alipaymini">alipaymini（支付宝小程序 · 推荐）</option>
                      <option value="tv">tv（电视端）</option>
                      <option value="qandroid">qandroid（独立安卓）</option>
                      <option value="wechatmini">wechatmini（微信小程序）</option>
                      <option value="android">android</option>
                      <option value="ios">ios</option>
                      <option value="web">web</option>
                    </select>
                    <button id="qrBtn" type="button" class="btn btn-primary">生成二维码</button>
                  </div>
                </div>
                <div id="qrBox" class="qr-box" hidden>
                  <img id="qrImg" alt="115 QR Code" />
                  <div>
                    <div id="qrStatus" style="font-weight:600;color:var(--fg-strong)">等待扫码…</div>
                    <p class="sub" style="margin-top:4px">115 App 扫码确认后自动持久化保存。</p>
                  </div>
                </div>
              </div>
              <div id="paneCookie" hidden style="display:flex;flex-direction:column;gap:10px;flex:1">
                <textarea id="cookieInput" placeholder="粘贴完整 Cookie 串或 JSON，自动提取 UID / CID / SEID / KID"></textarea>
                <div class="form-grid-2">
                  <input id="ckUID" class="mono" placeholder="UID（必填）" />
                  <input id="ckCID" class="mono" placeholder="CID（必填）" />
                  <input id="ckSEID" class="mono" placeholder="SEID（必填）" />
                  <input id="ckKID" class="mono" placeholder="KID（选填）" />
                </div>
                <div class="card-foot">
                  <button id="importCookieBtn" type="button" class="btn btn-primary">验证并保存 Cookie</button>
                </div>
              </div>
            </div>

            <!-- General & Player Settings -->
            <div class="card">
              <div class="card-head">
                <h2>归档、队列与播放器</h2>
                <span id="settingsHint" class="pill">未加载</span>
              </div>
              <div class="form-grid-2">
                <div class="field">
                  <label for="cfgRoot">115 归档根目录</label>
                  <input id="cfgRoot" class="mono" placeholder="nsfw/dbemby" />
                </div>
                <div class="field">
                  <label for="cfgMinSize">小文件阈值 (MB)</label>
                  <input id="cfgMinSize" class="mono" type="number" min="0" max="100000" />
                </div>
                <div class="field">
                  <label for="cfgSuspendAfter">离线挂起秒数</label>
                  <input id="cfgSuspendAfter" class="mono" type="number" min="5" max="300" />
                </div>
                <div class="field">
                  <label for="cfgSuspendPoll">挂起轮询间隔 (秒)</label>
                  <input id="cfgSuspendPoll" class="mono" type="number" min="5" max="300" />
                </div>
                <div class="field">
                  <label for="cfgAdminPlayer">2D 默认播放器</label>
                  <select id="cfgAdminPlayer">
                    <option value="mpv">MPV (mpv://)</option>
                    <option value="mpv-handler">MPV (mpv-handler://)</option>
                    <option value="potplayer">PotPlayer (potplayer://)</option>
                    <option value="vlc">VLC (vlc://)</option>
                    <option value="copy">仅复制 302 短链</option>
                  </select>
                </div>
                <div class="field">
                  <label for="cfgAdminVrPlayer">VR / 3D 独立播放器</label>
                  <select id="cfgAdminVrPlayer">
                    <option value="">跟随 2D 播放器</option>
                    <option value="potplayer">PotPlayer (potplayer://)</option>
                    <option value="mpv">MPV (mpv://)</option>
                    <option value="mpv-handler">MPV (mpv-handler://)</option>
                    <option value="vlc">VLC (vlc://)</option>
                    <option value="copy">仅复制 302 短链</option>
                  </select>
                </div>
              </div>
              <label class="check-line">
                <div>
                  <div style="font-weight:500;font-size:13px;color:var(--fg-strong)">多窗口打开播放器</div>
                  <div class="sub">播放 A 时再点 B，新开第二个 MPV / PotPlayer 窗口同时播放</div>
                </div>
                <input id="cfgMultiWindow" type="checkbox" checked />
              </label>
              <label class="check-line">
                <div>
                  <div style="font-weight:500;font-size:13px;color:var(--fg-strong)">详情页自动执行 4 站稳定磁力聚合搜索</div>
                  <div class="sub">开启后打开 JavDB 作品页自动并发聚合 Sukebei / U3C3 / U9A9 / ØMagnet</div>
                </div>
                <input id="cfgMagnetAutoSearch" type="checkbox" />
              </label>
              <div class="card-foot">
                <button id="saveSettingsBtn" type="button" class="btn btn-primary">保存并热生效</button>
              </div>
            </div>
          </div>

          <!-- Magnet Auto-Select Priority Rules Card -->
          <div class="card">
            <div class="card-head">
              <div>
                <h2>一键入库磁力优先级规则（115 / Emby 共用）</h2>
                <div class="sub" style="margin-top:2px">从上到下依次筛选：同分自动进入下一优先级；始终自动避开纯字幕与低于阈值的样本。进入详情页预热即锁定最优磁力，点击马上推送。</div>
              </div>
              <span id="magnetPrioCountPill" class="pill mono">0 条规则</span>
            </div>
            <div id="magnetPrioList" class="prio-rule-list"></div>
            <div class="row" style="justify-content:space-between;flex-wrap:wrap;gap:8px">
              <div class="prio-presets">
                <span class="sub">快捷预设：</span>
                <button type="button" class="btn btn-sm" data-prio-preset="ltx_size">LTX → 体积大</button>
                <button type="button" class="btn btn-sm" data-prio-preset="ltx_sub_size">LTX → 中字 → 体积大</button>
                <button type="button" class="btn btn-sm" data-prio-preset="sub_hd_size">中字 → 高清 → 体积大</button>
                <button type="button" class="btn btn-sm" data-prio-preset="vr_8k_size">8K → VR → 体积大</button>
                <button type="button" class="btn btn-sm btn-subtle" data-prio-preset="clear">清空</button>
              </div>
              <div class="row">
                <button id="addMagnetPrioBtn" type="button" class="btn btn-sm">+ 添加优先级</button>
                <button id="saveMagnetPrioBtn" type="button" class="btn btn-primary">保存优先级规则</button>
              </div>
            </div>
          </div>

          <!-- Title Translation Card -->
          <div class="card">
            <div class="card-head">
              <h2>标题翻译（Google 免费 / OpenAI 兼容）</h2>
              <div class="row">
                <span id="transStatsPill" class="pill mono">缓存 0 条</span>
                <button id="clearTransCacheBtn" type="button" class="btn btn-sm">清空译文缓存</button>
                <button id="testTransBtn" type="button" class="btn btn-sm">测试翻译</button>
              </div>
            </div>
            <div class="form-grid-3">
              <div class="field">
                <label for="cfgTranslateMode">翻译触发模式</label>
                <select id="cfgTranslateMode">
                  <option value="click">点击翻译（标题旁显示译按钮）</option>
                  <option value="auto">自动翻译（详情页与列表可见卡片）</option>
                  <option value="off">关闭</option>
                </select>
              </div>
              <div class="field">
                <label for="cfgTranslateProvider">翻译引擎</label>
                <select id="cfgTranslateProvider">
                  <option value="google">Google 免费翻译（免 Key）</option>
                  <option value="openai">OpenAI 兼容接口</option>
                </select>
              </div>
              <div class="field">
                <label for="cfgTranslateLang">目标语言</label>
                <select id="cfgTranslateLang">
                  <option value="zh-CN">简体中文 (zh-CN)</option>
                  <option value="zh-TW">繁體中文 (zh-TW)</option>
                  <option value="en">English (en)</option>
                </select>
              </div>
            </div>
            <div id="openaiCfgBox" hidden style="display:flex;flex-direction:column;gap:12px">
              <div class="form-grid-3">
                <div class="field">
                  <label for="cfgOpenAIBase">API Base URL</label>
                  <input id="cfgOpenAIBase" class="mono" placeholder="https://api.openai.com/v1" />
                </div>
                <div class="field">
                  <label for="cfgOpenAIModel">模型名称</label>
                  <input id="cfgOpenAIModel" class="mono" placeholder="gpt-4o-mini / deepseek-chat" />
                </div>
                <div class="field">
                  <label for="cfgOpenAIKey">API Key（仅保存在服务端）</label>
                  <div class="row-nowrap">
                    <input id="cfgOpenAIKey" class="mono" type="password" style="flex:1" autocomplete="off" placeholder="sk-..." />
                    <button id="clearOpenAIKeyBtn" type="button" class="btn" hidden>清除</button>
                  </div>
                </div>
              </div>
              <div class="field">
                <label for="cfgOpenAIPrompt">自定义系统提示词（可选，留空用内置提示词）</label>
                <input id="cfgOpenAIPrompt" placeholder="留空使用内置日译中标题翻译提示词" />
              </div>
            </div>
            <div id="transTestOut" class="probe-out" hidden></div>
            <div class="card-foot">
              <button id="saveTranslateBtn" type="button" class="btn btn-primary">保存翻译设置</button>
            </div>
          </div>

          <!-- Cross-Device Favorite & Blocked Actors Card -->
          <div class="card">
            <div class="card-head">
              <h2>收藏与屏蔽演员（跨设备同步）</h2>
              <div class="row">
                <span id="actorsStatsPill" class="pill mono">收藏 0 · 屏蔽 0</span>
                <button id="refreshActorsBtn" type="button" class="btn btn-sm">刷新</button>
              </div>
            </div>
            <div class="row-nowrap">
              <input id="actorAddInput" style="flex:1" placeholder="输入演员姓名（如 松本いちか），可直接添加至收藏或屏蔽列表…" />
              <button id="addFavActorBtn" type="button" class="btn btn-primary">★ 收藏演员</button>
              <button id="addBlkActorBtn" type="button" class="btn btn-danger">⊘ 屏蔽演员</button>
            </div>
            <div class="actor-cols">
              <div class="actor-col">
                <div class="actor-col-head"><span>★ 收藏演员（列表金色高亮）</span><span id="favActorsCount" class="mono sub">0</span></div>
                <div id="favActorsList" class="actor-chip-list"><span class="actor-empty">暂无收藏演员，可在 JavDB 详情页点击演员资料卡一键收藏</span></div>
              </div>
              <div class="actor-col">
                <div class="actor-col-head"><span>⊘ 屏蔽演员（列表自动隐藏）</span><span id="blkActorsCount" class="mono sub">0</span></div>
                <div id="blkActorsList" class="actor-chip-list"><span class="actor-empty">暂无屏蔽演员</span></div>
              </div>
            </div>
          </div>
        </section>

        <!-- SECTION 6: AVSCAN IMAGE SEARCH -->
        <section id="sec-avscan" class="section">
          <div class="kpi-grid">
            <div class="kpi">
              <span class="kpi-label">今日检索总量</span>
              <span id="avStatDaily" class="kpi-val">-</span>
              <span id="avStatDailyDate" class="kpi-foot">avscan.cc 公开统计</span>
            </div>
            <div class="kpi">
              <span class="kpi-label">已收录作品数</span>
              <span id="avStatTitles" class="kpi-val">-</span>
              <span class="kpi-foot">全库番号索引</span>
            </div>
            <div class="kpi">
              <span class="kpi-label">已索引视频帧</span>
              <span id="avStatFrames" class="kpi-val">-</span>
              <span class="kpi-foot">支持截图与封面匹配</span>
            </div>
            <div class="kpi">
              <span class="kpi-label">本机识图历史</span>
              <span id="avStatHistory" class="kpi-val">0</span>
              <span class="kpi-foot">SQLite 自动持久化</span>
            </div>
          </div>

          <div class="card">
            <div class="card-head">
              <div>
                <h2>今日热搜番号</h2>
                <div class="sub" style="margin-top:2px">点左侧 ▶ 直接播预告片 · 点番号展开作品速览与 115 播放/入库 · 绿点表示已在 115 库</div>
              </div>
              <button id="avRefreshStatsBtn" type="button" class="btn btn-sm">刷新统计</button>
            </div>
            <div id="avHotBar" class="av-hot-bar"><span class="sub">加载中…</span></div>
            <div id="avHotPreview" class="av-hot-preview" hidden></div>
          </div>

          <div class="tabs">
            <button id="tabAvSearch" type="button" class="tab-btn active">以图搜番</button>
            <button id="tabAvHistory" type="button" class="tab-btn">识图历史</button>
            <button id="tabAvSettings" type="button" class="tab-btn">代理与参数</button>
          </div>

          <div id="paneAvSearch" style="display:flex;flex-direction:column;gap:16px">
            <div class="card">
              <div class="card-head">
                <h2>上传截图或输入图片直链</h2>
                <span class="sub">支持 JPG / PNG / WEBP（&le; 8MB），也支持直接 Ctrl+V 粘贴剪贴板截图</span>
              </div>
              <input id="avFileInput" type="file" accept="image/jpeg,image/png,image/webp,image/gif" hidden />
              <div id="avDropzone" class="av-dropzone" tabindex="0" role="button" aria-label="选择或拖拽截图">
                <div style="font-weight:600;color:var(--fg-strong)">点击选择图片、拖拽到此处，或按 Ctrl+V 粘贴截图</div>
                <div class="sub">默认按 avscan.cc 前端规格等比缩放到 1024px + JPEG 0.85 上传，识别后自动比对 115 在库状态</div>
              </div>
              <div id="avPreviewWrap" class="av-preview-wrap" hidden>
                <img id="avPreviewImg" class="av-preview-img" alt="待识别图片预览" />
                <div style="flex:1;min-width:0">
                  <div id="avPreviewName" style="font-weight:600;font-size:13px;color:var(--fg-strong);overflow:hidden;text-overflow:ellipsis;white-space:nowrap"></div>
                  <div id="avPreviewMeta" class="sub mono"></div>
                </div>
                <button id="avClearFileBtn" type="button" class="btn btn-sm">清除图片</button>
              </div>
              <div class="field">
                <label for="avImageUrlInput">或输入远程图片 URL（防 SSRF 公网校验）</label>
                <input id="avImageUrlInput" class="mono" placeholder="https://example.com/screenshot.jpg" />
              </div>
              <div class="row" style="justify-content:space-between;flex-wrap:wrap">
                <div class="row">
                  <label class="check-chip"><input id="avOptCompress" type="checkbox" checked /><span>等比压缩 1024px JPEG</span></label>
                  <label class="check-chip"><input id="avOptForce" type="checkbox" /><span>跳过缓存强制重识</span></label>
                </div>
                <button id="avRunSearchBtn" type="button" class="btn btn-primary">开始以图搜番</button>
              </div>
            </div>

            <div id="avResultWrap" class="card" hidden>
              <div class="card-head">
                <h2>识别结果</h2>
                <span id="avResultMeta" class="sub mono"></span>
              </div>
              <div id="avResultsList" style="display:flex;flex-direction:column;gap:12px"></div>
            </div>
          </div>

          <div id="paneAvHistory" style="display:none;flex-direction:column;gap:16px">
            <div class="card">
              <div class="card-head">
                <h2>本机识图历史</h2>
                <div class="row">
                  <input id="avHistQuery" placeholder="按番号或文件名过滤" style="width:200px" />
                  <button id="avHistRefreshBtn" type="button" class="btn btn-sm">刷新</button>
                  <button id="avHistClearBtn" type="button" class="btn btn-sm btn-danger">清空历史</button>
                </div>
              </div>
              <div style="overflow-x:auto">
                <table>
                  <thead>
                    <tr>
                      <th>时间</th>
                      <th>文件名</th>
                      <th>最高命中番号</th>
                      <th>相似度</th>
                      <th>候选数</th>
                      <th>操作</th>
                    </tr>
                  </thead>
                  <tbody id="avHistTbody">
                    <tr><td colspan="6" class="sub" style="text-align:center;padding:18px">暂无历史记录</td></tr>
                  </tbody>
                </table>
              </div>
              <div id="avHistPager" class="row" style="justify-content:space-between;align-items:center;margin-top:8px" hidden>
                <span id="avHistPageInfo" class="sub mono"></span>
                <div class="row">
                  <button id="avHistPrevBtn" type="button" class="btn btn-sm">上一页</button>
                  <button id="avHistNextBtn" type="button" class="btn btn-sm">下一页</button>
                </div>
              </div>
            </div>
          </div>

          <div id="paneAvSettings" style="display:none;flex-direction:column;gap:16px">
            <div class="card">
              <div class="card-head">
                <h2>AVScan 上游与预处理设置</h2>
                <div class="row">
                  <button id="avTestConnBtn" type="button" class="btn btn-sm">测试连通</button>
                  <button id="avClearCacheBtn" type="button" class="btn btn-sm">清缓存 / 重置 429</button>
                </div>
              </div>
              <div class="form-grid-2">
                <div class="field">
                  <label for="avCfgBaseUrl">AVScan 接口地址</label>
                  <input id="avCfgBaseUrl" class="mono" placeholder="https://avscan.cc" />
                </div>
                <div class="field">
                  <label for="avCfgProxyUrl">出站代理（可选，支持 http/socks5）</label>
                  <div class="row-nowrap">
                    <input id="avCfgProxyUrl" class="mono" style="flex:1" placeholder="留空直连，或 socks5://192.168.1.16:7890" />
                    <label class="check-chip"><input id="avCfgClearProxy" type="checkbox" /><span>清除代理</span></label>
                  </div>
                </div>
                <div class="field">
                  <label for="avCfgTimeout">请求超时（秒）</label>
                  <input id="avCfgTimeout" type="number" min="5" max="120" value="30" />
                </div>
                <div class="field">
                  <label for="avCfgMaxSide">压缩最长边（px）</label>
                  <input id="avCfgMaxSide" type="number" min="256" max="4096" value="1024" />
                </div>
                <div class="field">
                  <label for="avCfgQuality">JPEG 压缩质量（50-98）</label>
                  <input id="avCfgQuality" type="number" min="50" max="98" value="85" />
                </div>
                <div class="field">
                  <label for="avCfgHistoryLimit">历史保留条数</label>
                  <input id="avCfgHistoryLimit" type="number" min="0" max="2000" value="200" />
                </div>
              </div>
              <label class="check-line">
                <div>
                  <div style="font-weight:500;font-size:13px;color:var(--fg-strong)">默认启用前端规格压缩（1024px + JPEG 0.85）</div>
                  <div class="sub">显著减小上传体积与耗时；WebP 原图或解码异常时自动回退原图提交</div>
                </div>
                <input id="avCfgCompress" type="checkbox" checked />
              </label>
              <div id="avTestOut" class="probe-out" hidden></div>
              <div class="card-foot">
                <button id="avSaveCfgBtn" type="button" class="btn btn-primary">保存 AVScan 设置</button>
              </div>
            </div>
          </div>
        </section>

        <!-- SECTION 7: MTT-LITE GATEWAY -->
        <section id="sec-mttlite" class="section">
          <div class="kpi-grid">
            <div class="kpi">
              <span class="kpi-label">上游 MetaTube</span>
              <span id="mttStatMT" class="kpi-val">-</span>
              <span id="mttStatMTSub" class="kpi-foot">等待检测</span>
            </div>
            <div class="kpi">
              <span class="kpi-label">Emby / Jellyfin</span>
              <span id="mttStatMS" class="kpi-val">-</span>
              <span id="mttStatMSSub" class="kpi-foot">剧照与预告联动</span>
            </div>
            <div class="kpi">
              <span class="kpi-label">翻译缓存</span>
              <span id="mttStatTrans" class="kpi-val">0</span>
              <span class="kpi-foot">SQLite 持久化去重</span>
            </div>
            <div class="kpi">
              <span class="kpi-label">24h 网关 / Webhook</span>
              <span id="mttStatEvents" class="kpi-val">0 / 0</span>
              <span class="kpi-foot">实时事件计数</span>
            </div>
          </div>

          <div class="tabs">
            <button id="tabMttOverview" type="button" class="tab-btn active">观测台</button>
            <button id="tabMttTools" type="button" class="tab-btn">工具箱</button>
            <button id="tabMttSettings" type="button" class="tab-btn">网关设置</button>
            <button id="tabMttLogs" type="button" class="tab-btn">活动日志</button>
          </div>

          <div id="paneMttOverview" style="display:flex;flex-direction:column;gap:16px">
            <div class="card">
              <div class="card-head">
                <div>
                  <h2>Emby 侧零配置接入（仅需填写以下 2 个地址）</h2>
                  <div class="sub" style="margin-top:2px">Emby MetaTube 插件仅填「网关地址」并保持翻译/替换表/裁剪为默认关闭，所有刮削、翻译、替换表、源排序、封面裁剪与补剧照均在下方「网关设置」统一接管</div>
                </div>
                <div class="row">
                  <button id="mttRefreshHealthBtn" type="button" class="btn btn-sm">刷新状态</button>
                  <button id="mttBackupBtn" type="button" class="btn btn-sm">备份 mtt.db</button>
                </div>
              </div>
              <div class="field">
                <label>① Emby MetaTube 插件 Server 地址（当前子路径模式；若设置 MTT_LISTEN=:9300 则同时开放独立原生端口）</label>
                <div class="mtt-url-row">
                  <input id="mttGwUrl" class="mono" readonly />
                  <button id="mttCopyGwBtn" type="button" class="btn btn-sm">复制</button>
                </div>
              </div>
              <div class="field">
                <label>② Emby Webhook 回调地址（勾选 library.new：自动补高清剧照 + 防抖生成预告片）</label>
                <div class="mtt-url-row">
                  <input id="mttWhUrl" class="mono" readonly />
                  <button id="mttCopyWhBtn" type="button" class="btn btn-sm">复制</button>
                </div>
              </div>
              <div id="mttProvidersLine" class="sub mono"></div>
            </div>

            <div class="card">
              <div class="card-head">
                <h2>缓存域与冷却状态</h2>
                <button id="mttClearAllCacheBtn" type="button" class="btn btn-sm btn-danger">清空全部缓存</button>
              </div>
              <div style="overflow-x:auto">
                <table>
                  <thead>
                    <tr>
                      <th>缓存域</th>
                      <th>条目数</th>
                      <th>磁盘占用</th>
                      <th>操作</th>
                    </tr>
                  </thead>
                  <tbody id="mttCacheTbody">
                    <tr><td colspan="4" class="sub" style="text-align:center;padding:16px">加载中…</td></tr>
                  </tbody>
                </table>
              </div>
            </div>
          </div>

          <div id="paneMttTools" style="display:none;flex-direction:column;gap:16px">
            <div class="card">
              <div class="card-head">
                <h2>番号清洗、源排序与预告片一站式诊断</h2>
                <span class="sub">8 阶段去牛皮癣 / CID 解码 / MetaTube 实时搜索 / DMM &amp; r18 预告片解析</span>
              </div>
              <div class="row" style="flex-wrap:wrap">
                <input id="mttCleanInput" class="mono" style="flex:1;min-width:260px" placeholder="例如：[hhd800.com]@SSIS-001-C.mp4 或 4k2.me@juvr00294_1_8k.strm" value="[hhd800.com]@SSIS-001-C.mp4" />
                <label class="check-chip"><input id="mttCleanLive" type="checkbox" checked /><span>实时搜索</span></label>
                <label class="check-chip"><input id="mttCleanTrailer" type="checkbox" checked /><span>解析预告片</span></label>
                <button id="mttCleanRunBtn" type="button" class="btn btn-primary">开始诊断</button>
              </div>
              <div id="mttCleanResult" hidden style="display:flex;flex-direction:column;gap:10px">
                <div id="mttCleanBadges" class="mtt-tag-list"></div>
                <div id="mttCleanHitsWrap"></div>
                <div id="mttCleanTrailerWrap"></div>
              </div>
            </div>

            <div class="grid-2">
              <div class="card">
                <div class="card-head">
                  <h2>独立预告片解析 &amp; 冷却</h2>
                  <button id="mttClearCooldownBtn" type="button" class="btn btn-sm">清空冷却</button>
                </div>
                <div class="row">
                  <input id="mttTrNum" class="mono" style="flex:1" placeholder="输入番号，如 SSIS-001" />
                  <button id="mttTrResolveBtn" type="button" class="btn btn-primary">解析</button>
                </div>
                <div id="mttTrOut" class="probe-out" hidden></div>
              </div>

              <div class="card">
                <div class="card-head">
                  <h2>Emby / Jellyfin 维护工具</h2>
                  <button id="mttMsRefreshBtn" type="button" class="btn btn-sm">刷新媒体库</button>
                </div>
                <div class="row" style="flex-wrap:wrap">
                  <input id="mttMsItemId" class="mono" style="flex:1;min-width:140px" placeholder="Item ID（留空则扫描全库）" />
                  <input id="mttMsLimit" type="number" min="1" max="500" value="20" style="width:84px" title="扫描上限" />
                  <label class="check-chip"><input id="mttMsForce" type="checkbox" /><span>强制覆盖</span></label>
                </div>
                <div class="row" style="flex-wrap:wrap">
                  <button id="mttMsEnrichBtn" type="button" class="btn btn-primary">补齐高清剧照</button>
                  <button id="mttMsTrailerBtn" type="button" class="btn">触发 Generate Trailers</button>
                  <button id="mttMsActorBtn" type="button" class="btn">补齐演员头像</button>
                </div>
                <div id="mttMsToolOut" class="probe-out" hidden></div>
              </div>
            </div>
          </div>

          <div id="paneMttSettings" style="display:none;flex-direction:column;gap:16px">
            <div class="card">
              <div class="card-head">
                <h2>上游 MetaTube 与网络设置</h2>
                <button id="mttTestMTBtn" type="button" class="btn btn-sm">测试 MetaTube 连通</button>
              </div>
              <div class="form-grid-2">
                <div class="field">
                  <label for="mttCfgMtUrl">上游 metatube-server 地址</label>
                  <input id="mttCfgMtUrl" class="mono" placeholder="http://127.0.0.1:18080" />
                </div>
                <div class="field">
                  <label for="mttCfgMtToken">MetaTube Bearer Token（可选）</label>
                  <input id="mttCfgMtToken" class="mono" type="password" autocomplete="off" placeholder="留空不修改已有密钥" />
                </div>
                <div class="field">
                  <label for="mttCfgProxy">出站代理（内网/Docker 服务名自动直连）</label>
                  <input id="mttCfgProxy" class="mono" placeholder="socks5://192.168.1.16:7890" />
                </div>
                <div class="field">
                  <label for="mttCfgPublicUrl">对外可达网关基址（写入 .strm 预告片）</label>
                  <input id="mttCfgPublicUrl" class="mono" placeholder="http://192.168.1.164:11513/mtt" />
                </div>
              </div>
              <div id="mttTestMTOut" class="probe-out" hidden></div>
            </div>

            <div class="card">
              <div class="card-head">
                <h2>Emby / Jellyfin 联动设置</h2>
                <button id="mttTestMSBtn" type="button" class="btn btn-sm">测试媒体服务器</button>
              </div>
              <div class="form-grid-2">
                <div class="field">
                  <label for="mttCfgMsType">服务器类型</label>
                  <select id="mttCfgMsType">
                    <option value="none">关闭（none）</option>
                    <option value="emby">Emby</option>
                    <option value="jellyfin">Jellyfin</option>
                  </select>
                </div>
                <div class="field">
                  <label for="mttCfgMsUrl">服务器地址</label>
                  <input id="mttCfgMsUrl" class="mono" placeholder="http://192.168.1.164:8096" />
                </div>
                <div class="field">
                  <label for="mttCfgMsKey">API Key</label>
                  <input id="mttCfgMsKey" class="mono" type="password" autocomplete="off" placeholder="留空不修改已有密钥" />
                </div>
                <div class="field">
                  <label for="mttCfgMaxStills">最大补图张数 / Webhook 防抖秒数</label>
                  <div class="row-nowrap">
                    <input id="mttCfgMaxStills" type="number" min="1" max="20" value="8" style="flex:1" title="最大剧照张数" />
                    <input id="mttCfgDebounce" type="number" min="3" max="300" value="15" style="flex:1" title="防抖秒数" />
                  </div>
                </div>
              </div>
              <label class="check-line">
                <div>
                  <div style="font-weight:500;font-size:13px;color:var(--fg-strong)">入库时自动补齐缺失演员头像</div>
                  <div class="sub">Webhook 触发后异步补齐缺失头像（每次最多 25 位）</div>
                </div>
                <input id="mttCfgAutoActor" type="checkbox" />
              </label>
              <div id="mttTestMSOut" class="probe-out" hidden></div>
            </div>

            <div class="card">
              <div class="card-head">
                <h2>预告片代理、翻译与清洗规则</h2>
                <button id="mttTestTransBtn" type="button" class="btn btn-sm">测试翻译</button>
              </div>
              <div class="form-grid-2">
                <div class="field">
                  <label for="mttCfgTransEngine">翻译主引擎 / 备选引擎</label>
                  <div class="row-nowrap">
                    <select id="mttCfgTransEngine" style="flex:1" title="主翻译引擎">
                      <option value="googlefree">googlefree（免密钥）</option>
                      <option value="openai">openai（OpenAI 兼容 API）</option>
                      <option value="deepl">deepl</option>
                      <option value="google">google（官方 API）</option>
                      <option value="baidu">baidu（百度翻译）</option>
                    </select>
                    <select id="mttCfgTransFallback" style="flex:1" title="主引擎失败时自动兜底">
                      <option value="googlefree">兜底: googlefree</option>
                      <option value="">不启用兜底</option>
                      <option value="openai">兜底: openai</option>
                      <option value="deepl">兜底: deepl</option>
                      <option value="google">兜底: google</option>
                      <option value="baidu">兜底: baidu</option>
                    </select>
                  </div>
                </div>
                <div class="field">
                  <label for="mttCfgTransLang">目标语言 / 翻译超时(秒)</label>
                  <div class="row-nowrap">
                    <input id="mttCfgTransLang" class="mono" style="flex:1" value="zh-CN" placeholder="zh-CN" />
                    <input id="mttCfgTransTimeout" type="number" min="5" max="180" value="60" style="width:110px" title="翻译请求超时秒数" />
                  </div>
                </div>
              </div>

              <div id="mttTransOpenAIBox" class="av-mag-drawer" hidden>
                <div style="font-weight:600;font-size:12.5px;color:var(--fg-strong)">OpenAI 兼容 API 参数（透传给 MetaTube /v1/translate）</div>
                <div class="form-grid-2">
                  <div class="field">
                    <label for="mttCfgOpenAIUrl">自定义 API 地址（Base URL）</label>
                    <input id="mttCfgOpenAIUrl" class="mono" placeholder="https://api.openai.com/v1（留空用 MetaTube 默认）" />
                  </div>
                  <div class="field">
                    <label for="mttCfgOpenAIModel">模型名称（Model）</label>
                    <input id="mttCfgOpenAIModel" class="mono" placeholder="例如：gpt-4o-mini / deepseek-chat / gemini-2.0-flash" />
                  </div>
                  <div class="field">
                    <label for="mttCfgOpenAIKey">API Key</label>
                    <div class="row-nowrap">
                      <input id="mttCfgOpenAIKey" class="mono" type="password" autocomplete="off" style="flex:1" placeholder="sk-..." />
                      <label class="check-chip"><input id="mttCfgClearOpenAIKey" type="checkbox" /><span>清除</span></label>
                    </div>
                  </div>
                  <div class="field">
                    <label for="mttCfgOpenAIPrompt">自定义系统提示词（可选）</label>
                    <input id="mttCfgOpenAIPrompt" placeholder="留空使用 MetaTube 内置翻译提示词" />
                  </div>
                </div>
              </div>

              <div id="mttTransDeepLBox" class="av-mag-drawer" hidden>
                <div style="font-weight:600;font-size:12.5px;color:var(--fg-strong)">DeepL API 参数</div>
                <div class="form-grid-2">
                  <div class="field">
                    <label for="mttCfgDeepLUrl">自定义 DeepL API 地址（可选）</label>
                    <input id="mttCfgDeepLUrl" class="mono" placeholder="https://api-free.deepl.com/v2/translate" />
                  </div>
                  <div class="field">
                    <label for="mttCfgDeepLKey">DeepL API Key</label>
                    <div class="row-nowrap">
                      <input id="mttCfgDeepLKey" class="mono" type="password" autocomplete="off" style="flex:1" placeholder="留空保持不变" />
                      <label class="check-chip"><input id="mttCfgClearDeepLKey" type="checkbox" /><span>清除</span></label>
                    </div>
                  </div>
                </div>
              </div>

              <div id="mttTransGoogleBox" class="av-mag-drawer" hidden>
                <div style="font-weight:600;font-size:12.5px;color:var(--fg-strong)">Google Cloud Translate API 参数</div>
                <div class="field">
                  <label for="mttCfgGoogleKey">Google API Key</label>
                  <div class="row-nowrap">
                    <input id="mttCfgGoogleKey" class="mono" type="password" autocomplete="off" style="flex:1" placeholder="留空保持不变" />
                    <label class="check-chip"><input id="mttCfgClearGoogleKey" type="checkbox" /><span>清除</span></label>
                  </div>
                </div>
              </div>

              <div id="mttTransBaiduBox" class="av-mag-drawer" hidden>
                <div style="font-weight:600;font-size:12.5px;color:var(--fg-strong)">百度翻译 API 参数</div>
                <div class="form-grid-2">
                  <div class="field">
                    <label for="mttCfgBaiduId">App ID</label>
                    <input id="mttCfgBaiduId" class="mono" placeholder="百度翻译 App ID" />
                  </div>
                  <div class="field">
                    <label for="mttCfgBaiduKey">App Key</label>
                    <div class="row-nowrap">
                      <input id="mttCfgBaiduKey" class="mono" type="password" autocomplete="off" style="flex:1" placeholder="留空保持不变" />
                      <label class="check-chip"><input id="mttCfgClearBaiduKey" type="checkbox" /><span>清除</span></label>
                    </div>
                  </div>
                </div>
              </div>

              <div id="mttTestTransOut" class="probe-out" hidden></div>

              <div class="form-grid-2">
                <div class="field">
                  <label for="mttCfgTrTimeout">预告流空闲超时(秒) / 冷却(分钟)</label>
                  <div class="row-nowrap">
                    <input id="mttCfgTrTimeout" type="number" min="5" max="180" value="30" style="flex:1" />
                    <input id="mttCfgTrCooldown" type="number" min="1" max="180" value="30" style="flex:1" />
                  </div>
                </div>
                <div class="field">
                  <label>说明</label>
                  <div class="sub" style="padding-top:6px">选择 OpenAI / DeepL / Google / 百度后上方自动展开对应自定义 API 与密钥编辑项。</div>
                </div>
              </div>
              <label class="check-line">
                <div>
                  <div style="font-weight:500;font-size:13px;color:var(--fg-strong)">启用网关全接管自动翻译（推荐 · Emby 插件内无需再配翻译）</div>
                  <div class="sub">开启后网关在返回作品信息给 Emby 前直接翻好中文并持久化缓存；即使 Emby 插件误开翻译也会自动防重复，不重复消耗 Token</div>
                </div>
                <input id="mttCfgTransOn" type="checkbox" />
              </label>
              <div class="row" style="flex-wrap:wrap">
                <label class="check-chip"><input id="mttCfgTransTitle" type="checkbox" checked /><span>自动翻译标题</span></label>
                <label class="check-chip"><input id="mttCfgTransSummary" type="checkbox" checked /><span>自动翻译简介</span></label>
              </div>
              <label class="check-line">
                <div>
                  <div style="font-weight:500;font-size:13px;color:var(--fg-strong)">启用预告片流代理模式（推荐）</div>
                  <div class="sub">经本机流式代理 MP4 Range / 重写 HLS 分片签名，关闭则仅 302 重定向</div>
                </div>
                <input id="mttCfgTrProxy" type="checkbox" checked />
              </label>
              <div class="form-grid-2">
                <div class="field">
                  <label for="mttCfgCleanWords">去牛皮癣关键词（每行一个）</label>
                  <textarea id="mttCfgCleanWords" rows="4" class="mono"></textarea>
                </div>
                <div class="field">
                  <label for="mttCfgCleanRegexes">去牛皮癣正则（每行一个）</label>
                  <textarea id="mttCfgCleanRegexes" rows="4" class="mono"></textarea>
                </div>
              </div>
            </div>

            <div class="card">
              <div class="card-head">
                <div>
                  <h2>MetaTube 插件全接管覆盖（模板 / 替换表 / 源排序 / 封面裁剪）</h2>
                  <div class="sub" style="margin-top:2px">以下设置全部在 MTT 网关层生效，Emby MetaTube 插件里留默认即可，无需两边重复维护</div>
                </div>
              </div>
              <div class="field">
                <label for="mttCfgTitleTpl">标题格式模板（留空保持清洗/翻译后原标题；支持 {number} {title} {actor} {actors} {date} {year} {maker} {series}）</label>
                <input id="mttCfgTitleTpl" class="mono" placeholder="例如：{number} {title}  或留空不套模板" />
              </div>
              <div class="form-grid-2">
                <div class="field">
                  <label for="mttCfgProvPrio">刮削源优先级（逗号分隔，靠前优先）</label>
                  <input id="mttCfgProvPrio" class="mono" placeholder="FANZA,MGS,FC2,SOD,PRESTIGE,JAV321,JAVBUS,JAVDB" />
                </div>
                <div class="field">
                  <label for="mttCfgProvDisabled">禁用刮削源黑名单（逗号分隔，留空不禁用）</label>
                  <input id="mttCfgProvDisabled" class="mono" placeholder="例如：JAVDB,DUGA" />
                </div>
              </div>
              <div class="form-grid-2">
                <div class="field">
                  <label for="mttCfgGenreSubs">类型 / 标签替换表（每行一条：原标签=新标签，等号后留空表示删除该标签）</label>
                  <textarea id="mttCfgGenreSubs" rows="4" class="mono" placeholder="単体作品=单体作品&#10;ハイビジョン="></textarea>
                </div>
                <div class="field">
                  <label for="mttCfgActorSubs">演员名替换表（每行一条：旧名/别名=标准名，等号后留空表示过滤）</label>
                  <textarea id="mttCfgActorSubs" rows="4" class="mono" placeholder="葵つかさ=葵司"></textarea>
                </div>
              </div>
              <label class="check-line">
                <div>
                  <div style="font-weight:500;font-size:13px;color:var(--fg-strong)">覆盖封面图裁剪与角标参数</div>
                  <div class="sub">开启后 Emby 请求 /v1/images/primary/* 时统一使用以下裁剪比例、位置、画质与角标参数</div>
                </div>
                <input id="mttCfgImgOverride" type="checkbox" />
              </label>
              <div id="mttImgOverrideBox" class="av-mag-drawer" hidden>
                <div class="form-grid-2">
                  <div class="field">
                    <label for="mttCfgImgRatio">封面宽高比（ratio，Emby 标准竖版约 0.7）</label>
                    <input id="mttCfgImgRatio" type="number" step="0.05" min="0" max="3" value="0.7" />
                  </div>
                  <div class="field">
                    <label for="mttCfgImgPos">水平裁剪位置（pos，-1=自动识别，0~1 手动位置）</label>
                    <input id="mttCfgImgPos" type="number" step="0.05" min="-1" max="1" value="-1" />
                  </div>
                  <div class="field">
                    <label for="mttCfgImgQuality">JPEG 输出画质（50-100）</label>
                    <input id="mttCfgImgQuality" type="number" min="50" max="100" value="90" />
                  </div>
                  <div class="field">
                    <label for="mttCfgImgBadge">角标模板 URL（badge，可选）</label>
                    <input id="mttCfgImgBadge" class="mono" placeholder="留空不加角标" />
                  </div>
                </div>
                <label class="check-chip" style="align-self:flex-start"><input id="mttCfgImgAuto" type="checkbox" checked /><span>启用智能裁剪（auto=true）</span></label>
              </div>
              <div class="card-foot">
                <button id="mttSaveCfgBtn" type="button" class="btn btn-primary">保存 MTT 设置</button>
              </div>
            </div>
          </div>

          <div id="paneMttLogs" style="display:none;flex-direction:column;gap:16px">
            <div class="card">
              <div class="card-head">
                <h2>MTT 活动日志</h2>
                <div class="row">
                  <select id="mttLogModFilter">
                    <option value="">全部模块</option>
                    <option value="gateway">gateway</option>
                    <option value="mediaserver">mediaserver</option>
                    <option value="settings">settings</option>
                    <option value="db">db</option>
                    <option value="system">system</option>
                  </select>
                  <button id="mttLogRefreshBtn" type="button" class="btn btn-sm">刷新</button>
                  <button id="mttLogExportBtn" type="button" class="btn btn-sm">导出脱敏日志</button>
                </div>
              </div>
              <div style="overflow-x:auto">
                <table>
                  <thead>
                    <tr>
                      <th style="width:165px">时间</th>
                      <th style="width:95px">模块</th>
                      <th style="width:72px">级别</th>
                      <th>消息</th>
                    </tr>
                  </thead>
                  <tbody id="mttLogsTbody">
                    <tr><td colspan="4" class="sub" style="text-align:center;padding:18px">暂无日志</td></tr>
                  </tbody>
                </table>
              </div>
            </div>
          </div>
        </section>

        <!-- SECTION 8: EMBY SERVER STRM & ZERO-TOUCH BOOTSTRAP -->
        <section id="sec-emby" class="section">
          <div class="kpi-grid">
            <div class="kpi">
              <span class="kpi-label">Emby 对接状态</span>
              <span id="embyStatState" class="kpi-val">-</span>
              <span id="embyStatServerSub" class="kpi-foot">等待检测</span>
            </div>
            <div class="kpi">
              <span class="kpi-label">Emby 已入库</span>
              <span id="embyStatReady" class="kpi-val">0</span>
              <span id="embyStatSub" class="kpi-foot">STRM 并发预刮削索引</span>
            </div>
            <div class="kpi">
              <span class="kpi-label">本地 STRM 根目录</span>
              <span id="embyStatDir" class="kpi-val mono" style="font-size:13px;word-break:break-all">-</span>
              <span id="embyStatMapSub" class="kpi-foot">与 Emby 容器共享目录</span>
            </div>
            <div class="kpi">
              <span class="kpi-label">并发预刮削策略</span>
              <span id="embyStatMode" class="kpi-val">NFO + 图 + 预告</span>
              <span class="kpi-foot">与 115 离线多线程并发，单目录秒扫</span>
            </div>
          </div>

          <div class="tabs">
            <button id="tabEmbyConfig" type="button" class="tab-btn active">连接与 STRM 设置</button>
            <button id="tabEmbyBootstrap" type="button" class="tab-btn">一键初始化新 Emby</button>
            <button id="tabEmbyItems" type="button" class="tab-btn">Emby 入库记录</button>
          </div>

          <div id="paneEmbyConfig" style="display:flex;flex-direction:column;gap:16px">
            <div class="card">
              <div class="card-head">
                <div>
                  <h2>Emby Server 连接与 STRM 目录映射</h2>
                  <div class="sub" style="margin-top:2px">点击 JavDB Emby 图标时并发执行 MTT 预刮削（NFO/封面/剧照/预告）与 115 离线，落地即写 STRM 并 O(1) 精准扫库</div>
                </div>
                <div class="row">
                  <button id="embyTestBtn" type="button" class="btn btn-sm">测试连通与目录</button>
                  <button id="embySyncBtn" type="button" class="btn btn-sm">同步 Emby 媒体库</button>
                  <button id="embyProbeAllBtn" type="button" class="btn btn-sm">补提取 MediaInfo</button>
                </div>
              </div>
              <label class="check-line">
                <div>
                  <div style="font-weight:500;font-size:13px;color:var(--fg-strong)">启用 Emby 极速 STRM 对接</div>
                  <div class="sub">开启后 JavDB 详情页将自动预热预告片与 MTT 元数据，点击 Emby 图标可一键并发入库</div>
                </div>
                <input id="embyCfgEnabled" type="checkbox" />
              </label>
              <div class="form-grid-2">
                <div class="field">
                  <label for="embyCfgServerUrl">Emby 内网 / API 地址</label>
                  <input id="embyCfgServerUrl" class="mono" placeholder="http://127.0.0.1:8096" />
                </div>
                <div class="field">
                  <label for="embyCfgPublicUrl">浏览器跳转地址（点击「已在 Emby」打开，留空同上）</label>
                  <input id="embyCfgPublicUrl" class="mono" placeholder="http://192.168.1.164:8096" />
                </div>
                <div class="field">
                  <label for="embyCfgApiKey">Emby API Key</label>
                  <div class="row-nowrap">
                    <input id="embyCfgApiKey" class="mono" type="password" autocomplete="off" style="flex:1" placeholder="留空保持不变" />
                    <label class="check-chip"><input id="embyCfgClearKey" type="checkbox" /><span>清除</span></label>
                  </div>
                </div>
                <div class="field">
                  <label for="embyCfgPlayBase">写入 .strm 的 302 播放基址（Emby 客户端可达）</label>
                  <input id="embyCfgPlayBase" class="mono" placeholder="http://192.168.1.164:11513" />
                </div>
                <div class="field">
                  <label for="embyCfgLocalDir">宿主机本地 STRM 写入目录</label>
                  <input id="embyCfgLocalDir" class="mono" placeholder="/opt/dbemby-115/data/strm" />
                </div>
                <div class="field">
                  <label for="embyCfgEmbyPath">Emby 容器内对应挂载路径</label>
                  <input id="embyCfgEmbyPath" class="mono" placeholder="/strm" />
                </div>
                <div class="field">
                  <label for="embyCfgLibName">目标电影媒体库名称</label>
                  <input id="embyCfgLibName" placeholder="JAV" />
                </div>
                <div class="field">
                  <label for="embyCfgLibId">媒体库 ItemId（可选，测试连通后可自动识别）</label>
                  <input id="embyCfgLibId" class="mono" placeholder="留空或填 ItemId" />
                </div>
              </div>
              <div class="row" style="flex-wrap:wrap;gap:10px">
                <label class="check-chip"><input id="embyCfgWriteNfo" type="checkbox" checked /><span>并发预写 movie.nfo</span></label>
                <label class="check-chip"><input id="embyCfgWriteArt" type="checkbox" checked /><span>并发下载封面与高清剧照</span></label>
                <label class="check-chip"><input id="embyCfgWriteTr" type="checkbox" checked /><span>写入本地 trailers/trailer.strm</span></label>
                <label class="check-chip"><input id="embyCfgMediaInfo" type="checkbox" checked /><span>入库后自动预提取 MediaInfo（秒起播）</span></label>
                <label class="check-chip"><input id="embyCfgAutoPlay" type="checkbox" /><span>入库 Emby 时自动拉起播放器起播（115 落地即播 + 并发入库 Emby）</span></label>
                <label class="check-chip"><input id="embyCfgSyncMtt" type="checkbox" checked /><span>自动同步地址/Key 到 MTT</span></label>
                <div class="row" style="gap:6px">
                  <span class="sub">剧照上限</span>
                  <input id="embyCfgMaxBd" type="number" min="0" max="15" value="6" style="width:68px" />
                </div>
              </div>
              <div id="embyTestOut" class="probe-out" hidden></div>
              <div class="card-foot">
                <button id="embySaveBtn" type="button" class="btn btn-primary">保存 Emby 设置</button>
              </div>
            </div>
          </div>

          <div id="paneEmbyBootstrap" style="display:none;flex-direction:column;gap:16px">
            <div class="card">
              <div class="card-head">
                <div>
                  <h2>小白零手动 · 一键初始化全新 Emby Server</h2>
                  <div class="sub" style="margin-top:2px">填入刚启动的空白 Emby 地址与期望账号，自动完成向导、创建管理员、提取持久 API Key、将扫库防抖调优至 2s、自动填写 MetaTube 网关地址与 Webhook、创建电影媒体库并回填全部配置</div>
                </div>
              </div>
              <div class="form-grid-2">
                <div class="field">
                  <label for="embyBootUrl">Emby 地址（API 可达）</label>
                  <input id="embyBootUrl" class="mono" placeholder="http://127.0.0.1:8096 或 http://192.168.1.164:18096" />
                </div>
                <div class="field">
                  <label for="embyBootPubUrl">浏览器访问地址（留空同上）</label>
                  <input id="embyBootPubUrl" class="mono" placeholder="http://192.168.1.164:8096" />
                </div>
                <div class="field">
                  <label for="embyBootUser">管理员用户名</label>
                  <input id="embyBootUser" class="mono" value="admin" placeholder="admin" />
                </div>
                <div class="field">
                  <label for="embyBootPass">管理员密码</label>
                  <input id="embyBootPass" type="password" autocomplete="new-password" placeholder="设置管理员密码" />
                </div>
                <div class="field">
                  <label for="embyBootLocalDir">宿主机 STRM 共享目录</label>
                  <input id="embyBootLocalDir" class="mono" placeholder="/opt/dbemby-115/data/strm" />
                </div>
                <div class="field">
                  <label for="embyBootEmbyPath">Emby 容器内挂载路径</label>
                  <input id="embyBootEmbyPath" class="mono" value="/strm" placeholder="/strm" />
                </div>
                <div class="field">
                  <label for="embyBootLibName">新建电影媒体库名称</label>
                  <input id="embyBootLibName" value="JAV" placeholder="JAV" />
                </div>
                <div class="field">
                  <label for="embyBootPlayBase">本机 302 播放与 MTT 对外基址</label>
                  <input id="embyBootPlayBase" class="mono" placeholder="http://192.168.1.164:11513（留空自动识别）" />
                </div>
              </div>
              <div id="embyBootOut" class="probe-out" hidden></div>
              <div class="card-foot">
                <button id="embyBootRunBtn" type="button" class="btn btn-primary">一键初始化并自动配置 Emby</button>
              </div>
            </div>

            <div class="card">
              <div class="card-head">
                <h2>Docker Compose 一键拉起 Emby + MetaTube 参考模板</h2>
                <button id="embyCopyComposeBtn" type="button" class="btn btn-sm">复制模板</button>
              </div>
              <pre id="embyComposeTpl" class="mtt-pre mono">services:
  metatube:
    image: ghcr.io/metatube-community/metatube-server:latest
    container_name: dbemby-metatube
    restart: unless-stopped
    ports: ["18080:8080"]
    volumes: ["./data/metatube:/config"]
    command: ["-dsn", "/config/metatube.db"]

  emby:
    image: amilys/embyserver:4.8.11.0
    container_name: dbemby-emby
    restart: unless-stopped
    ports: ["8096:8096"]
    environment: ["UID=0", "GID=0", "GIDLIST=0", "TZ=Asia/Shanghai"]
    volumes:
      - "./data/emby-config:/config"
      - "/opt/dbemby-115/data/strm:/strm"</pre>
            </div>
          </div>

          <div id="paneEmbyItems" style="display:none;flex-direction:column;gap:16px">
            <div class="card">
              <div class="card-head">
                <h2>Emby STRM 入库记录</h2>
                <div class="row" style="flex-wrap:wrap">
                  <input id="embyQuickCode" class="mono" style="width:140px" placeholder="输入已入库番号" />
                  <button id="embyQuickIngestBtn" type="button" class="btn btn-sm btn-primary">极速入库 Emby</button>
                  <input id="embyItemQuery" style="width:160px" placeholder="搜索番号或标题…" />
                  <button id="embyItemsRefreshBtn" type="button" class="btn btn-sm">刷新</button>
                </div>
              </div>
              <div style="overflow-x:auto">
                <table class="emby-table">
                  <thead>
                    <tr>
                      <th class="emby-col-code">番号</th>
                      <th class="emby-col-status">状态</th>
                      <th>标题 / 来源</th>
                      <th class="emby-col-files">STRM / 媒体信息</th>
                      <th class="emby-col-ms">耗时</th>
                      <th class="emby-col-act">操作</th>
                    </tr>
                  </thead>
                  <tbody id="embyItemsTbody">
                    <tr><td colspan="6" class="sub" style="text-align:center;padding:18px">暂无 Emby 入库记录</td></tr>
                  </tbody>
                </table>
              </div>
            </div>
          </div>
        </section>
      </main>
    </div>
  </div>
  <div id="trailerModal" class="trailer-modal-backdrop" hidden>
    <div class="trailer-modal-box" role="dialog" aria-modal="true" aria-label="预告片播放">
      <div class="trailer-modal-bar">
        <span id="trailerModalTitle" class="trailer-modal-title">预告片</span>
        <button id="trailerModalClose" type="button" class="trailer-modal-close" aria-label="关闭">×</button>
      </div>
      <div id="trailerModalStatus" class="trailer-modal-status">正在解析 DMM 预告片直链…</div>
      <video id="trailerModalVideo" class="trailer-modal-video" controls autoplay playsinline hidden></video>
    </div>
  </div>
  <div id="dmmBindModal" class="mini-modal-backdrop" hidden>
    <div class="mini-modal-card" role="dialog" aria-modal="true" aria-label="手动指定 DMM 链接">
      <div class="mini-modal-head">
        <h3 id="dmmBindTitle">手动指定 DMM 链接</h3>
        <button id="dmmBindClose" type="button" class="btn btn-sm">关闭</button>
      </div>
      <div class="sub">粘贴 FANZA / DMM 作品详情页网址（如 <code>https://video.dmm.co.jp/av/content/?id=...</code> 或 <code>cid=...</code>），也可直接输入 <code>content_id</code>。</div>
      <input id="dmmBindInput" class="mono" placeholder="https://www.dmm.co.jp/digital/videoa/-/detail/=/cid=..." />
      <div class="row" style="justify-content:flex-end">
        <button id="dmmBindSubmit" type="button" class="btn btn-primary">抓取并绑定</button>
      </div>
    </div>
  </div>
  <div id="groupAssignModal" class="mini-modal-backdrop" hidden>
    <div class="mini-modal-card" role="dialog" aria-modal="true" aria-label="设置作品分组">
      <div class="mini-modal-head">
        <h3 id="groupAssignTitle">设置作品分组</h3>
        <button id="groupAssignClose" type="button" class="btn btn-sm">关闭</button>
      </div>
      <div id="groupAssignList" class="grp-check-list"></div>
      <div class="row-nowrap">
        <input id="groupQuickNewInput" style="flex:1" placeholder="直接输入新分组名称并添加…" />
        <button id="groupQuickNewBtn" type="button" class="btn">新建并勾选</button>
      </div>
      <div class="row" style="justify-content:flex-end">
        <button id="groupAssignSave" type="button" class="btn btn-primary">保存分组</button>
      </div>
    </div>
  </div>
  <div id="deleteWorkModal" class="mini-modal-backdrop" hidden>
    <div class="mini-modal-card" role="dialog" aria-modal="true" aria-label="删除作品确认">
      <div class="mini-modal-head">
        <h3 id="delWorkTitle">删除作品</h3>
        <button id="delWorkClose" type="button" class="btn btn-sm">取消</button>
      </div>
      <div id="delWorkDesc" class="sub mono"></div>
      <div class="del-opt-list">
        <label class="del-opt-item">
          <input id="delOptLocal" type="checkbox" checked />
          <div>
            <div>移出本地媒体索引与 302 缓存</div>
            <div class="del-opt-sub">仅清理数据库索引，不动 115 网盘文件（全库同步可重新扫回）</div>
          </div>
        </label>
        <label class="del-opt-item">
          <input id="delOptEmby" type="checkbox" checked />
          <div>
            <div>同步移除 Emby STRM 并通知 Emby 移出媒体库</div>
            <div class="del-opt-sub">删除宿主机 STRM 目录、本地 Emby 记录并通知 Emby 自动刷新移除</div>
          </div>
        </label>
        <label id="delOpt115Wrap" class="del-opt-item">
          <input id="delOpt115" type="checkbox" />
          <div>
            <div>同时删除 115 网盘文件（移入 115 回收站）</div>
            <div class="del-opt-sub">仅允许删除归档根目录下的文件，并自动清理空番号目录；可在 115 回收站找回</div>
          </div>
        </label>
      </div>
      <div class="row" style="justify-content:flex-end">
        <button id="delWorkCancelBtn" type="button" class="btn">取消</button>
        <button id="delWorkConfirmBtn" type="button" class="btn btn-danger">确认删除</button>
      </div>
    </div>
  </div>
  <div id="toast" class="toast"></div>

  <script>
    const TOKEN_KEY = "dbemby_115_token";
    const $ = (id) => document.getElementById(id);
    let token = localStorage.getItem(TOKEN_KEY) || "";
    let authRequired = true;
    let adminPlayerScheme = "mpv";
    let adminVrPlayerScheme = "";
    let playerMultiWindow = true;
    let clearProxyTokenFlag = false;
    let clearOpenAIKeyFlag = false;
    let sse = null;

    const SECTION_TITLES = {
      overview: "概览",
      gallery: "媒体库",
      playlog: "播放记录",
      queue: "推送队列",
      library: "媒体索引",
      trailers: "预告片库",
      avscan: "以图搜番",
      mttlite: "MTT 增强网关",
      emby: "Emby 对接",
      settings: "系统与账号",
    };
    let currentSection = "overview";
    let galPage = 1;
    let galPageSize = 24;
    let galTotalPages = 1;
    let galFilter = "all";
    let galSort = "updated";
    let galActor = "";
    let galTag = "";
    let galSeries = "";
    let galYear = "";
    let galGroupId = 0;
    let galGroupsCache = [];
    let galNsfwHidden = localStorage.getItem("dbemby_gal_nsfw") === "1";
    let galSearchTimer = null;
    let galMetaPollTimer = null;

    let plPage = 1;
    let plPageSize = 20;
    let plTotalPages = 1;
    let plStatus = "all";
    let plSearchTimer = null;
    let plSSE = null;
    let queueFilter = "all";
    let libFilter = "all";
    let libPage = 1;
    let libPageSize = 50;
    let libTotalPages = 1;
    let libSearchTimer = null;
    const expandedLogIds = new Set();

    $("tokenInput").value = token;

    const PLAYER_LABELS = {
      mpv: "MPV",
      "mpv-handler": "MPV",
      potplayer: "PotPlayer",
      vlc: "VLC",
      copy: "复制短链",
    };

    function encodeUrlSafeBase64(text) {
      const bytes = new TextEncoder().encode(String(text || ""));
      let bin = "";
      for (let i = 0; i < bytes.length; i++) bin += String.fromCharCode(bytes[i]);
      return btoa(bin).replace(/\//g, "_").replace(/\+/g, "-").replace(/=+$/, "");
    }

    function effectiveScheme(isVr) {
      if (isVr && adminVrPlayerScheme) return adminVrPlayerScheme;
      return adminPlayerScheme || "mpv";
    }

    const VR_CODE_RE = /(?:^|[^A-Z0-9])(?:[A-Z0-9]{1,6}VR|VR[A-Z]{1,6}|VR)[-_]?\d{2,6}(?:$|[^A-Z0-9])/i;

    function buildPlayerHref(shortUrl, isVr) {
      const mode = effectiveScheme(isVr);
      if (mode === "copy") return shortUrl;
      const frag = "#dbemby_mode=" + (playerMultiWindow ? "new" : "reuse");
      const target = shortUrl.includes("#") ? shortUrl : (shortUrl + frag);
      if (mode === "mpv-handler") return "mpv-handler://play/" + encodeUrlSafeBase64(target);
      if (mode === "mpv" || mode === "potplayer") return mode + "://" + target;
      return mode + "://" + shortUrl;
    }

    function makePlayControl(shortUrl, labelCode, isVr) {
      const mode = effectiveScheme(isVr);
      if (mode === "copy") {
        const b = document.createElement("button");
        b.type = "button";
        b.className = "btn btn-sm btn-subtle";
        b.textContent = "复制短链";
        b.onclick = () => copyText(shortUrl, "已复制 " + labelCode + " 302 短链");
        return b;
      }
      const a = document.createElement("a");
      a.className = "btn btn-sm btn-subtle";
      a.href = buildPlayerHref(shortUrl, isVr);
      a.textContent = (PLAYER_LABELS[mode] || mode) + " 打开";
      return a;
    }

    async function copyText(text, okMsg) {
      try {
        if (navigator.clipboard && window.isSecureContext) {
          await navigator.clipboard.writeText(text);
          toast(okMsg);
          return;
        }
      } catch (_) {}
      const ta = document.createElement("textarea");
      ta.value = text;
      ta.style.position = "fixed";
      ta.style.opacity = "0";
      document.body.append(ta);
      ta.select();
      try {
        if (document.execCommand("copy")) toast(okMsg);
        else toast("复制失败，请手动复制");
      } catch (_) {
        toast("复制失败，请手动复制");
      } finally { ta.remove(); }
    }

    function toast(msg) {
      const el = $("toast");
      el.textContent = msg;
      el.style.display = "block";
      clearTimeout(el._t);
      el._t = setTimeout(() => { el.style.display = "none"; }, 2800);
    }

    async function api(path, opts = {}) {
      const headers = { ...(opts.headers || {}) };
      if (token) headers["Authorization"] = "Bearer " + token;
      if (opts.body && !(opts.body instanceof FormData) && !headers["Content-Type"]) {
        headers["Content-Type"] = "application/json";
      }
      const res = await fetch(path, { ...opts, headers });
      const data = await res.json().catch(() => ({}));
      if (!res.ok) throw new Error(data.error || ("HTTP " + res.status));
      return data;
    }

    function fmtSize(b) {
      if (!b) return "-";
      const gb = b / (1024 ** 3);
      return gb >= 1 ? gb.toFixed(2) + " GB" : (b / (1024 ** 2)).toFixed(0) + " MB";
    }

    function setPill(el, cls, text) {
      el.className = "pill" + (cls ? (" " + cls) : "");
      el.textContent = "";
      const d = document.createElement("span");
      d.className = "dot";
      el.append(d, document.createTextNode(text));
    }

    let queueDomDirty = true;
    function closePlaylogSSE() {
      if (plSSE) { plSSE.close(); plSSE = null; }
      if (plSseThrottleTimer) { clearTimeout(plSseThrottleTimer); plSseThrottleTimer = null; }
    }

    function switchSection(name) {
      if (!SECTION_TITLES[name]) name = "overview";
      const prevSection = currentSection;
      currentSection = name;
      $("pageTitle").textContent = SECTION_TITLES[name];
      document.querySelectorAll(".nav-btn").forEach((btn) => {
        btn.classList.toggle("is-active", btn.dataset.nav === name);
      });
      document.querySelectorAll(".section").forEach((sec) => {
        sec.classList.toggle("is-active", sec.id === "sec-" + name);
      });
      if (location.hash !== "#" + name) {
        history.replaceState(null, "", "#" + name);
      }
      const isWide = name === "gallery";
      document.querySelector(".content")?.classList.toggle("is-wide", isWide);
      document.querySelector(".header-inner")?.classList.toggle("is-wide", isWide);
      if (prevSection === "playlog" && name !== "playlog") {
        closePlaylogSSE();
      }
      if (prevSection === "settings" && name !== "settings") {
        qrPollGen++;
      }
      if (prevSection === "emby" && name !== "emby" && embyRefreshTimer) {
        clearTimeout(embyRefreshTimer);
        embyRefreshTimer = null;
      }
      if (name === "queue" && queueDomDirty) renderJobs(true);
      if (name === "gallery") loadGallery();
      if (name === "playlog") { loadPlaylog(); connectPlaylogSSE(); }
      if (name === "library") loadItems();
      if (name === "avscan") { if (avHotDirty) requestAvHotBarRender(); loadAvscanStats(); loadAvscanHistory(); loadAvscanSettings(); }
      if (name === "mttlite") { loadMttHealth(false); loadMttSettings(); loadMttLogs(); }
      if (name === "emby") { loadEmbySettings(); loadEmbyItems(); }
      if (name === "settings" || name === "trailers") { loadSettings(); if (name === "settings") loadActors(); }
    }

    document.querySelectorAll(".nav-btn").forEach((btn) => {
      btn.addEventListener("click", () => switchSection(btn.dataset.nav));
    });
    $("jumpQueueErrBtn").onclick = () => {
      queueFilter = "error";
      syncQueueFilterTabs();
      renderJobs();
      switchSection("queue");
    };

    function updateTrailerStats(ts) {
      if (!ts) return;
      $("trItems").textContent = ts.items ?? 0;
      $("trWarm").textContent = ts.warmUrls ?? 0;
      $("trNoSample").textContent = ts.noSamples ?? 0;
      $("trPrefixes").textContent = ts.prefixes ?? 0;
      $("trLearnedSub").textContent = "自动学习 " + (ts.learnedPrefixes ?? 0) + " 个";
      $("navTrailerBadge").textContent = ts.items ?? 0;
      $("stTrailerSub").textContent = "预告库 " + (ts.items ?? 0) + " 部 · 厂牌 " + (ts.prefixes ?? 0) + " 个";
    }

    async function loadHealth() {
      try {
        const h = await api("/health");
        authRequired = Boolean(h.authRequired);
        if (h.version) $("verPill").textContent = "v" + h.version;
        if (h.userscriptVersion) {
          $("installScriptBtn").textContent = "更新油猴 v" + h.userscriptVersion;
        }
        if (h.adminPlayerScheme) adminPlayerScheme = h.adminPlayerScheme;
        if (h.adminVrPlayerScheme !== undefined) adminVrPlayerScheme = h.adminVrPlayerScheme;
        if (h.playerMultiWindow !== undefined) playerMultiWindow = Boolean(h.playerMultiWindow);
        $("stCount").textContent = h.count;
        $("stCodesSub").textContent = (h.codes ?? 0) + " 部作品番号";
        $("navGalleryBadge").textContent = h.codes ?? 0;
        $("navLibBadge").textContent = h.count ?? 0;
        if (h.playlogStats && $("navPlaylogBadge")) $("navPlaylogBadge").textContent = h.playlogStats.total ?? 0;
        if (h.embyStats && $("navEmbyBadge")) {
          const eb = $("navEmbyBadge");
          eb.textContent = String(h.embyStats.ready ?? 0);
          eb.hidden = !h.embyEnabled && !(h.embyStats.total > 0);
        }
        const tWarm = h.trailerStats ? (h.trailerStats.warmUrls || 0) : 0;
        $("stCache").textContent = (h.cacheSize ?? 0) + " / " + tWarm;
        $("memPill").textContent = h.allocMB + " / " + h.sysMB + " MB";
        $("ovRootBadge").textContent = "/" + (h.root || "nsfw/dbemby") + " · " + (h.minSizeMb ?? 1024) + " MB";
        $("uaInfo").textContent = "已学习播放器 UA：" + ((h.observedPlayerUas || []).join(" · ") || "尚未记录");
        updateTrailerStats(h.trailerStats);
      } catch (e) {}
    }

    function updateTokenStatusUI(ok) {
      const warnBtn = $("headerTokenWarnBtn");
      if (warnBtn) warnBtn.hidden = ok || !authRequired;
      const pill = $("tokenStatusPill");
      if (!pill) return;
      if (!authRequired) {
        setPill(pill, "ok", "免鉴权模式");
      } else if (ok) {
        setPill(pill, "ok", "已连接");
      } else {
        setPill(pill, "err", token ? "Token 无效" : "未填写");
      }
    }

    async function loadAuth() {
      try {
        const res = await api("/api/auth/status");
        updateTokenStatusUI(true);
        const a = res.auth || {};
        const pill = $("authPill");
        if (a.loggedIn) {
          setPill(pill, "ok", "115 在线");
          $("authModeTag").textContent = a.app || "cookie";
          $("authInfo").textContent = "账号：" + (a.userName || a.userId || "已登录") + "（UID " + (a.userId || "-") + " · VIP " + (a.vip || 0) + "）";
          $("stQuota").textContent = a.quota ?? "-";
          $("stAccountSub").textContent = (a.userName || "已登录") + " · " + (a.app || "cookie");
        } else {
          setPill(pill, "warn", "115 未登录");
          $("authModeTag").textContent = "-";
          $("authInfo").textContent = a.lastError ? ("状态异常：" + a.lastError) : "尚未登录 115。";
          $("stQuota").textContent = "-";
          $("stAccountSub").textContent = "请前往系统与账号登录";
        }
      } catch (e) {
        updateTokenStatusUI(false);
        setPill($("authPill"), "err", "需填 Token");
        $("authModeTag").textContent = "-";
      }
    }

    function syncOpenAIBox() {
      $("openaiCfgBox").hidden = $("cfgTranslateProvider").value !== "openai";
    }
    $("cfgTranslateProvider").onchange = syncOpenAIBox;

    function updateTranslateStats(ts) {
      if (!ts) return;
      $("transStatsPill").textContent = "缓存 " + (ts.cached ?? 0) + " 条";
    }

    async function loadSettings() {
      try {
        const res = await api("/api/settings");
        const s = res.settings || {};
        $("cfgRoot").value = s.root || "nsfw/dbemby";
        $("cfgMinSize").value = s.minSizeMb ?? 1024;
        $("cfgSuspendAfter").value = s.suspendAfterSec ?? 15;
        $("cfgSuspendPoll").value = s.suspendPollSec ?? 20;
        $("cfgAdminPlayer").value = s.adminPlayerScheme || "mpv";
        $("cfgAdminVrPlayer").value = s.adminVrPlayerScheme || "";
        $("cfgMultiWindow").checked = s.playerMultiWindow !== false;
        $("cfgMagnetAutoSearch").checked = Boolean(s.magnetAutoSearch);
        magnetPrioRulesState = Array.isArray(s.magnetPriorityRules)
          ? s.magnetPriorityRules.map((r) => ({ type: String(r.type || ""), value: String(r.value || "") }))
          : [];
        renderMagnetPrioRules();
        adminPlayerScheme = s.adminPlayerScheme || "mpv";
        adminVrPlayerScheme = s.adminVrPlayerScheme || "";
        playerMultiWindow = s.playerMultiWindow !== false;
        $("cfgTrailerProxy").value = s.trailerProxyUrl || "";
        $("cfgTrailerToken").value = "";
        $("cfgTrailerToken").placeholder = s.trailerProxyTokenSet ? "已保存（留空保持不变）" : "留空不鉴权";
        $("clearProxyTokenBtn").hidden = !s.trailerProxyTokenSet;
        clearProxyTokenFlag = false;
        $("cfgTrailerProxyVideo").checked = Boolean(s.trailerProxyVideo);
        $("cfgTranslateMode").value = s.translateMode || "click";
        $("cfgTranslateProvider").value = s.translateProvider || "google";
        $("cfgTranslateLang").value = s.translateTargetLang || "zh-CN";
        $("cfgOpenAIBase").value = s.openaiBaseUrl || "https://api.openai.com/v1";
        $("cfgOpenAIModel").value = s.openaiModel || "gpt-4o-mini";
        $("cfgOpenAIPrompt").value = s.openaiPrompt || "";
        $("cfgOpenAIKey").value = "";
        $("cfgOpenAIKey").placeholder = s.openaiApiKeySet ? "已保存（留空保持不变）" : "sk-...";
        $("clearOpenAIKeyBtn").hidden = !s.openaiApiKeySet;
        clearOpenAIKeyFlag = false;
        syncOpenAIBox();
        updateTrailerStats(res.trailerStats);
        updateTranslateStats(res.translateStats);
        setPill($("settingsHint"), "ok", "已同步");
      } catch (e) {
        setPill($("settingsHint"), "warn", "需保存 Token");
      }
    }

    async function saveRuntimeSettings(payload) {
      const res = await api("/api/settings", { method: "PUT", body: JSON.stringify(payload) });
      const s = res.settings || {};
      adminPlayerScheme = s.adminPlayerScheme || "mpv";
      adminVrPlayerScheme = s.adminVrPlayerScheme || "";
      playerMultiWindow = s.playerMultiWindow !== false;
      $("cfgTrailerToken").value = "";
      $("cfgTrailerToken").placeholder = s.trailerProxyTokenSet ? "已保存（留空保持不变）" : "留空不鉴权";
      $("clearProxyTokenBtn").hidden = !s.trailerProxyTokenSet;
      clearProxyTokenFlag = false;
      $("cfgOpenAIKey").value = "";
      $("cfgOpenAIKey").placeholder = s.openaiApiKeySet ? "已保存（留空保持不变）" : "sk-...";
      $("clearOpenAIKeyBtn").hidden = !s.openaiApiKeySet;
      clearOpenAIKeyFlag = false;
      setPill($("settingsHint"), "ok", "已热生效");
      updateTrailerStats(res.trailerStats);
      updateTranslateStats(res.translateStats);
      loadHealth();
      if (currentSection === "library") loadItems();
      renderJobs();
      return res;
    }

    // Media Library (True server-side pagination with AbortController + DocumentFragment)
    let libAbortCtrl = null;
    let libReqSeq = 0;
    async function loadItems() {
      const body = $("itemsBody");
      if (libAbortCtrl) libAbortCtrl.abort();
      libAbortCtrl = new AbortController();
      const mySeq = ++libReqSeq;
      try {
        const q = encodeURIComponent($("searchInput").value.trim());
        const url = "/api/items?page=" + libPage + "&pageSize=" + libPageSize + "&filter=" + encodeURIComponent(libFilter) + "&q=" + q;
        const res = await api(url, { signal: libAbortCtrl.signal });
        if (mySeq !== libReqSeq) return;
        libPage = res.page || 1;
        libTotalPages = res.totalPages || 1;
        $("pgJump").value = libPage;
        $("pgJump").max = libTotalPages;
        $("pagerInfo").textContent = "总计 " + (res.total ?? 0) + " 条 · 筛选 " + (res.filtered ?? 0) + " 条 · 第 " + libPage + " / " + libTotalPages + " 页";
        $("pgFirst").disabled = libPage <= 1;
        $("pgPrev").disabled = libPage <= 1;
        $("pgNext").disabled = libPage >= libTotalPages;
        $("pgLast").disabled = libPage >= libTotalPages;

        if (!res.items || !res.items.length) {
          body.innerHTML = '<tr><td colspan="5" class="sub" style="text-align:center;padding:24px">暂无匹配记录</td></tr>';
          return;
        }
        const frag = document.createDocumentFragment();
        for (const it of res.items) {
          const tr = document.createElement("tr");
          tr.innerHTML = '<td class="col-code"></td><td class="col-file"></td><td class="col-pick mono"></td><td class="col-size mono"></td><td class="col-act"></td>';

          const codeWrap = document.createElement("div");
          codeWrap.className = "code-cell";
          const codeStrong = document.createElement("strong");
          codeStrong.className = "mono";
          codeStrong.textContent = it.code;
          codeWrap.append(codeStrong);
          if (it.isVr) {
            const vrTag = document.createElement("span");
            vrTag.className = "pill vr";
            vrTag.textContent = "VR";
            codeWrap.append(vrTag);
          }
          if (it.partIndex > 0) {
            const cdTag = document.createElement("span");
            cdTag.className = "pill cd";
            cdTag.textContent = "CD" + it.partIndex;
            codeWrap.append(cdTag);
          }
          tr.children[0].append(codeWrap);
          tr.children[1].textContent = it.fileName;
          tr.children[1].title = it.webdavPath || it.fileName;
          tr.children[2].textContent = it.pickCode;
          tr.children[3].textContent = fmtSize(it.fileSize);

          const actions = document.createElement("div");
          actions.className = "row-actions";
          const eff = effectiveScheme(it.isVr);
          const copy = document.createElement("button");
          copy.type = "button";
          copy.className = "btn btn-sm";
          copy.textContent = "复制";
          copy.title = "复制 302 短链";
          copy.onclick = () => copyText(it.shortUrl, "已复制 " + it.code + " 302 短链");
          const del = document.createElement("button");
          del.type = "button";
          del.className = "btn btn-sm btn-danger";
          del.textContent = "删除";
          del.onclick = () => openDeleteWorkModal({
            code: it.code,
            pickCode: it.pickCode,
            desc: it.code + " · " + it.fileName + "（" + fmtSize(it.fileSize) + "）" + (it.webdavPath ? ("\n路径：" + it.webdavPath) : ""),
            defaultLocal: true,
            defaultEmby: true,
            default115: false,
            has115: true,
            onDone: () => { loadItems(); loadHealth(); if (currentSection === "emby") loadEmbyItems(); },
          });
          if (eff === "copy") {
            actions.append(copy, del);
          } else {
            actions.append(makePlayControl(it.shortUrl, it.code, it.isVr), copy, del);
          }
          tr.children[4].append(actions);
          frag.append(tr);
        }
        body.textContent = "";
        body.append(frag);
      } catch (e) {
        if (e && e.name === "AbortError") return;
        if (mySeq !== libReqSeq) return;
        body.innerHTML = '<tr><td colspan="5" class="sub" style="text-align:center;padding:24px">请前往「系统与账号」保存有效的对接 Token</td></tr>';
      }
    }

    document.querySelectorAll("#libFilterTabs .tab-btn").forEach((btn) => {
      btn.onclick = () => {
        libFilter = btn.dataset.lfilter;
        libPage = 1;
        document.querySelectorAll("#libFilterTabs .tab-btn").forEach((b) => b.classList.toggle("active", b === btn));
        loadItems();
      };
    });
    $("pageSizeSelect").onchange = () => { libPageSize = Number($("pageSizeSelect").value) || 50; libPage = 1; loadItems(); };
    $("searchInput").oninput = () => { clearTimeout(libSearchTimer); libSearchTimer = setTimeout(() => { libPage = 1; loadItems(); }, 220); };
    $("pgFirst").onclick = () => { libPage = 1; loadItems(); };
    $("pgPrev").onclick = () => { if (libPage > 1) { libPage--; loadItems(); } };
    $("pgNext").onclick = () => { if (libPage < libTotalPages) { libPage++; loadItems(); } };
    $("pgLast").onclick = () => { libPage = libTotalPages; loadItems(); };
    $("pgJump").onchange = () => {
      const n = Math.max(1, Math.min(libTotalPages, Number($("pgJump").value) || 1));
      libPage = n;
      loadItems();
    };

    // Push Queue & WebUI Error Repair (Incremental per-ID DOM patching preserves active repair inputs & focus)
    const jobsMap = new Map();
    const jobDraftMagnets = new Map();
    const jobCardNodes = new Map();
    let sseHealthSyncTimer = null;
    function scheduleSseSideRefresh() {
      clearTimeout(sseHealthSyncTimer);
      sseHealthSyncTimer = setTimeout(() => {
        sseHealthSyncTimer = null;
        loadHealth();
        if (currentSection === "library") loadItems();
      }, 250);
    }

    function syncQueueFilterTabs() {
      document.querySelectorAll("#queueFilterTabs .tab-btn").forEach((b) => {
        b.classList.toggle("active", b.dataset.qfilter === queueFilter);
      });
    }
    document.querySelectorAll("#queueFilterTabs .tab-btn").forEach((btn) => {
      btn.onclick = () => {
        queueFilter = btn.dataset.qfilter;
        syncQueueFilterTabs();
        renderJobs(true);
      };
    });

    function buildOrPatchJobCard(j) {
      const badgeCls = j.status === "done" ? "ok" : j.status === "suspended" ? "warn" : j.status === "error" ? "err" : "";
      const badgeText = j.status === "done" ? ("完成 " + (j.elapsedSec || "0") + "s") : j.status === "suspended" ? "挂起中" : j.status === "running" ? "推送中" : j.status === "error" ? "失败" : "排队中";
      const isJobVr = Boolean((j.playItems && j.playItems.some((it) => it.isVr)) || VR_CODE_RE.test(j.code));
      const summaryLine = j.latestLine || (j.logs && j.logs.length ? j.logs[j.logs.length - 1] : "");
      const hasLogs = Boolean(j.logs && j.logs.length);
      const defaultShowLogs = j.status !== "done";
      const logsVisible = defaultShowLogs || expandedLogIds.has(j.id);
      const needsRepair = j.status === "error" || j.status === "suspended";

      let rec = jobCardNodes.get(j.id);
      if (!rec) {
        const el = document.createElement("div");
        const head = document.createElement("div");
        head.className = "job-head";
        const meta = document.createElement("div");
        meta.className = "job-meta";
        const codeStrong = document.createElement("span");
        codeStrong.className = "job-code";
        const stPill = document.createElement("span");
        const vrPill = document.createElement("span");
        vrPill.className = "pill vr";
        vrPill.textContent = "VR";
        const sum = document.createElement("span");
        sum.className = "job-summary";
        meta.append(codeStrong, stPill, vrPill, sum);
        const act = document.createElement("div");
        act.className = "job-actions";
        head.append(meta, act);

        const errBox = document.createElement("div");
        errBox.className = "job-err";
        const repair = document.createElement("div");
        repair.className = "job-repair";
        const magIn = document.createElement("input");
        magIn.placeholder = "粘贴新的 magnet: / ed2k:// 链接并重推…";
        magIn.addEventListener("input", () => {
          jobDraftMagnets.set(j.id, magIn.value);
        });
        const repushBtn = document.createElement("button");
        repushBtn.type = "button";
        repushBtn.className = "btn btn-primary";
        repair.append(magIn, repushBtn);

        const logs = document.createElement("div");
        logs.className = "logs";

        el.append(head, errBox, repair, logs);
        rec = { el, codeStrong, stPill, vrPill, sum, act, errBox, repair, magIn, repushBtn, logs, actSig: "" };
        jobCardNodes.set(j.id, rec);
      }

      rec.el.className = "job-card" + (j.status === "error" ? " is-error" : j.status === "suspended" ? " is-suspended" : "");
      rec.codeStrong.textContent = j.code;
      rec.stPill.className = "pill " + badgeCls;
      rec.stPill.textContent = badgeText;
      rec.vrPill.hidden = !isJobVr;
      rec.sum.hidden = !summaryLine;
      rec.sum.textContent = summaryLine;
      rec.sum.title = summaryLine;

      const playKey = j.playItems && j.playItems.length ? (j.playItems[0].pickCode + ":" + j.playItems.length) : "";
      const actSig = j.status + "|" + (hasLogs ? 1 : 0) + "|" + (logsVisible ? 1 : 0) + "|" + playKey + "|" + (j.magnet ? 1 : 0) + "|" + adminPlayerScheme + "|" + adminVrPlayerScheme + "|" + playerMultiWindow;
      if (rec.actSig !== actSig) {
        rec.actSig = actSig;
        rec.act.textContent = "";
        if (hasLogs && j.status === "done") {
          const logBtn = document.createElement("button");
          logBtn.type = "button";
          logBtn.className = "btn btn-sm";
          logBtn.textContent = logsVisible ? "收起日志" : "日志";
          logBtn.onclick = () => {
            if (expandedLogIds.has(j.id)) expandedLogIds.delete(j.id);
            else expandedLogIds.add(j.id);
            renderJobs(true);
          };
          rec.act.append(logBtn);
        }
        if (j.playItems && j.playItems.length) {
          const isMulti = j.playItems.length > 1;
          const fallbackUrl = isMulti
            ? (location.origin + "/m3u/" + encodeURIComponent(j.playItems[0].code) + ".m3u")
            : (location.origin + "/p/" + encodeURIComponent(j.playItems[0].pickCode) + "/" + encodeURIComponent(j.playItems[0].fileName).replace(/'/g, "%27"));
          const u = (j.playRecord && ((isMulti && j.playRecord.m3uUrl) || j.playRecord.shortUrl)) || fallbackUrl;
          rec.act.append(makePlayControl(u, j.code, isJobVr));
        }
        if (j.status === "error" && j.magnet) {
          const retryBtn = document.createElement("button");
          retryBtn.type = "button";
          retryBtn.className = "btn btn-sm";
          retryBtn.textContent = "原链接重试";
          retryBtn.onclick = () => api("/api/jobs/" + j.id + "/retry", { method: "POST", body: "{}" })
            .then(() => { jobDraftMagnets.delete(j.id); toast("已重新入队 " + j.code); })
            .catch((e) => toast(e.message));
          rec.act.append(retryBtn);
        }
        if (j.status !== "running") {
          const del = document.createElement("button");
          del.type = "button";
          del.className = "btn btn-sm btn-danger";
          del.textContent = "移除";
          del.onclick = () => api("/api/jobs/" + j.id, { method: "DELETE" }).catch((e) => toast(e.message));
          rec.act.append(del);
        }
      }

      if (j.status === "error" && j.errorMessage) {
        rec.errBox.hidden = false;
        rec.errBox.textContent = j.errorMessage;
      } else {
        rec.errBox.hidden = true;
      }

      if (needsRepair) {
        rec.repair.hidden = false;
        // Preserve active user edits & focus inside repair input!
        if (document.activeElement !== rec.magIn) {
          const desiredVal = jobDraftMagnets.has(j.id) ? jobDraftMagnets.get(j.id) : (j.magnet || "");
          if (rec.magIn.value !== desiredVal) rec.magIn.value = desiredVal;
        }
        rec.repushBtn.textContent = j.magnet ? "替换链接重推" : "补填链接并推送";
        rec.repushBtn.onclick = async () => {
          const link = rec.magIn.value.trim();
          if (!link) { toast("请先粘贴 magnet 或 ed2k 链接"); return; }
          rec.repushBtn.disabled = true;
          try {
            await api("/api/jobs/" + j.id + "/retry", { method: "POST", body: JSON.stringify({ magnet: link }) });
            jobDraftMagnets.delete(j.id);
            toast("已重新提交 " + j.code);
          } catch (e) {
            toast("重推失败：" + e.message);
          } finally { rec.repushBtn.disabled = false; }
        };
      } else {
        rec.repair.hidden = true;
        if (j.status === "done") jobDraftMagnets.delete(j.id);
      }

      if (hasLogs && logsVisible) {
        rec.logs.hidden = false;
        const txt = j.logs.slice(-10).join("\n");
        if (rec.logs.textContent !== txt) rec.logs.textContent = txt;
      } else {
        rec.logs.hidden = true;
      }
      return rec.el;
    }

    function renderJobs(forceDom = false) {
      const all = [...jobsMap.values()].sort((a, b) => (b.createdAt || 0) - (a.createdAt || 0));
      let activeCnt = 0, suspCnt = 0, errCnt = 0;
      for (const j of all) {
        if (j.status === "running" || j.status === "queued") activeCnt++;
        else if (j.status === "suspended") suspCnt++;
        else if (j.status === "error") errCnt++;
      }

      $("stQueueSummary").textContent = String(activeCnt + suspCnt + errCnt);
      const qParts = [];
      if (activeCnt) qParts.push(activeCnt + " 运行中");
      if (suspCnt) qParts.push(suspCnt + " 挂起");
      if (errCnt) qParts.push(errCnt + " 失败");
      $("stQueueSub").textContent = qParts.length ? qParts.join(" · ") : "全部空闲";

      const badge = $("navQueueBadge");
      if (errCnt > 0) {
        badge.hidden = false;
        badge.className = "nav-badge is-danger";
        badge.textContent = String(errCnt);
      } else if (activeCnt + suspCnt > 0) {
        badge.hidden = false;
        badge.className = "nav-badge is-warn";
        badge.textContent = String(activeCnt + suspCnt);
      } else {
        badge.hidden = true;
      }

      if (errCnt > 0) {
        $("overviewAlert").hidden = false;
        $("overviewAlertText").textContent = "有 " + errCnt + " 个推送任务失败（含油猴端上报），可直接在「推送队列」替换链接重推。";
      } else {
        $("overviewAlert").hidden = true;
      }

      // Skip hidden DOM patching when user is on another section; mark dirty for instant sync on tab switch.
      if (!forceDom && currentSection !== "queue") {
        queueDomDirty = true;
        return;
      }
      queueDomDirty = false;

      // Garbage-collect detached job cards no longer in jobsMap
      for (const [id, rec] of jobCardNodes.entries()) {
        if (!jobsMap.has(id)) {
          rec.el.remove();
          jobCardNodes.delete(id);
          jobDraftMagnets.delete(id);
        }
      }

      const filtered = all.filter((j) => {
        if (queueFilter === "active") return j.status === "running" || j.status === "queued";
        if (queueFilter === "suspended") return j.status === "suspended";
        if (queueFilter === "error") return j.status === "error";
        if (queueFilter === "done") return j.status === "done";
        return true;
      });

      const box = $("jobsList");
      if (!filtered.length) {
        if (!box.querySelector(".js-empty-jobs")) {
          box.innerHTML = '<p class="sub js-empty-jobs" style="text-align:center;padding:24px">当前筛选下暂无任务</p>';
        }
        return;
      }
      const emp = box.querySelector(".js-empty-jobs");
      if (emp) emp.remove();

      const desiredNodes = filtered.map((j) => buildOrPatchJobCard(j));
      const desiredSet = new Set(desiredNodes);
      // Remove cards filtered out by current tab
      for (const ch of [...box.children]) {
        if (!desiredSet.has(ch)) ch.remove();
      }
      // Reconcile order in-place WITHOUT detaching nodes already in position (preserves focus!)
      for (let i = 0; i < desiredNodes.length; i++) {
        const node = desiredNodes[i];
        const curAtI = box.children[i];
        if (curAtI !== node) {
          box.insertBefore(node, curAtI || null);
        }
      }
    }

    function connectSSE() {
      if (sse) { sse.close(); sse = null; }
      if (document.hidden) return;
      if (authRequired && !token) return;
      const qs = token ? ("?token=" + encodeURIComponent(token)) : "";
      sse = new EventSource("/api/jobs/stream" + qs);
      sse.addEventListener("snapshot", (ev) => {
        const d = JSON.parse(ev.data);
        jobsMap.clear();
        for (const j of (d.jobs || [])) jobsMap.set(j.id, j);
        renderJobs();
        if (typeof onAvWorkSnapshot === "function") onAvWorkSnapshot(d.jobs || []);
      });
      sse.addEventListener("job_update", (ev) => {
        const d = JSON.parse(ev.data);
        if (d.job) {
          jobsMap.set(d.job.id, d.job);
          renderJobs();
          if (typeof onAvWorkJobEvent === "function") onAvWorkJobEvent(d.job, "job_update");
        }
        if (d.job && d.job.status === "done") scheduleSseSideRefresh();
      });
      sse.addEventListener("play_ready", (ev) => {
        const d = JSON.parse(ev.data);
        if (d.job) {
          jobsMap.set(d.job.id, d.job);
          renderJobs();
          scheduleSseSideRefresh();
          if (typeof onAvWorkJobEvent === "function") onAvWorkJobEvent(d.job, "play_ready");
        }
      });
      sse.addEventListener("job_deleted", (ev) => {
        const d = JSON.parse(ev.data);
        const oldJob = jobsMap.get(d.id);
        jobsMap.delete(d.id);
        expandedLogIds.delete(d.id);
        jobDraftMagnets.delete(d.id);
        renderJobs();
        if (typeof onAvWorkJobDeleted === "function") onAvWorkJobDeleted(oldJob);
      });
    }

    // QR & Cookie Auth
    let qrPollGen = 0;
    $("qrBtn").onclick = async () => {
      const btn = $("qrBtn");
      if (btn.disabled) return;
      const myGen = ++qrPollGen;
      btn.disabled = true;
      try {
        const res = await api("/api/auth/qrcode/start", { method: "POST", body: JSON.stringify({ app: $("qrApp").value }) });
        if (myGen !== qrPollGen) return;
        const s = res.session;
        $("qrImg").src = s.qrImageData;
        $("qrStatus").textContent = s.message;
        $("qrBox").hidden = false;
        (async () => {
          while (myGen === qrPollGen) {
            try {
              const pr = await api("/api/auth/qrcode/poll?sessionId=" + encodeURIComponent(s.sessionId));
              if (myGen !== qrPollGen) return;
              $("qrStatus").textContent = pr.session.message;
              if (pr.session.status === "allowed") {
                $("qrBox").hidden = true;
                toast("115 扫码登录成功");
                loadAuth(); loadHealth();
                return;
              }
              if (pr.session.status === "expired" || pr.session.status === "canceled") return;
            } catch (e) {
              if (myGen !== qrPollGen) return;
              $("qrStatus").textContent = "轮询失败：" + e.message;
              return;
            }
            await new Promise((r) => setTimeout(r, 900));
          }
        })();
      } catch (e) {
        if (myGen === qrPollGen) toast("获取二维码失败：" + e.message);
      } finally {
        btn.disabled = false;
      }
    };

    function switchAuthTab(mode) {
      const isQR = mode === "qr";
      if (!isQR) qrPollGen++;
      $("tabQR").classList.toggle("active", isQR);
      $("tabCookie").classList.toggle("active", !isQR);
      $("paneQR").hidden = !isQR;
      $("paneCookie").hidden = isQR;
    }
    $("tabQR").onclick = () => switchAuthTab("qr");
    $("tabCookie").onclick = () => switchAuthTab("cookie");

    $("cookieInput").oninput = () => {
      const raw = $("cookieInput").value.trim();
      if (!raw) return;
      const map = {};
      if (raw.startsWith("{") && raw.endsWith("}")) {
        try {
          const obj = JSON.parse(raw);
          for (const [k, v] of Object.entries(obj)) if (v != null) map[k.trim().toUpperCase()] = String(v).trim();
        } catch (_) {}
      }
      if (!Object.keys(map).length) {
        for (const seg of raw.replace(/^cookie:\s*/i, "").split(/[;\r\n]+/)) {
          const idx = seg.indexOf("=");
          if (idx > 0) map[seg.slice(0, idx).trim().toUpperCase()] = seg.slice(idx + 1).trim();
        }
      }
      if (map.UID) $("ckUID").value = map.UID;
      if (map.CID) $("ckCID").value = map.CID;
      if (map.SEID) $("ckSEID").value = map.SEID;
      if (map.KID) $("ckKID").value = map.KID;
    };

    $("importCookieBtn").onclick = async () => {
      const btn = $("importCookieBtn");
      btn.disabled = true;
      try {
        await api("/api/auth/cookie", {
          method: "POST",
          body: JSON.stringify({
            cookie: $("cookieInput").value.trim(),
            uid: $("ckUID").value.trim(),
            cid: $("ckCID").value.trim(),
            seid: $("ckSEID").value.trim(),
            kid: $("ckKID").value.trim(),
            app: "manual",
          }),
        });
        $("cookieInput").value = ""; $("ckUID").value = ""; $("ckCID").value = ""; $("ckSEID").value = ""; $("ckKID").value = "";
        toast("Cookie 校验通过并已保存");
        loadAuth(); loadHealth();
      } catch (e) { toast("Cookie 校验失败：" + e.message); }
      finally { btn.disabled = false; }
    };

    $("logoutBtn").onclick = async () => {
      qrPollGen++;
      $("qrBox").hidden = true;
      await api("/api/auth/logout", { method: "POST" }).catch(() => {});
      toast("已清除 115 登录态");
      loadAuth(); loadHealth();
    };

    $("clearProxyTokenBtn").onclick = () => {
      clearProxyTokenFlag = true;
      $("cfgTrailerToken").value = "";
      $("cfgTrailerToken").placeholder = "保存后将清除已存 Token";
      $("clearProxyTokenBtn").hidden = true;
    };

    const MAGNET_PRIO_OPTIONS = [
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
    let magnetPrioRulesState = [
      { type: "subtitle", value: "" },
      { type: "hd", value: "" },
      { type: "size_desc", value: "" },
    ];

    function renderMagnetPrioRules() {
      const host = $("magnetPrioList");
      if (!host) return;
      host.textContent = "";
      $("magnetPrioCountPill").textContent = magnetPrioRulesState.length + " 条规则";
      if (!magnetPrioRulesState.length) {
        const empty = document.createElement("div");
        empty.className = "prio-empty";
        empty.textContent = "未配置优先级规则（将按页面默认顺序选择首个有效视频链接）。点击下方预设或「+ 添加优先级」开始配置。";
        host.append(empty);
        return;
      }
      magnetPrioRulesState.forEach((rule, idx) => {
        const row = document.createElement("div");
        row.className = "prio-rule-row";

        const rank = document.createElement("span");
        rank.className = "prio-rank";
        rank.textContent = "#" + (idx + 1);

        const sel = document.createElement("select");
        MAGNET_PRIO_OPTIONS.forEach(([val, label]) => {
          const opt = document.createElement("option");
          opt.value = val;
          opt.textContent = label;
          if (rule.type === val) opt.selected = true;
          sel.append(opt);
        });

        const kwInput = document.createElement("input");
        kwInput.className = "mono";
        kwInput.value = rule.value || "";
        kwInput.placeholder = rule.type === "exclude_keyword" ? "多个关键词用逗号分隔，如 sample,480p" : "多个关键词用逗号分隔（任一命中即可），如 LTX";
        kwInput.hidden = rule.type !== "keyword" && rule.type !== "exclude_keyword";

        sel.onchange = () => {
          magnetPrioRulesState[idx].type = sel.value;
          const needsKw = sel.value === "keyword" || sel.value === "exclude_keyword";
          if (!needsKw) magnetPrioRulesState[idx].value = "";
          kwInput.hidden = !needsKw;
          kwInput.placeholder = sel.value === "exclude_keyword" ? "多个关键词用逗号分隔，如 sample,480p" : "多个关键词用逗号分隔（任一命中即可），如 LTX";
          if (needsKw) kwInput.focus();
        };
        kwInput.oninput = () => {
          magnetPrioRulesState[idx].value = kwInput.value;
        };

        const acts = document.createElement("div");
        acts.className = "prio-rule-acts";
        const upBtn = document.createElement("button");
        upBtn.type = "button";
        upBtn.className = "btn btn-sm";
        upBtn.textContent = "↑";
        upBtn.title = "上移提高优先级";
        upBtn.disabled = idx === 0;
        upBtn.onclick = () => {
          if (idx <= 0) return;
          const tmp = magnetPrioRulesState[idx - 1];
          magnetPrioRulesState[idx - 1] = magnetPrioRulesState[idx];
          magnetPrioRulesState[idx] = tmp;
          renderMagnetPrioRules();
        };
        const downBtn = document.createElement("button");
        downBtn.type = "button";
        downBtn.className = "btn btn-sm";
        downBtn.textContent = "↓";
        downBtn.title = "下移降低优先级";
        downBtn.disabled = idx === magnetPrioRulesState.length - 1;
        downBtn.onclick = () => {
          if (idx >= magnetPrioRulesState.length - 1) return;
          const tmp = magnetPrioRulesState[idx + 1];
          magnetPrioRulesState[idx + 1] = magnetPrioRulesState[idx];
          magnetPrioRulesState[idx] = tmp;
          renderMagnetPrioRules();
        };
        const delBtn = document.createElement("button");
        delBtn.type = "button";
        delBtn.className = "btn btn-sm btn-danger";
        delBtn.textContent = "✕";
        delBtn.title = "删除该规则";
        delBtn.onclick = () => {
          magnetPrioRulesState.splice(idx, 1);
          renderMagnetPrioRules();
        };
        acts.append(upBtn, downBtn, delBtn);
        row.append(rank, sel, kwInput, acts);
        host.append(row);
      });
    }

    $("addMagnetPrioBtn").onclick = () => {
      if (magnetPrioRulesState.length >= 12) {
        toast("最多支持 12 条优先级规则");
        return;
      }
      magnetPrioRulesState.push({ type: "keyword", value: "" });
      renderMagnetPrioRules();
      const inputs = $("magnetPrioList").querySelectorAll("input:not([hidden])");
      if (inputs.length) inputs[inputs.length - 1].focus();
    };

    document.querySelectorAll("[data-prio-preset]").forEach((btn) => {
      btn.onclick = () => {
        const key = btn.dataset.prioPreset;
        if (key === "ltx_size") {
          magnetPrioRulesState = [
            { type: "keyword", value: "LTX" },
            { type: "size_desc", value: "" },
          ];
        } else if (key === "ltx_sub_size") {
          magnetPrioRulesState = [
            { type: "keyword", value: "LTX" },
            { type: "subtitle", value: "" },
            { type: "size_desc", value: "" },
          ];
        } else if (key === "sub_hd_size") {
          magnetPrioRulesState = [
            { type: "subtitle", value: "" },
            { type: "hd", value: "" },
            { type: "size_desc", value: "" },
          ];
        } else if (key === "vr_8k_size") {
          magnetPrioRulesState = [
            { type: "keyword", value: "8K" },
            { type: "vr", value: "" },
            { type: "size_desc", value: "" },
          ];
        } else if (key === "clear") {
          magnetPrioRulesState = [];
        }
        renderMagnetPrioRules();
      };
    });

    $("saveMagnetPrioBtn").onclick = async () => {
      const btn = $("saveMagnetPrioBtn");
      const cleaned = [];
      for (const r of magnetPrioRulesState) {
        const t = String(r.type || "").trim();
        const v = String(r.value || "").trim();
        if ((t === "keyword" || t === "exclude_keyword") && !v) {
          toast("请为关键词规则填写至少一个关键词，或删除空白规则");
          return;
        }
        cleaned.push(t === "keyword" || t === "exclude_keyword" ? { type: t, value: v } : { type: t });
      }
      btn.disabled = true;
      try {
        const res = await saveRuntimeSettings({ magnetPriorityRules: cleaned });
        if (res && res.settings && Array.isArray(res.settings.magnetPriorityRules)) {
          magnetPrioRulesState = res.settings.magnetPriorityRules.map((r) => ({ type: r.type, value: r.value || "" }));
          renderMagnetPrioRules();
        }
        toast("磁力优先级规则已保存并热生效（已同步至所有 JavDB 页面）");
      } catch (e) { toast("保存失败：" + e.message); }
      finally { btn.disabled = false; }
    };

    $("saveSettingsBtn").onclick = async () => {
      const btn = $("saveSettingsBtn");
      btn.disabled = true;
      try {
        await saveRuntimeSettings({
          root: $("cfgRoot").value.trim(),
          minSizeMb: Number($("cfgMinSize").value),
          suspendAfterSec: Number($("cfgSuspendAfter").value),
          suspendPollSec: Number($("cfgSuspendPoll").value),
          adminPlayerScheme: $("cfgAdminPlayer").value,
          adminVrPlayerScheme: $("cfgAdminVrPlayer").value,
          playerMultiWindow: $("cfgMultiWindow").checked,
          magnetAutoSearch: $("cfgMagnetAutoSearch").checked,
        });
        toast("系统与播放器设置已保存");
      } catch (e) { toast("保存失败：" + e.message); }
      finally { btn.disabled = false; }
    };

    $("clearOpenAIKeyBtn").onclick = () => {
      clearOpenAIKeyFlag = true;
      $("cfgOpenAIKey").value = "";
      $("cfgOpenAIKey").placeholder = "保存后将清除已存 API Key";
      $("clearOpenAIKeyBtn").hidden = true;
    };

    $("saveTranslateBtn").onclick = async () => {
      const btn = $("saveTranslateBtn");
      btn.disabled = true;
      try {
        const payload = {
          translateMode: $("cfgTranslateMode").value,
          translateProvider: $("cfgTranslateProvider").value,
          translateTargetLang: $("cfgTranslateLang").value,
          openaiBaseUrl: $("cfgOpenAIBase").value.trim(),
          openaiModel: $("cfgOpenAIModel").value.trim(),
          openaiPrompt: $("cfgOpenAIPrompt").value.trim(),
          clearOpenaiApiKey: clearOpenAIKeyFlag,
        };
        const keyVal = $("cfgOpenAIKey").value.trim();
        if (keyVal) payload.openaiApiKey = keyVal;
        await saveRuntimeSettings(payload);
        toast("翻译设置已保存并热生效");
      } catch (e) { toast("保存失败：" + e.message); }
      finally { btn.disabled = false; }
    };

    $("testTransBtn").onclick = async () => {
      const btn = $("testTransBtn");
      const out = $("transTestOut");
      btn.disabled = true;
      out.hidden = false;
      out.textContent = "正在测试翻译…";
      try {
        const payload = {
          provider: $("cfgTranslateProvider").value,
          targetLang: $("cfgTranslateLang").value,
          openaiBaseUrl: $("cfgOpenAIBase").value.trim(),
          openaiModel: $("cfgOpenAIModel").value.trim(),
          openaiPrompt: $("cfgOpenAIPrompt").value.trim(),
        };
        const keyVal = $("cfgOpenAIKey").value.trim();
        if (keyVal) payload.openaiApiKey = keyVal;
        const res = await api("/api/translate/test", { method: "POST", body: JSON.stringify(payload) });
        out.textContent = "[" + res.provider + " · " + res.elapsedMs + "ms]\n原文：" + res.source + "\n译文：" + res.translated;
        toast("翻译测试通过");
      } catch (e) {
        out.textContent = "翻译测试失败：" + e.message;
        toast("翻译测试失败：" + e.message);
      } finally { btn.disabled = false; }
    };

    $("clearTransCacheBtn").onclick = async () => {
      const btn = $("clearTransCacheBtn");
      btn.disabled = true;
      try {
        const res = await api("/api/translate/cache/clear", { method: "POST", body: "{}" });
        updateTranslateStats(res.stats);
        toast("已清空 " + (res.cleared || 0) + " 条译文缓存");
      } catch (e) { toast("清空失败：" + e.message); }
      finally { btn.disabled = false; }
    };

    $("saveTrailerCfgBtn").onclick = async () => {
      const btn = $("saveTrailerCfgBtn");
      btn.disabled = true;
      try {
        const payload = {
          trailerProxyUrl: $("cfgTrailerProxy").value.trim(),
          trailerProxyVideo: $("cfgTrailerProxyVideo").checked,
          clearTrailerProxyToken: clearProxyTokenFlag,
        };
        const tokVal = $("cfgTrailerToken").value.trim();
        if (tokVal) payload.trailerProxyToken = tokVal;
        await saveRuntimeSettings(payload);
        toast("预告片代理设置已保存");
      } catch (e) { toast("保存失败：" + e.message); }
      finally { btn.disabled = false; }
    };

    $("probeRunBtn").onclick = async () => {
      const code = $("probeCodeInput").value.trim();
      if (!code) { toast("请输入番号"); return; }
      const btn = $("probeRunBtn");
      const out = $("probeOut");
      btn.disabled = true;
      out.hidden = false;
      out.textContent = "查询中…";
      try {
        const qs = "?code=" + encodeURIComponent(code) + ($("probeForce").checked ? "&refresh=1" : "");
        const res = await fetch("/api/trailer" + qs);
        const data = await res.json().catch(() => ({}));
        if (res.ok && data.ok) {
          out.textContent = "命中：" + data.code + " -> " + data.contentId + " | " + (data.isVr ? "VR" : "2D") + " | cache=" + data.cacheHit + " | " + data.elapsedMs + "ms\n" + data.url;
        } else {
          out.textContent = (data.noSample ? "[官方无预告] " : "[未命中] ") + (data.error || ("HTTP " + res.status));
        }
        loadHealth();
      } catch (e) {
        out.textContent = "查询异常：" + e.message;
      } finally { btn.disabled = false; }
    };

    $("testTrailerBtn").onclick = async () => {
      const btn = $("testTrailerBtn");
      btn.disabled = true;
      try {
        const payload = { proxyUrl: $("cfgTrailerProxy").value.trim() };
        const tok = $("cfgTrailerToken").value.trim();
        if (tok) payload.proxyToken = tok;
        const res = await api("/api/trailer/test", { method: "POST", body: JSON.stringify(payload) });
        toast("DMM 联通正常（" + (res.viaProxy ? "代理" : "LE 直连") + " · " + res.elapsedMs + "ms）");
      } catch (e) { toast("测试失败：" + e.message); }
      finally { btn.disabled = false; }
    };

    $("clearTrailerCacheBtn").onclick = async () => {
      const btn = $("clearTrailerCacheBtn");
      btn.disabled = true;
      try {
        const res = await api("/api/trailer/cache/clear", { method: "POST", body: JSON.stringify({ full: false }) });
        updateTrailerStats(res.stats);
        loadHealth();
        toast("已清空 " + (res.cleared || 0) + " 条热缓存与负缓存");
      } catch (e) { toast("清空失败：" + e.message); }
      finally { btn.disabled = false; }
    };

    async function runLibrarySync(btn) {
      btn.disabled = true;
      try {
        const res = await api("/api/sync", { method: "POST", body: JSON.stringify({}) });
        toast("同步完成：入库 " + res.imported + " 个，耗时 " + res.elapsedMs + "ms");
        loadHealth(); loadItems();
      } catch (e) { toast("同步失败：" + e.message); }
      finally { btn.disabled = false; }
    }
    $("syncBtn").onclick = () => runLibrarySync($("syncBtn"));
    $("ovSyncBtn").onclick = () => runLibrarySync($("ovSyncBtn"));

    $("pushBtn").onclick = async () => {
      try {
        await api("/api/push", { method: "POST", body: JSON.stringify({ code: $("pushCode").value, magnet: $("pushMagnet").value }) });
        $("pushCode").value = ""; $("pushMagnet").value = "";
        toast("已提交推送队列");
        switchSection("queue");
      } catch (e) { toast(e.message); }
    };
    $("pollSuspBtn").onclick = async () => {
      try {
        const res = await api("/api/jobs/poll-suspended", { method: "POST" });
        toast("已检查挂起任务（恢复入队 " + res.resumed + " 项）");
      } catch (e) { toast(e.message); }
    };
    $("clearDoneJobsBtn").onclick = async () => {
      const doneIds = [...jobsMap.values()].filter((j) => j.status === "done").map((j) => j.id);
      if (!doneIds.length) { toast("没有可清理的已完成任务"); return; }
      const btn = $("clearDoneJobsBtn");
      btn.disabled = true;
      try {
        for (let i = 0; i < doneIds.length; i += 6) {
          await Promise.all(doneIds.slice(i, i + 6).map((id) => api("/api/jobs/" + id, { method: "DELETE" }).catch(() => {})));
        }
        toast("已清理 " + doneIds.length + " 条已完成记录");
      } finally { btn.disabled = false; }
    };

    async function loadActors() {
      try {
        const res = await api("/api/actors");
        const favs = Array.isArray(res.favorites) ? res.favorites : [];
        const blks = Array.isArray(res.blocked) ? res.blocked : [];
        if (typeof syncAvActorSets === "function") syncAvActorSets(favs, blks);
        $("actorsStatsPill").textContent = "收藏 " + favs.length + " · 屏蔽 " + blks.length;
        $("favActorsCount").textContent = String(favs.length);
        $("blkActorsCount").textContent = String(blks.length);
        const renderList = (el, list, cls, emptyText) => {
          el.innerHTML = "";
          if (!list.length) {
            const sp = document.createElement("span");
            sp.className = "actor-empty";
            sp.textContent = emptyText;
            el.append(sp);
            return;
          }
          for (const a of list) {
            const chip = document.createElement("span");
            chip.className = "actor-chip " + cls;
            const nm = document.createElement("span");
            nm.textContent = a.name;
            const del = document.createElement("button");
            del.type = "button";
            del.className = "actor-chip-del";
            del.title = "移除 " + a.name;
            del.textContent = "×";
            del.onclick = async () => {
              del.disabled = true;
              try {
                await api("/api/actors?name=" + encodeURIComponent(a.name), { method: "DELETE" });
                toast("已移除：" + a.name);
                loadActors();
              } catch (e) { toast("移除失败：" + e.message); del.disabled = false; }
            };
            chip.append(nm, del);
            el.append(chip);
          }
        };
        renderList($("favActorsList"), favs, "is-fav", "暂无收藏演员，可在 JavDB 详情页点击演员资料卡一键收藏");
        renderList($("blkActorsList"), blks, "is-blk", "暂无屏蔽演员");
      } catch (e) {
        $("actorsStatsPill").textContent = "读取失败";
      }
    }

    async function addActorQuick(kind) {
      const inp = $("actorAddInput");
      const name = inp.value.trim();
      if (!name) { toast("请输入演员姓名"); inp.focus(); return; }
      try {
        await api("/api/actors", { method: "POST", body: JSON.stringify({ name, kind }) });
        inp.value = "";
        toast((kind === "blocked" ? "已屏蔽演员：" : "已收藏演员：") + name);
        loadActors();
      } catch (e) { toast("保存失败：" + e.message); }
    }
    $("addFavActorBtn").onclick = () => addActorQuick("favorite");
    $("addBlkActorBtn").onclick = () => addActorQuick("blocked");
    $("refreshActorsBtn").onclick = () => loadActors();
    $("actorAddInput").addEventListener("keydown", (e) => {
      if (e.key === "Enter") { e.preventDefault(); addActorQuick("favorite"); }
    });

    // ---- Media Library Card Gallery (JavDB-style cards with direct cover URLs, actor/tag facets & trailer modal) ----
    let trailerPlayGen = 0;
    let trailerAbortCtrl = null;
    function closeTrailerModal() {
      trailerPlayGen++;
      if (trailerAbortCtrl) {
        try { trailerAbortCtrl.abort(); } catch (_) {}
        trailerAbortCtrl = null;
      }
      const modal = $("trailerModal");
      const vid = $("trailerModalVideo");
      if (vid) {
        vid.onerror = null;
        vid.pause();
        vid.removeAttribute("src");
        vid.load();
        vid.hidden = true;
      }
      if (modal) modal.hidden = true;
    }
    $("trailerModalClose").onclick = closeTrailerModal;
    $("trailerModal").addEventListener("click", (e) => {
      if (e.target === $("trailerModal")) closeTrailerModal();
    });
    document.addEventListener("keydown", (e) => {
      if (e.key === "Escape" && !$("trailerModal").hidden) closeTrailerModal();
    });

    function normalizeMttStreamUrl(rawUrl) {
      const s = String(rawUrl || "").trim();
      if (!s) return "";
      const marker = "/api/v1/trailers/stream/";
      const idx = s.indexOf(marker);
      if (idx >= 0) {
        return "/mtt" + s.slice(idx);
      }
      return s;
    }

    async function playGalleryTrailer(code, titleText) {
      const modal = $("trailerModal");
      const vid = $("trailerModalVideo");
      const st = $("trailerModalStatus");
      const normCode = String(code || "").trim().toUpperCase();
      const myGen = ++trailerPlayGen;
      if (trailerAbortCtrl) {
        try { trailerAbortCtrl.abort(); } catch (_) {}
      }
      trailerAbortCtrl = new AbortController();
      const signal = trailerAbortCtrl.signal;

      let curTitle = titleText ? (normCode + " · " + titleText) : normCode;
      $("trailerModalTitle").textContent = curTitle;
      $("trailerModalTitle").dataset.srcTag = "";
      vid.onerror = null;
      vid.pause();
      vid.removeAttribute("src");
      vid.hidden = true;
      st.hidden = false;
      st.textContent = "正在解析 " + normCode + " 的预告片（DMM 优先，MTT 自动兜底）…";
      modal.hidden = false;

      // If caller did not pass a title (e.g. hot-code quick play), enrich modal title asynchronously.
      if (!titleText && typeof fetchAvWorkPreview === "function") {
        fetchAvWorkPreview(normCode).then((prev) => {
          if (myGen !== trailerPlayGen || modal.hidden || !prev || !prev.work) return;
          const w = prev.work;
          const t = w.titleZh || w.title || "";
          const act = Array.isArray(w.actors) && w.actors.length ? (" [" + w.actors.slice(0, 3).join(" / ") + "]") : "";
          if (t || act) {
            const srcBadge = $("trailerModalTitle").dataset.srcTag || "";
            $("trailerModalTitle").textContent = normCode + (t ? (" · " + t) : "") + act + srcBadge;
          }
        }).catch(() => {});
      }

      let playUrl = "";
      let errMsg = "";
      try {
        const res = await api("/api/trailer?code=" + encodeURIComponent(normCode), { signal });
        if (myGen !== trailerPlayGen || modal.hidden) return;
        if (res && res.url) {
          playUrl = res.url;
          if (res.cacheHit === "mtt-fallback") {
            $("trailerModalTitle").dataset.srcTag = " · MTT";
            $("trailerModalTitle").textContent = $("trailerModalTitle").textContent + " · MTT";
          }
        }
      } catch (e) {
        if (myGen !== trailerPlayGen || modal.hidden || (e && e.name === "AbortError")) return;
        errMsg = e.message || String(e);
      }

      // Secondary fallback only if browser natively plays HLS (e.g. Safari) and backend MP4 search missed.
      if (!playUrl && vid.canPlayType("application/vnd.apple.mpegurl")) {
        st.textContent = "MP4 未命中，尝试 MTT HLS 流 " + normCode + "…";
        try {
          const mttRes = await api("/api/mtt/trailers/resolve/" + encodeURIComponent(normCode), { signal });
          if (myGen !== trailerPlayGen || modal.hidden) return;
          if (mttRes && mttRes.signed_stream_url) {
            playUrl = normalizeMttStreamUrl(mttRes.signed_stream_url);
            $("trailerModalTitle").dataset.srcTag = " · MTT";
            $("trailerModalTitle").textContent = $("trailerModalTitle").textContent + " · MTT";
          }
        } catch (e2) {
          if (myGen !== trailerPlayGen || modal.hidden || (e2 && e2.name === "AbortError")) return;
          if (!errMsg) errMsg = e2.message || String(e2);
        }
      }

      if (myGen !== trailerPlayGen || modal.hidden) return;
      if (!playUrl) {
        st.textContent = "暂无可播预告片：" + (errMsg || "DMM 与 MTT 均未找到可用流");
        return;
      }
      st.hidden = true;
      vid.onerror = () => {
        if (myGen !== trailerPlayGen || modal.hidden) return;
        vid.hidden = true;
        st.hidden = false;
        st.textContent = "预告片加载失败，浏览器无法播放该流或上游链接已失效";
      };
      vid.src = playUrl;
      vid.hidden = false;
      vid.play().catch(() => {});
    }

    const EYE_OPEN_SVG = '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.9" stroke-linecap="round" stroke-linejoin="round"><path d="M2 12s3.5-6.5 10-6.5S22 12 22 12s-3.5 6.5-10 6.5S2 12 2 12Z"/><circle cx="12" cy="12" r="2.8"/></svg>';
    const EYE_OFF_SVG = '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.9" stroke-linecap="round" stroke-linejoin="round"><path d="M9.9 4.2A10.7 10.7 0 0 1 12 4c6.5 0 10 8 10 8a17.6 17.6 0 0 1-3.1 4.1"/><path d="M6.6 6.6A17.7 17.7 0 0 0 2 12s3.5 8 10 8a10.4 10.4 0 0 0 5.4-1.5"/><path d="m2 2 20 20"/></svg>';

    function syncNsfwUI() {
      const btn = $("galNsfwBtn");
      $("sec-gallery")?.classList.toggle("is-nsfw-hidden", galNsfwHidden);
      $("sec-playlog")?.classList.toggle("is-nsfw-hidden", galNsfwHidden);
      if (btn) {
        btn.classList.toggle("is-active", galNsfwHidden);
        btn.innerHTML = (galNsfwHidden ? EYE_OFF_SVG : EYE_OPEN_SVG) + "<span>" + (galNsfwHidden ? "NSFW 已隐藏" : "隐藏图片") + "</span>";
      }
    }
    syncNsfwUI();
    $("galNsfwBtn").onclick = () => {
      galNsfwHidden = !galNsfwHidden;
      localStorage.setItem("dbemby_gal_nsfw", galNsfwHidden ? "1" : "0");
      syncNsfwUI();
    };

    // ---- Manual DMM URL Binding Modal ----
    let dmmBindCode = "";
    function openDmmBindModal(code, curCid) {
      dmmBindCode = code;
      $("dmmBindTitle").textContent = "指定 DMM 链接 · " + code;
      $("dmmBindInput").value = curCid || "";
      $("dmmBindModal").hidden = false;
      setTimeout(() => $("dmmBindInput").focus(), 40);
    }
    $("dmmBindClose").onclick = () => { $("dmmBindModal").hidden = true; };
    $("dmmBindModal").addEventListener("click", (e) => { if (e.target === $("dmmBindModal")) $("dmmBindModal").hidden = true; });
    $("dmmBindSubmit").onclick = async () => {
      const dmmUrl = $("dmmBindInput").value.trim();
      if (!dmmUrl) { toast("请输入 DMM 链接或 content_id"); return; }
      const btn = $("dmmBindSubmit");
      btn.disabled = true;
      try {
        await api("/api/library/metadata/refresh", {
          method: "POST",
          body: JSON.stringify({ code: dmmBindCode, dmmUrl }),
        });
        $("dmmBindModal").hidden = true;
        toast("已成功绑定 " + dmmBindCode + " 的 DMM 元数据");
        loadGallery();
      } catch (e) { toast("绑定失败：" + e.message); }
      finally { btn.disabled = false; }
    };
    $("dmmBindInput").addEventListener("keydown", (e) => { if (e.key === "Enter") $("dmmBindSubmit").click(); });

    // ---- Custom Group Assignment Modal ----
    let groupAssignCode = "";
    let groupAssignSelected = new Set();
    function renderGroupAssignList() {
      const list = $("groupAssignList");
      list.innerHTML = "";
      if (!galGroupsCache.length) {
        list.innerHTML = '<div class="sub">尚未创建分组，可在下方输入分组名一键新建。</div>';
        return;
      }
      for (const g of galGroupsCache) {
        const lbl = document.createElement("label");
        lbl.className = "grp-check-item";
        const left = document.createElement("span");
        left.textContent = g.name + "（" + (g.count || 0) + "）";
        const cb = document.createElement("input");
        cb.type = "checkbox";
        cb.checked = groupAssignSelected.has(g.id);
        cb.onchange = () => {
          if (cb.checked) groupAssignSelected.add(g.id);
          else groupAssignSelected.delete(g.id);
        };
        lbl.append(left, cb);
        list.append(lbl);
      }
    }
    function openGroupAssignModal(card) {
      groupAssignCode = card.code;
      groupAssignSelected = new Set((card.groups || []).map((g) => g.id));
      $("groupAssignTitle").textContent = "设置分组 · " + card.code;
      $("groupQuickNewInput").value = "";
      renderGroupAssignList();
      $("groupAssignModal").hidden = false;
    }
    $("groupAssignClose").onclick = () => { $("groupAssignModal").hidden = true; };
    $("groupAssignModal").addEventListener("click", (e) => { if (e.target === $("groupAssignModal")) $("groupAssignModal").hidden = true; });
    $("groupQuickNewBtn").onclick = async () => {
      const name = $("groupQuickNewInput").value.trim();
      if (!name) return;
      try {
        const res = await api("/api/library/groups", { method: "POST", body: JSON.stringify({ name }) });
        galGroupsCache = res.groups || galGroupsCache;
        if (res.group && res.group.id) groupAssignSelected.add(res.group.id);
        $("groupQuickNewInput").value = "";
        renderGroupAssignList();
      } catch (e) { toast("新建分组失败：" + e.message); }
    };
    $("groupAssignSave").onclick = async () => {
      try {
        await api("/api/library/groups/item", {
          method: "PUT",
          body: JSON.stringify({ code: groupAssignCode, groupIds: [...groupAssignSelected] }),
        });
        $("groupAssignModal").hidden = true;
        toast("已保存 " + groupAssignCode + " 的分组");
        loadGallery();
      } catch (e) { toast("保存失败：" + e.message); }
    };
    $("galCreateGroupBtn").onclick = async () => {
      const name = prompt("请输入新分组名称（如：精选收藏、VR 推荐）：");
      if (!name || !name.trim()) return;
      try {
        await api("/api/library/groups", { method: "POST", body: JSON.stringify({ name: name.trim() }) });
        toast("已新建分组：" + name.trim());
        loadGallery();
      } catch (e) { toast("新建分组失败：" + e.message); }
    };

    function renderGalActiveFilters() {
      const box = $("galActiveFilters");
      const q = $("galSearchInput").value.trim();
      box.innerHTML = "";
      const chips = [];
      if (galYear) chips.push({ label: "年份: " + galYear, clear: () => { galYear = ""; galPage = 1; loadGallery(); } });
      if (galGroupId) {
        const gObj = galGroupsCache.find((g) => g.id === galGroupId);
        chips.push({ label: "分组: " + (gObj ? gObj.name : ("#" + galGroupId)), clear: () => { galGroupId = 0; galPage = 1; loadGallery(); } });
      }
      if (galActor) chips.push({ label: "演员: " + galActor, clear: () => { galActor = ""; galPage = 1; loadGallery(); } });
      if (galSeries) chips.push({ label: "系列: " + galSeries, clear: () => { galSeries = ""; galPage = 1; loadGallery(); } });
      if (galTag) chips.push({ label: "标签: " + galTag, clear: () => { galTag = ""; galPage = 1; loadGallery(); } });
      if (q) chips.push({ label: "关键词: " + q, clear: () => { $("galSearchInput").value = ""; galPage = 1; loadGallery(); } });
      if (!chips.length) { box.hidden = true; return; }
      box.hidden = false;
      for (const ch of chips) {
        const sp = document.createElement("span");
        sp.className = "gal-active-chip";
        const tx = document.createElement("span");
        tx.textContent = ch.label;
        const xb = document.createElement("button");
        xb.type = "button";
        xb.textContent = "×";
        xb.onclick = ch.clear;
        sp.append(tx, xb);
        box.append(sp);
      }
      if (chips.length > 1) {
        const clr = document.createElement("button");
        clr.type = "button";
        clr.className = "btn btn-sm";
        clr.textContent = "清空筛选";
        clr.onclick = () => {
          galYear = ""; galGroupId = 0; galActor = ""; galSeries = ""; galTag = ""; $("galSearchInput").value = ""; galPage = 1; loadGallery();
        };
        box.append(clr);
      }
    }

    let lastGalFacetsSig = "";
    function syncGalFacetActiveClasses() {
      $("galYearFacets")?.querySelectorAll(".gal-facet-btn").forEach((b) => b.classList.toggle("is-active", b.dataset.val === galYear));
      $("galGroupFacets")?.querySelectorAll(".gal-facet-btn").forEach((b) => b.classList.toggle("is-active", Number(b.dataset.val) === galGroupId));
      $("galActorFacets")?.querySelectorAll(".gal-facet-btn").forEach((b) => b.classList.toggle("is-active", b.dataset.val === galActor));
      $("galSeriesFacets")?.querySelectorAll(".gal-facet-btn").forEach((b) => b.classList.toggle("is-active", b.dataset.val === galSeries));
      $("galTagFacets")?.querySelectorAll(".gal-facet-btn").forEach((b) => b.classList.toggle("is-active", b.dataset.val === galTag));
    }

    function renderGalFacets(facets) {
      const years = Array.isArray(facets?.years) ? facets.years : [];
      const groups = Array.isArray(facets?.groups) ? facets.groups : [];
      const actors = Array.isArray(facets?.topActors) ? facets.topActors : [];
      const seriesList = Array.isArray(facets?.topSeries) ? facets.topSeries : [];
      const tags = Array.isArray(facets?.topTags) ? facets.topTags : [];
      galGroupsCache = groups;
      const box = $("galFacetsBox");
      box.hidden = false;

      const sig = JSON.stringify([years, groups, actors, seriesList, tags]);
      if (sig === lastGalFacetsSig) {
        syncGalFacetActiveClasses();
        return;
      }
      lastGalFacetsSig = sig;

      const yEl = $("galYearFacets");
      if (!years.length) {
        yEl.innerHTML = '<span class="sub">暂无年份信息</span>';
      } else {
        const frag = document.createDocumentFragment();
        for (const y of years) {
          const b = document.createElement("button");
          b.type = "button";
          b.dataset.val = y.name;
          b.className = "gal-facet-btn" + (galYear === y.name ? " is-active" : "");
          const nm = document.createElement("span");
          nm.textContent = y.name;
          const cnt = document.createElement("span");
          cnt.className = "gal-facet-cnt";
          cnt.textContent = String(y.count);
          b.append(nm, cnt);
          b.onclick = () => { galYear = (galYear === y.name ? "" : y.name); galPage = 1; loadGallery(); };
          frag.append(b);
        }
        yEl.textContent = "";
        yEl.append(frag);
      }

      const gEl = $("galGroupFacets");
      if (!groups.length) {
        gEl.innerHTML = '<span class="sub">暂无自定义分组，点右侧「+ 新建分组」创建</span>';
      } else {
        const frag = document.createDocumentFragment();
        for (const g of groups) {
          const b = document.createElement("button");
          b.type = "button";
          b.dataset.val = String(g.id);
          b.className = "gal-facet-btn" + (galGroupId === g.id ? " is-active" : "");
          const nm = document.createElement("span");
          nm.textContent = g.name;
          const cnt = document.createElement("span");
          cnt.className = "gal-facet-cnt";
          cnt.textContent = String(g.count || 0);
          const del = document.createElement("span");
          del.className = "facet-del";
          del.title = "删除分组（不删除影片）";
          del.textContent = "×";
          del.onclick = async (ev) => {
            ev.stopPropagation();
            if (!confirm("确定删除分组「" + g.name + "」？（不会删除网盘或索引中的影片）")) return;
            try {
              await api("/api/library/groups/" + g.id, { method: "DELETE" });
              if (galGroupId === g.id) galGroupId = 0;
              toast("已删除分组：" + g.name);
              loadGallery();
            } catch (e) { toast("删除失败：" + e.message); }
          };
          b.append(nm, cnt, del);
          b.onclick = () => { galGroupId = (galGroupId === g.id ? 0 : g.id); galPage = 1; loadGallery(); };
          frag.append(b);
        }
        gEl.textContent = "";
        gEl.append(frag);
      }

      const aEl = $("galActorFacets");
      const aFrag = document.createDocumentFragment();
      for (const a of actors) {
        const b = document.createElement("button");
        b.type = "button";
        b.dataset.val = a.name;
        b.className = "gal-facet-btn" + (a.favorite ? " is-fav" : "") + (galActor === a.name ? " is-active" : "");
        const nm = document.createElement("span");
        nm.textContent = (a.favorite ? "★ " : "") + a.name;
        const cnt = document.createElement("span");
        cnt.className = "gal-facet-cnt";
        cnt.textContent = String(a.count);
        b.append(nm, cnt);
        b.onclick = () => { galActor = (galActor === a.name ? "" : a.name); galPage = 1; loadGallery(); };
        aFrag.append(b);
      }
      aEl.textContent = "";
      aEl.append(aFrag);

      const sRow = $("galSeriesFacetRow");
      const sEl = $("galSeriesFacets");
      if (sRow && sEl) {
        sRow.hidden = !seriesList.length;
        const sFrag = document.createDocumentFragment();
        for (const sr of seriesList) {
          const b = document.createElement("button");
          b.type = "button";
          b.dataset.val = sr.name;
          b.className = "gal-facet-btn" + (galSeries === sr.name ? " is-active" : "");
          const nm = document.createElement("span");
          nm.textContent = sr.name;
          const cnt = document.createElement("span");
          cnt.className = "gal-facet-cnt";
          cnt.textContent = String(sr.count);
          b.append(nm, cnt);
          b.onclick = () => { galSeries = (galSeries === sr.name ? "" : sr.name); galPage = 1; loadGallery(); };
          sFrag.append(b);
        }
        sEl.textContent = "";
        sEl.append(sFrag);
      }

      const tEl = $("galTagFacets");
      const tFrag = document.createDocumentFragment();
      for (const t of tags) {
        const b = document.createElement("button");
        b.type = "button";
        b.dataset.val = t.name;
        b.className = "gal-facet-btn" + (galTag === t.name ? " is-active" : "");
        const nm = document.createElement("span");
        nm.textContent = t.name;
        const cnt = document.createElement("span");
        cnt.className = "gal-facet-cnt";
        cnt.textContent = String(t.count);
        b.append(nm, cnt);
        b.onclick = () => { galTag = (galTag === t.name ? "" : t.name); galPage = 1; loadGallery(); };
        tFrag.append(b);
      }
      tEl.textContent = "";
      tEl.append(tFrag);
    }

    let galMetaPollPaused = false;
    function stopGalMetaPoll() {
      galMetaPollPaused = false;
      if (galMetaPollTimer) { clearTimeout(galMetaPollTimer); galMetaPollTimer = null; }
    }
    function scheduleGalMetaPoll() {
      if (galMetaPollTimer) return;
      if (document.hidden) { galMetaPollPaused = true; return; }
      galMetaPollPaused = false;
      galMetaPollTimer = setTimeout(async () => {
        galMetaPollTimer = null;
        if (document.hidden) { galMetaPollPaused = true; return; }
        try {
          const st = await api("/api/library/metadata/status");
          const p = st.refresh || {};
          if (p.running) {
            $("galMetaCoverage").textContent = "补全中 " + (p.done || 0) + "/" + (p.total || 0) + (p.currentCode ? (" · " + p.currentCode) : "");
            scheduleGalMetaPoll();
          } else {
            $("galRefreshMissingBtn").disabled = false;
            toast("元数据补全完成：成功 " + (p.success || 0) + " 部" + (p.failed ? ("，未命中 " + p.failed + " 部") : ""));
            if (currentSection === "gallery") loadGallery();
            loadHealth();
          }
        } catch (_) {
          $("galRefreshMissingBtn").disabled = false;
        }
      }, 1400);
    }

    function updateGalRefreshUI(prog, coverage, total) {
      const covEl = $("galMetaCoverage");
      const btnMiss = $("galRefreshMissingBtn");
      if (prog && prog.running) {
        covEl.textContent = "补全中 " + (prog.done || 0) + "/" + (prog.total || 0);
        btnMiss.disabled = true;
        scheduleGalMetaPoll();
      } else {
        stopGalMetaPoll();
        covEl.textContent = "元数据 " + (coverage ?? 0) + "/" + (total ?? 0);
        btnMiss.disabled = false;
      }
    }

    function buildGalleryCard(card) {
      const m = card.meta || {};
      const el = document.createElement("article");
      el.className = "gal-card" + ((card.favoriteActors && card.favoriteActors.length) ? " has-fav" : "");

      const cover = document.createElement("div");
      cover.className = "gal-cover";
      if (m.coverUrl) {
        const img = document.createElement("img");
        img.src = m.coverUrl;
        img.alt = card.code;
        img.loading = "lazy";
        img.referrerPolicy = "no-referrer";
        img.onerror = () => {
          if (m.thumbUrl && img.src !== m.thumbUrl) {
            img.src = m.thumbUrl;
          } else {
            img.remove();
            const ph = document.createElement("div");
            ph.className = "gal-cover-placeholder";
            ph.append(document.createTextNode(card.code));
            const s = document.createElement("span");
            s.textContent = "暂无直链封面";
            ph.append(s);
            cover.prepend(ph);
          }
        };
        cover.append(img);
      } else {
        const ph = document.createElement("div");
        ph.className = "gal-cover-placeholder";
        ph.append(document.createTextNode(card.code));
        const bindQuick = document.createElement("button");
        bindQuick.type = "button";
        bindQuick.className = "gal-bind-quick";
        bindQuick.textContent = "手动指定 DMM 链接";
        bindQuick.onclick = () => openDmmBindModal(card.code, m.contentId || "");
        ph.append(bindQuick);
        cover.append(ph);
      }

      const tl = document.createElement("div");
      tl.className = "gal-badges-tl";
      const codeBadge = document.createElement("span");
      codeBadge.className = "gal-code-badge";
      codeBadge.textContent = card.code;
      tl.append(codeBadge);
      if (card.isVr) {
        const vb = document.createElement("span");
        vb.className = "gal-vr-badge";
        vb.textContent = "VR";
        tl.append(vb);
      }
      if (card.partCount > 1) {
        const pb = document.createElement("span");
        pb.className = "gal-part-badge";
        pb.textContent = card.partCount + "P";
        tl.append(pb);
      }

      const tr = document.createElement("div");
      tr.className = "gal-badges-tr";
      if (card.favoriteActors && card.favoriteActors.length) {
        const fb = document.createElement("span");
        fb.className = "gal-fav-badge";
        fb.textContent = "★ " + card.favoriteActors[0];
        tr.append(fb);
      }
      const bindBtn = document.createElement("button");
      bindBtn.type = "button";
      bindBtn.className = "gal-ref-btn";
      bindBtn.title = "手动指定 DMM 链接或 content_id";
      bindBtn.textContent = "🔗";
      bindBtn.onclick = () => openDmmBindModal(card.code, m.contentId || "");

      const refBtn = document.createElement("button");
      refBtn.type = "button";
      refBtn.className = "gal-ref-btn";
      refBtn.title = "刷新此作品 DMM 元数据";
      refBtn.textContent = "↻";
      refBtn.onclick = async () => {
        refBtn.disabled = true;
        try {
          await api("/api/library/metadata/refresh", { method: "POST", body: JSON.stringify({ code: card.code }) });
          toast("已更新 " + card.code + " 元数据");
          loadGallery();
        } catch (e) { toast("刷新失败：" + e.message); }
        finally { refBtn.disabled = false; }
      };
      const delCardBtn = document.createElement("button");
      delCardBtn.type = "button";
      delCardBtn.className = "gal-ref-btn";
      delCardBtn.title = "删除作品（可选同步删 Emby 与 115 网盘文件）";
      delCardBtn.textContent = "🗑";
      delCardBtn.onclick = () => openDeleteWorkModal({
        code: card.code,
        pickCode: "",
        desc: card.code + "（共 " + (card.partCount || 1) + " 个视频 · " + fmtSize(card.totalSize) + (card.isVr ? " · VR" : "") + "）",
        defaultLocal: true,
        defaultEmby: true,
        default115: false,
        has115: true,
        onDone: () => { loadGallery(); loadHealth(); },
      });
      tr.append(bindBtn, refBtn, delCardBtn);

      const bar = document.createElement("div");
      bar.className = "gal-cover-bar";

      const trBtn = document.createElement("button");
      trBtn.type = "button";
      trBtn.className = "gal-act-btn";
      trBtn.textContent = "▶ 预告片";
      trBtn.onclick = () => playGalleryTrailer(card.code, m.titleZh || m.title || "");

      const playTarget = (card.partCount > 1 && card.m3uUrl) ? card.m3uUrl : card.shortUrl;
      const scheme = effectiveScheme(card.isVr);
      let playEl;
      if (scheme === "copy") {
        playEl = document.createElement("button");
        playEl.type = "button";
        playEl.className = "gal-act-btn is-primary";
        playEl.textContent = "复制短链";
        playEl.onclick = () => copyText(playTarget, "已复制 " + card.code + " 播放链接");
      } else {
        playEl = document.createElement("a");
        playEl.className = "gal-act-btn is-primary";
        playEl.href = buildPlayerHref(playTarget, card.isVr);
        playEl.textContent = "▶ " + (PLAYER_LABELS[scheme] || scheme) + (card.partCount > 1 ? " 连播" : " 正片");
      }

      bar.append(trBtn, playEl);
      cover.append(tl, tr, bar);

      const body = document.createElement("div");
      body.className = "gal-body";

      const titleEl = document.createElement("div");
      titleEl.className = "gal-title";
      const displayTitle = m.titleZh || m.title || (card.items?.[0]?.fileName || card.code);
      titleEl.textContent = displayTitle;
      titleEl.title = displayTitle;

      const metaLine = document.createElement("div");
      metaLine.className = "gal-meta-line";
      const pieces = [];
      if (m.releaseDate) pieces.push(m.releaseDate);
      if (m.durationSec > 0) pieces.push(Math.round(m.durationSec / 60) + "分钟");
      if (m.maker) pieces.push(m.maker);
      pieces.push(fmtSize(card.totalSize));
      const metaSpan = document.createElement("span");
      metaSpan.className = "mono";
      metaSpan.textContent = pieces.join(" · ");
      metaLine.append(metaSpan);
      if (m.sources) {
        const srcPill = document.createElement("span");
        srcPill.className = "gal-src-pill";
        srcPill.textContent = m.sources.toUpperCase();
        metaLine.append(srcPill);
      }

      body.append(titleEl, metaLine);

      // Year + Custom Groups Row
      const grpRow = document.createElement("div");
      grpRow.className = "gal-tags";
      if (card.year) {
        const yb = document.createElement("button");
        yb.type = "button";
        yb.className = "gal-year-pill";
        yb.textContent = card.year;
        yb.title = "点击筛选 " + card.year + " 年作品";
        yb.onclick = () => { galYear = (galYear === card.year ? "" : card.year); galPage = 1; loadGallery(); };
        grpRow.append(yb);
      }
      for (const cg of (card.groups || [])) {
        const gb = document.createElement("button");
        gb.type = "button";
        gb.className = "gal-group-pill";
        gb.textContent = cg.name;
        gb.title = "点击筛选分组：" + cg.name;
        gb.onclick = () => { galGroupId = (galGroupId === cg.id ? 0 : cg.id); galPage = 1; loadGallery(); };
        grpRow.append(gb);
      }
      const addGrpBtn = document.createElement("button");
      addGrpBtn.type = "button";
      addGrpBtn.className = "gal-group-pill is-add";
      addGrpBtn.textContent = "+ 分组";
      addGrpBtn.onclick = () => openGroupAssignModal(card);
      grpRow.append(addGrpBtn);
      body.append(grpRow);

      const actorTags = Array.isArray(card.actorTags) ? card.actorTags : [];
      if (actorTags.length) {
        const actorsRow = document.createElement("div");
        actorsRow.className = "gal-actors";
        const showActors = actorTags.slice(0, 6);
        for (const a of showActors) {
          const btn = document.createElement("button");
          btn.type = "button";
          btn.className = "gal-actor-tag" + (a.favorite ? " is-fav" : "");
          btn.textContent = (a.favorite ? "★ " : "") + a.name;
          const tips = [];
          if (a.age) tips.push(a.age + "岁");
          if (a.height) tips.push(a.height);
          if (a.measurements) tips.push(a.measurements);
          btn.title = tips.length ? (a.name + "（" + tips.join(" · ") + "）· 点击筛选") : ("点击筛选演员：" + a.name);
          btn.onclick = () => { galActor = (galActor === a.name ? "" : a.name); galPage = 1; loadGallery(); };
          actorsRow.append(btn);
        }
        if (actorTags.length > 6) {
          const more = document.createElement("span");
          more.className = "gal-tag-pill";
          more.textContent = "+" + (actorTags.length - 6) + " 位演员";
          actorsRow.append(more);
        }
        body.append(actorsRow);
      }

      const seriesName = (m.series || "").trim();
      const tags = Array.isArray(m.tags) ? m.tags : [];
      if (seriesName || tags.length) {
        const tagsRow = document.createElement("div");
        tagsRow.className = "gal-tags";
        if (seriesName) {
          const sb = document.createElement("button");
          sb.type = "button";
          sb.className = "gal-series-pill" + (galSeries === seriesName ? " is-active" : "");
          sb.textContent = "系列 · " + seriesName;
          sb.title = "点击筛选同系列作品：" + seriesName;
          sb.onclick = () => { galSeries = (galSeries === seriesName ? "" : seriesName); galPage = 1; loadGallery(); };
          tagsRow.append(sb);
        }
        const maxInit = 6;
        const appendTagBtn = (tg) => {
          const tb = document.createElement("button");
          tb.type = "button";
          tb.className = "gal-tag-pill" + (galTag === tg ? " is-active" : "");
          tb.textContent = tg;
          tb.onclick = () => { galTag = (galTag === tg ? "" : tg); galPage = 1; loadGallery(); };
          tagsRow.append(tb);
        };
        tags.slice(0, maxInit).forEach(appendTagBtn);
        if (tags.length > maxInit) {
          const moreBtn = document.createElement("button");
          moreBtn.type = "button";
          moreBtn.className = "gal-tag-pill";
          moreBtn.textContent = "+" + (tags.length - maxInit);
          moreBtn.onclick = () => {
            moreBtn.remove();
            tags.slice(maxInit).forEach(appendTagBtn);
          };
          tagsRow.append(moreBtn);
        }
        body.append(tagsRow);
      }

      el.append(cover, body);
      return el;
    }

    let galAbortCtrl = null;
    let galReqSeq = 0;
    async function loadGallery() {
      renderGalActiveFilters();
      if (galAbortCtrl) galAbortCtrl.abort();
      galAbortCtrl = new AbortController();
      const mySeq = ++galReqSeq;
      try {
        const qs = new URLSearchParams({
          page: String(galPage),
          pageSize: String(galPageSize),
          filter: galFilter,
          sort: galSort,
        });
        const q = $("galSearchInput").value.trim();
        if (q) qs.set("q", q);
        if (galYear) qs.set("year", galYear);
        if (galGroupId) qs.set("groupId", String(galGroupId));
        if (galActor) qs.set("actor", galActor);
        if (galSeries) qs.set("series", galSeries);
        if (galTag) qs.set("tag", galTag);
        const res = await api("/api/library/cards?" + qs.toString(), { signal: galAbortCtrl.signal });
        if (mySeq !== galReqSeq) return;
        galPage = res.page || 1;
        galTotalPages = res.totalPages || 1;
        $("navGalleryBadge").textContent = res.total ?? 0;
        updateGalRefreshUI(res.refresh, res.metaCoverage, res.total);
        renderGalFacets(res.facets);

        const grid = $("galGrid");
        const cards = Array.isArray(res.items) ? res.items : [];
        const frag = document.createDocumentFragment();
        if (!cards.length) {
          const emp = document.createElement("div");
          emp.className = "card";
          emp.style.gridColumn = "1 / -1";
          emp.innerHTML = '<p class="sub">当前筛选条件下没有匹配的作品。</p>';
          frag.append(emp);
        } else {
          for (const card of cards) frag.append(buildGalleryCard(card));
        }
        grid.textContent = "";
        grid.append(frag);
        $("galPagerInfo").textContent = "第 " + galPage + " / " + galTotalPages + " 页 · 匹配 " + (res.filtered ?? 0) + " 部（库内共 " + (res.total ?? 0) + " 部）";
        $("galPgJump").value = galPage;
        $("galPgJump").max = galTotalPages;
        $("galPgFirst").disabled = galPage <= 1;
        $("galPgPrev").disabled = galPage <= 1;
        $("galPgNext").disabled = galPage >= galTotalPages;
        $("galPgLast").disabled = galPage >= galTotalPages;
      } catch (e) {
        if (e && e.name === "AbortError") return;
        if (mySeq !== galReqSeq) return;
        const g = $("galGrid");
        g.innerHTML = "";
        const card = document.createElement("div");
        card.className = "card";
        card.style.gridColumn = "1 / -1";
        const p = document.createElement("p");
        p.className = "sub";
        p.textContent = "加载媒体库失败（请前往「系统与账号」保存对接 Token）：" + (e.message || e);
        card.append(p);
        g.append(card);
      }
    }

    $("galSearchInput").addEventListener("input", () => {
      clearTimeout(galSearchTimer);
      galSearchTimer = setTimeout(() => { galPage = 1; loadGallery(); }, 220);
    });
    document.querySelectorAll("#galFilterTabs .tab-btn").forEach((btn) => {
      btn.addEventListener("click", () => {
        galFilter = btn.dataset.gfilter;
        galPage = 1;
        document.querySelectorAll("#galFilterTabs .tab-btn").forEach((b) => b.classList.toggle("active", b.dataset.gfilter === galFilter));
        loadGallery();
      });
    });
    $("galSortSelect").onchange = () => { galSort = $("galSortSelect").value; galPage = 1; loadGallery(); };
    $("galPageSizeSelect").onchange = () => { galPageSize = Number($("galPageSizeSelect").value) || 24; galPage = 1; loadGallery(); };
    $("galPgFirst").onclick = () => { galPage = 1; loadGallery(); window.scrollTo({ top: 0, behavior: "smooth" }); };
    $("galPgPrev").onclick = () => { if (galPage > 1) { galPage--; loadGallery(); window.scrollTo({ top: 0, behavior: "smooth" }); } };
    $("galPgNext").onclick = () => { if (galPage < galTotalPages) { galPage++; loadGallery(); window.scrollTo({ top: 0, behavior: "smooth" }); } };
    $("galPgLast").onclick = () => { galPage = galTotalPages; loadGallery(); window.scrollTo({ top: 0, behavior: "smooth" }); };
    $("galPgJump").onchange = () => {
      const p = Math.max(1, Math.min(galTotalPages, Number($("galPgJump").value) || 1));
      galPage = p; loadGallery(); window.scrollTo({ top: 0, behavior: "smooth" });
    };
    $("galToggleActorsBtn").onclick = () => {
      const el = $("galActorFacets");
      const exp = el.classList.toggle("is-expanded");
      $("galToggleActorsBtn").textContent = exp ? "收起" : "展开";
    };
    $("galToggleSeriesBtn").onclick = () => {
      const el = $("galSeriesFacets");
      const exp = el.classList.toggle("is-expanded");
      $("galToggleSeriesBtn").textContent = exp ? "收起" : "展开";
    };
    $("galToggleTagsBtn").onclick = () => {
      const el = $("galTagFacets");
      const exp = el.classList.toggle("is-expanded");
      $("galToggleTagsBtn").textContent = exp ? "收起" : "展开";
    };
    async function triggerBatchMetaRefresh(onlyMissing) {
      try {
        const res = await api("/api/library/metadata/refresh", {
          method: "POST",
          body: JSON.stringify({ onlyMissing }),
        });
        const p = res.refresh || {};
        if (!p.running && p.total === 0) {
          toast("所有作品元数据均已补全，无需重复拉取");
          return;
        }
        toast("已启动后台元数据补全（共 " + (p.total || 0) + " 部）…");
        updateGalRefreshUI(p, null, p.total);
      } catch (e) { toast("启动补全失败：" + e.message); }
    }
    $("galRefreshMissingBtn").onclick = () => triggerBatchMetaRefresh(true);
    $("galRefreshAllBtn").onclick = () => triggerBatchMetaRefresh(false);

    // ---- Integrated Playback History (Paginated + SSE + One-click Clear + 5-Field Cron Retention) ----
    const PL_STATUS_LABELS = { in_progress: "观看中", completed: "已看完", quick_preview: "快览 / 瞬关" };
    const PL_CRON_PRESETS = { daily: "0 4 * * *", weekly: "0 4 * * 1", monthly: "0 4 1 * *" };
    function fmtDurationSec(s) {
      s = Math.max(0, Math.floor(s || 0));
      const h = Math.floor(s / 3600), m = Math.floor((s % 3600) / 60), sec = s % 60;
      const p = (n) => String(n).padStart(2, "0");
      return h > 0 ? (h + ":" + p(m) + ":" + p(sec)) : (p(m) + ":" + p(sec));
    }
    function fmtDateTimeMs(ms) {
      if (!ms) return "-";
      return new Date(ms).toLocaleString("zh-CN", { hour12: false });
    }
    function syncCronInputs() {
      const mode = $("plCleanMode").value;
      const exprEl = $("plCronExpr");
      if (PL_CRON_PRESETS[mode]) {
        exprEl.value = PL_CRON_PRESETS[mode];
        exprEl.readOnly = true;
      } else if (mode === "cron") {
        exprEl.readOnly = false;
      } else {
        exprEl.readOnly = true;
      }
    }
    let plRetentionDirty = false;
    $("plCleanMode").onchange = () => { plRetentionDirty = true; syncCronInputs(); };
    $("plKeepDays").addEventListener("input", () => { plRetentionDirty = true; });
    $("plCronExpr").addEventListener("input", () => { plRetentionDirty = true; });

    function renderRetention(ret, forceApply) {
      if (!ret) return;
      const ae = document.activeElement;
      const editing = !forceApply && (plRetentionDirty || ae === $("plCleanMode") || ae === $("plKeepDays") || ae === $("plCronExpr"));
      if (!editing) {
        $("plCleanMode").value = ret.enabled ? (ret.mode || "daily") : "off";
        $("plKeepDays").value = ret.keepDays ?? 30;
        $("plCronExpr").value = ret.cronExpr || "0 4 * * *";
        syncCronInputs();
        plRetentionDirty = false;
      }
      const pill = $("plCronNextPill");
      if (ret.enabled && ret.nextRunText) {
        pill.className = "pill ok mono";
        pill.textContent = "下次清理: " + ret.nextRunText;
      } else {
        pill.className = "pill mono";
        pill.textContent = "未启用";
      }
      if (ret.lastCleanAt) {
        $("plCronMeta").textContent = "上次自动/手动清理：" + fmtDateTimeMs(ret.lastCleanAt) + "（删除 " + (ret.lastCleanDeleted ?? 0) + " 条）· 标准 5 字段 Cron：分 时 日 月 周";
      }
    }

    let plAbortCtrl = null;
    let plReqSeq = 0;
    let plSseThrottleTimer = null;
    let plRenderedKeys = [];
    const plRowRefs = new Map();

    function formatPlaylogMeta(it) {
      return "定位: " + fmtDurationSec(it.positionSec) + " / " + fmtDurationSec(it.durationSec) + " (" + (it.progressPct || 0) + "%)" +
        "  ·  实看: " + fmtDurationSec(it.lastWatchedSec) + "（累计 " + fmtDurationSec(it.totalWatchedSec) + "）" +
        "  ·  跳转: " + (it.lastSeekCount || 0) + " 次" +
        "  ·  播放: " + (it.playCount || 1) + " 次" +
        "  ·  更新: " + fmtDateTimeMs(it.updatedAt);
    }

    async function loadPlaylog() {
      if (plAbortCtrl) plAbortCtrl.abort();
      plAbortCtrl = new AbortController();
      const mySeq = ++plReqSeq;
      try {
        const qs = new URLSearchParams({
          page: String(plPage),
          pageSize: String(plPageSize),
          status: plStatus,
        });
        const q = $("plSearchInput").value.trim();
        if (q) qs.set("q", q);
        const res = await api("/api/playlog/history?" + qs.toString(), { signal: plAbortCtrl.signal });
        if (mySeq !== plReqSeq) return;
        plPage = res.page || 1;
        plTotalPages = res.totalPages || 1;
        const st = res.stats || {};
        $("plTotal").textContent = st.total ?? 0;
        $("plInProg").textContent = st.inProgress ?? 0;
        $("plDone").textContent = st.completed ?? 0;
        $("plQuick").textContent = st.quickPreview ?? 0;
        $("navPlaylogBadge").textContent = st.total ?? 0;
        renderRetention(res.retention);

        const list = $("plList");
        const items = Array.isArray(res.items) ? res.items : [];
        const schemeSig = adminPlayerScheme + "|" + adminVrPlayerScheme + "|" + (playerMultiWindow ? 1 : 0);
        const nextKeys = items.map((it) => it.workKey + "|" + (it.coverUrl || "") + "|" + (it.sourceUrl || "") + "|" + (it.title || it.fileName || "") + "|" + schemeSig);
        const sameLayout = items.length > 0 && nextKeys.length === plRenderedKeys.length && nextKeys.every((k, idx) => k === plRenderedKeys[idx]);

        if (sameLayout) {
          // Patch progress bars, timestamps & status badges in-place so thumbnails never flicker every 8s!
          for (const it of items) {
            const ref = plRowRefs.get(it.workKey);
            if (!ref) continue;
            ref.stPill.className = "pill " + (it.status === "completed" ? "ok" : it.status === "quick_preview" ? "warn" : "");
            ref.stPill.textContent = PL_STATUS_LABELS[it.status] || it.status;
            ref.barFg.className = "pl-bar-fg " + (it.status || "");
            ref.barFg.style.width = Math.min(100, Math.max(2, it.progressPct || 0)) + "%";
            ref.meta.textContent = formatPlaylogMeta(it);
            if (ref.resumeLabel) {
              ref.resumeLabel.textContent = (ref.isCopy ? "复制续播链 (" : "▶ 续播 (") + fmtDurationSec(it.positionSec) + ")";
            }
          }
        } else {
          plRenderedKeys = nextKeys;
          plRowRefs.clear();
          if (!items.length) {
            list.innerHTML = '<p class="sub">暂无播放记录。使用本机 MPV 播放 115 影片后，进度与快进位置会实时同步到这里。</p>';
          } else {
            const frag = document.createDocumentFragment();
            for (const it of items) {
              const row = document.createElement("div");
              row.className = "pl-item";
              if (it.coverUrl) {
                const img = document.createElement("img");
                img.className = "pl-thumb";
                img.src = it.coverUrl;
                img.alt = it.code || "";
                img.loading = "lazy";
                img.decoding = "async";
                img.referrerPolicy = "no-referrer";
                img.onerror = () => img.remove();
                row.append(img);
              }
              const body = document.createElement("div");
              body.className = "pl-body";

              const top = document.createElement("div");
              top.className = "pl-top";
              const left = document.createElement("div");
              left.className = "pl-top-left";
              const codeEl = document.createElement("span");
              codeEl.className = "mono";
              codeEl.style.fontWeight = "700";
              codeEl.style.color = "var(--fg-strong)";
              codeEl.textContent = it.code || it.workKey;
              const stPill = document.createElement("span");
              stPill.className = "pill " + (it.status === "completed" ? "ok" : it.status === "quick_preview" ? "warn" : "");
              stPill.textContent = PL_STATUS_LABELS[it.status] || it.status;
              const nameEl = document.createElement("span");
              nameEl.className = "sub pl-title";
              const fullTitle = it.title || it.fileName || "";
              nameEl.textContent = fullTitle;
              if (fullTitle) nameEl.title = fullTitle;
              left.append(codeEl, stPill, nameEl);

              const right = document.createElement("div");
              right.className = "pl-top-right";
              let resumeLabel = null;
              let isCopy = false;
              if (it.sourceUrl && /^https?:\/\//i.test(it.sourceUrl)) {
                const isVr = VR_CODE_RE.test(it.code || "");
                const mode = effectiveScheme(isVr);
                if (mode === "copy") {
                  isCopy = true;
                  const cpBtn = document.createElement("button");
                  cpBtn.type = "button";
                  cpBtn.className = "btn btn-sm btn-primary pl-resume-btn";
                  cpBtn.textContent = "复制续播链 (" + fmtDurationSec(it.positionSec) + ")";
                  cpBtn.onclick = () => copyText(it.sourceUrl, "已复制 " + (it.code || it.workKey) + " 播放链接");
                  resumeLabel = cpBtn;
                  right.append(cpBtn);
                } else {
                  const a = document.createElement("a");
                  a.className = "btn btn-sm btn-primary pl-resume-btn";
                  a.href = buildPlayerHref(it.sourceUrl, isVr);
                  a.textContent = "▶ 续播 (" + fmtDurationSec(it.positionSec) + ")";
                  resumeLabel = a;
                  right.append(a);
                }
              }
              const del = document.createElement("button");
              del.type = "button";
              del.className = "btn btn-sm pl-del-btn";
              del.textContent = "删除";
              del.onclick = async () => {
                del.disabled = true;
                try {
                  await api("/api/playlog/history?key=" + encodeURIComponent(it.workKey), { method: "DELETE" });
                  plRenderedKeys = [];
                  loadPlaylog();
                } catch (e) {
                  toast("删除失败：" + (e.message || e));
                  del.disabled = false;
                }
              };
              right.append(del);
              top.append(left, right);

              const barBg = document.createElement("div");
              barBg.className = "pl-bar-bg";
              const barFg = document.createElement("div");
              barFg.className = "pl-bar-fg " + (it.status || "");
              barFg.style.width = Math.min(100, Math.max(2, it.progressPct || 0)) + "%";
              barBg.append(barFg);

              const meta = document.createElement("div");
              meta.className = "pl-meta";
              meta.textContent = formatPlaylogMeta(it);

              body.append(top, barBg, meta);
              row.append(body);
              frag.append(row);
              plRowRefs.set(it.workKey, { stPill, barFg, meta, resumeLabel, isCopy });
            }
            list.textContent = "";
            list.append(frag);
          }
        }
        $("plPagerInfo").textContent = "第 " + plPage + " / " + plTotalPages + " 页 · 匹配 " + (res.filtered ?? 0) + " 条（共 " + (res.total ?? 0) + " 条）";
        $("plPgJump").value = plPage;
        $("plPgJump").max = plTotalPages;
        $("plPgFirst").disabled = plPage <= 1;
        $("plPgPrev").disabled = plPage <= 1;
        $("plPgNext").disabled = plPage >= plTotalPages;
        $("plPgLast").disabled = plPage >= plTotalPages;
      } catch (e) {
        if (e && e.name === "AbortError") return;
        if (mySeq !== plReqSeq) return;
        plRenderedKeys = [];
        plRowRefs.clear();
        const listEl = $("plList");
        listEl.innerHTML = "";
        const p = document.createElement("p");
        p.className = "sub";
        p.textContent = "读取播放记录失败（请检查 Token）：" + (e.message || e);
        listEl.append(p);
      }
    }

    function connectPlaylogSSE() {
      closePlaylogSSE();
      if (currentSection !== "playlog" || document.hidden) return;
      if (authRequired && !token) return;
      const url = "/api/playlog/stream" + (token ? ("?token=" + encodeURIComponent(token)) : "");
      try {
        plSSE = new EventSource(url);
        plSSE.addEventListener("connected", () => setPill($("plSsePill"), "ok", "实时同步中"));
        plSSE.addEventListener("update", () => {
          if (currentSection !== "playlog" || document.hidden) return;
          if (plSseThrottleTimer) return;
          plSseThrottleTimer = setTimeout(() => {
            plSseThrottleTimer = null;
            if (currentSection === "playlog" && !document.hidden) loadPlaylog();
          }, 600);
        });
        plSSE.onerror = () => setPill($("plSsePill"), "warn", "重连中");
      } catch (_) {}
    }

    $("plSearchInput").addEventListener("input", () => {
      clearTimeout(plSearchTimer);
      plSearchTimer = setTimeout(() => { plPage = 1; loadPlaylog(); }, 220);
    });
    document.querySelectorAll("#plStatusTabs .tab-btn").forEach((b) => {
      b.onclick = () => {
        plStatus = b.dataset.plst;
        plPage = 1;
        document.querySelectorAll("#plStatusTabs .tab-btn").forEach((x) => x.classList.toggle("active", x === b));
        loadPlaylog();
      };
    });
    $("plPageSizeSelect").onchange = () => { plPageSize = Number($("plPageSizeSelect").value) || 20; plPage = 1; loadPlaylog(); };
    $("plPgFirst").onclick = () => { plPage = 1; loadPlaylog(); };
    $("plPgPrev").onclick = () => { if (plPage > 1) { plPage--; loadPlaylog(); } };
    $("plPgNext").onclick = () => { if (plPage < plTotalPages) { plPage++; loadPlaylog(); } };
    $("plPgLast").onclick = () => { plPage = plTotalPages; loadPlaylog(); };
    $("plPgJump").onchange = () => { plPage = Math.max(1, Math.min(plTotalPages, Number($("plPgJump").value) || 1)); loadPlaylog(); };
    $("plClearQuickBtn").onclick = async () => {
      try {
        const res = await api("/api/playlog/clear-quick", { method: "POST" });
        toast("已清理 " + (res.deleted || 0) + " 条快览记录");
        loadPlaylog();
      } catch (e) { toast("清理失败：" + e.message); }
    };
    $("plClearAllBtn").onclick = async () => {
      if (!confirm("确定要一键删除全部播放记录？此操作不可恢复。")) return;
      try {
        const res = await api("/api/playlog/history", { method: "DELETE" });
        toast("已清空全部播放记录（共 " + (res.deleted || 0) + " 条）");
        loadPlaylog();
      } catch (e) { toast("清空失败：" + e.message); }
    };
    $("plSaveCronBtn").onclick = async () => {
      const mode = $("plCleanMode").value;
      const keepDays = Math.max(0, Number($("plKeepDays").value) || 0);
      const cronExpr = $("plCronExpr").value.trim();
      try {
        const res = await api("/api/playlog/retention", {
          method: "PUT",
          body: JSON.stringify({ enabled: mode !== "off", mode, cronExpr, keepDays }),
        });
        renderRetention(res.retention, true);
        toast(mode === "off" ? "已关闭自动清理" : ("已保存自动清理策略，下次执行：" + (res.retention?.nextRunText || cronExpr)));
      } catch (e) { toast("策略校验失败：" + e.message); }
    };
    $("plRunCronBtn").onclick = async () => {
      const days = Math.max(0, Number($("plKeepDays").value) || 0);
      const msg = days === 0 ? "当前保留天数为 0，立即执行将删除全部播放记录，确认吗？" : ("确认立即删除 " + days + " 天前的旧播放记录？");
      if (!confirm(msg)) return;
      try {
        const res = await api("/api/playlog/retention/run", {
          method: "POST",
          body: JSON.stringify({ keepDays: days }),
        });
        renderRetention(res.retention);
        toast("已按规则清理 " + (res.deleted || 0) + " 条记录");
        loadPlaylog();
      } catch (e) { toast("执行失败：" + e.message); }
    };

    let healthPollTimer = null;
    function scheduleHealthPoll() {
      if (healthPollTimer) clearTimeout(healthPollTimer);
      healthPollTimer = setTimeout(async () => {
        healthPollTimer = null;
        if (!document.hidden) {
          await loadHealth();
        }
        scheduleHealthPoll();
      }, 15000);
    }

    document.addEventListener("visibilitychange", () => {
      if (document.hidden) {
        if (sse) { sse.close(); sse = null; }
        closePlaylogSSE();
      } else {
        loadHealth();
        connectSSE();
        if (galMetaPollPaused) scheduleGalMetaPoll();
        if (currentSection === "playlog") { loadPlaylog(); connectPlaylogSSE(); }
      }
    });

    $("headerTokenWarnBtn").onclick = () => {
      switchSection("settings");
      setTimeout(() => {
        const inp = $("tokenInput");
        if (inp) { inp.focus(); inp.select(); }
      }, 60);
    };
    $("toggleTokenVisBtn").onclick = () => {
      const inp = $("tokenInput");
      inp.type = inp.type === "password" ? "text" : "password";
    };
    $("copyTokenBtn").onclick = () => {
      const val = ($("tokenInput").value || "").trim();
      if (!val) { toast("当前未填写 Token"); return; }
      copyText(val, "已复制对接 Token");
    };
    $("saveTokenBtn").onclick = () => {
      token = $("tokenInput").value.trim();
      localStorage.setItem(TOKEN_KEY, token);
      toast("Token 已保存");
      loadAuth();
      if (currentSection === "settings" || currentSection === "trailers") { loadSettings(); if (currentSection === "settings") loadActors(); }
      if (currentSection === "library") loadItems();
      if (currentSection === "gallery") loadGallery();
      if (currentSection === "playlog") { loadPlaylog(); connectPlaylogSSE(); }
      if (currentSection === "avscan") { loadAvscanStats(); loadAvscanHistory(); loadAvscanSettings(); }
      if (currentSection === "mttlite") { loadMttHealth(false); loadMttSettings(); loadMttLogs(); }
      if (currentSection === "emby") { loadEmbySettings(); loadEmbyItems(); }
      if ($("mttGwUrl") && $("mttGwUrl").value) updateMttUrls($("mttGwUrl").value);
      connectSSE();
    };
    $("tokenInput").addEventListener("keydown", (e) => {
      if (e.key === "Enter") $("saveTokenBtn").click();
    });
    $("refreshAuthBtn").onclick = () => { loadAuth(); loadHealth(); };

    // ==================== AVSCAN MODULE UI ====================
    let avSelectedFile = null;
    let avPreviewObjectUrl = "";

    function setAvTab(which) {
      ["Search", "History", "Settings"].forEach((k) => {
        $("tabAv" + k).classList.toggle("active", k === which);
        $("paneAv" + k).style.display = k === which ? "flex" : "none";
      });
      if (which === "History") loadAvscanHistory();
      if (which === "Settings") loadAvscanSettings();
    }
    $("tabAvSearch").onclick = () => setAvTab("Search");
    $("tabAvHistory").onclick = () => setAvTab("History");
    $("tabAvSettings").onclick = () => setAvTab("Settings");

    function setAvSelectedFile(file) {
      if (avPreviewObjectUrl) { URL.revokeObjectURL(avPreviewObjectUrl); avPreviewObjectUrl = ""; }
      avSelectedFile = file || null;
      if (!avSelectedFile) {
        $("avPreviewWrap").hidden = true;
        $("avFileInput").value = "";
        return;
      }
      avPreviewObjectUrl = URL.createObjectURL(avSelectedFile);
      $("avPreviewImg").src = avPreviewObjectUrl;
      $("avPreviewName").textContent = avSelectedFile.name || "clipboard-image.png";
      $("avPreviewMeta").textContent = (avSelectedFile.type || "image") + " · " + (avSelectedFile.size / 1024).toFixed(1) + " KB";
      $("avPreviewWrap").hidden = false;
    }

    $("avDropzone").onclick = () => $("avFileInput").click();
    $("avDropzone").addEventListener("keydown", (e) => {
      if (e.key === "Enter" || e.key === " ") { e.preventDefault(); $("avFileInput").click(); }
    });
    $("avFileInput").addEventListener("change", (e) => {
      if (e.target.files && e.target.files[0]) setAvSelectedFile(e.target.files[0]);
    });
    $("avDropzone").addEventListener("dragover", (e) => {
      e.preventDefault();
      $("avDropzone").classList.add("is-drag");
    });
    $("avDropzone").addEventListener("dragleave", () => $("avDropzone").classList.remove("is-drag"));
    $("avDropzone").addEventListener("drop", (e) => {
      e.preventDefault();
      $("avDropzone").classList.remove("is-drag");
      if (e.dataTransfer && e.dataTransfer.files && e.dataTransfer.files[0]) {
        setAvSelectedFile(e.dataTransfer.files[0]);
      }
    });
    $("avClearFileBtn").onclick = () => setAvSelectedFile(null);

    document.addEventListener("paste", (e) => {
      if (currentSection !== "avscan") return;
      const items = e.clipboardData && e.clipboardData.items;
      if (!items) return;
      for (let i = 0; i < items.length; i++) {
        if (items[i].type && items[i].type.startsWith("image/")) {
          const f = items[i].getAsFile();
          if (f) { setAvSelectedFile(f); toast("已粘贴剪贴板截图"); break; }
        }
      }
    });

    function fmtNum(n) {
      if (n === null || n === undefined) return "-";
      return Number(n).toLocaleString("zh-CN");
    }

    // ---- Shared Actor Highlighting, Work Status, Playlog, Hot Preview & Inline Push-and-Play ----
    const avFavActorsSet = new Set();
    const avBlkActorsSet = new Set();
    let avActorsLoaded = false;
    const avWorkStatusMap = new Map();     // CODE -> {inLibrary, isVr, playRecord, playlog}
    const avWorkPreviewCache = new Map();  // CODE -> preview response
    const avAutoPlayPending = new Map();   // CODE -> {notifiedSuspended: bool}
    const avLatestJobByCode = new Map();   // CODE -> job
    const avCardRefreshers = new Map();    // CODE -> Set<fn>
    let avHotListCache = [];
    let avHotCodeSet = new Set();
    let avHotDirty = false;
    let avHotPreviewGen = 0;
    let avSelectedHotCode = "";
    let avHistPage = 1;
    const AV_HIST_PAGE_SIZE = 30;

    function jobTimestamp(j) {
      if (!j) return 0;
      return Math.max(j.finishedAt || 0, j.startedAt || 0, j.suspendedAt || 0, j.createdAt || 0);
    }
    function jobMessage(j) {
      return String((j && (j.errorMessage || j.latestLine)) || "").trim();
    }
    function requestAvHotBarRender() {
      if (currentSection !== "avscan") {
        avHotDirty = true;
        return;
      }
      avHotDirty = false;
      renderAvHotBar();
    }

    function normActorKey(name) {
      return String(name || "").trim().toLowerCase();
    }
    function normCodeKey(code) {
      return String(code || "").trim().toUpperCase();
    }

    function parseNumOr(v, def) {
      const s = String(v === null || v === undefined ? "" : v).trim();
      if (s === "") return def;
      const n = Number(s);
      return Number.isFinite(n) ? n : def;
    }

    function mapSetBounded(m, k, v, maxLen) {
      if (m.has(k)) m.delete(k);
      m.set(k, v);
      while (m.size > maxLen) {
        const oldest = m.keys().next().value;
        m.delete(oldest);
      }
    }

    function runAndPruneAllRefreshers() {
      for (const [k, set] of [...avCardRefreshers.entries()]) {
        for (const fn of [...set]) {
          if (fn() === false) set.delete(fn);
        }
        if (set.size === 0) avCardRefreshers.delete(k);
      }
    }

    function syncAvActorSets(favs, blks) {
      avFavActorsSet.clear();
      avBlkActorsSet.clear();
      (favs || []).forEach((a) => {
        const k = normActorKey(typeof a === "string" ? a : a && a.name);
        if (k) avFavActorsSet.add(k);
      });
      (blks || []).forEach((a) => {
        const k = normActorKey(typeof a === "string" ? a : a && a.name);
        if (k) avBlkActorsSet.add(k);
      });
      avActorsLoaded = true;
      runAndPruneAllRefreshers();
    }

    async function ensureAvActorsLoaded() {
      if (avActorsLoaded) return;
      try {
        const res = await api("/api/actors");
        syncAvActorSets(res.favorites || [], res.blocked || []);
      } catch (_) {}
    }

    function buildActorChipsNode(actors) {
      if (!Array.isArray(actors) || !actors.length) return null;
      const wrap = document.createElement("div");
      wrap.className = "av-actor-list";
      actors.slice(0, 12).forEach((name) => {
        const clean = String(name || "").trim();
        if (!clean) return;
        const k = normActorKey(clean);
        const chip = document.createElement("span");
        if (avFavActorsSet.has(k)) {
          chip.className = "av-actor-chip av-actor-fav";
          chip.textContent = "★ " + clean;
          chip.title = "收藏演员";
        } else if (avBlkActorsSet.has(k)) {
          chip.className = "av-actor-chip av-actor-blk";
          chip.textContent = "⊘ " + clean;
          chip.title = "已屏蔽演员";
        } else {
          chip.className = "av-actor-chip";
          chip.textContent = clean;
        }
        wrap.append(chip);
      });
      return wrap.childNodes.length ? wrap : null;
    }

    function registerAvCardRefresher(code, fn) {
      const k = normCodeKey(code);
      if (!k) return;
      if (!avCardRefreshers.has(k)) avCardRefreshers.set(k, new Set());
      avCardRefreshers.get(k).add(fn);
    }

    function triggerAvCardRefresh(code, skipHotBar) {
      const k = normCodeKey(code);
      const set = avCardRefreshers.get(k);
      if (set) {
        for (const fn of [...set]) {
          if (fn() === false) set.delete(fn);
        }
        if (set.size === 0) avCardRefreshers.delete(k);
      }
      if (!skipHotBar && avHotCodeSet.has(k)) {
        requestAvHotBarRender();
      }
    }

    function launchPlayRecord(playRecord, code, isVr) {
      if (!playRecord) return;
      const url = (playRecord.isMultiPart && playRecord.m3uUrl) ? playRecord.m3uUrl : playRecord.shortUrl;
      if (!url) return;
      const mode = effectiveScheme(!!isVr);
      if (mode === "copy") {
        copyText(url, "已复制 " + code + " 播放短链");
        return;
      }
      const href = buildPlayerHref(url, !!isVr);
      const a = document.createElement("a");
      a.href = href;
      a.style.display = "none";
      document.body.append(a);
      a.click();
      a.remove();
    }

    function onAvWorkSnapshot(jobs) {
      avLatestJobByCode.clear();
      (jobs || []).forEach((j) => {
        const k = normCodeKey(j && j.code);
        if (!k) return;
        const prev = avLatestJobByCode.get(k);
        if (!prev || jobTimestamp(j) >= jobTimestamp(prev)) {
          avLatestJobByCode.set(k, j);
        }
      });
      runAndPruneAllRefreshers();
      if (avHotListCache.length) requestAvHotBarRender();
    }

    function onAvWorkJobDeleted(oldJob) {
      const k = normCodeKey(oldJob && oldJob.code);
      if (!k) return;
      let latest = null;
      for (const j of jobsMap.values()) {
        if (normCodeKey(j && j.code) === k) {
          if (!latest || jobTimestamp(j) >= jobTimestamp(latest)) latest = j;
        }
      }
      if (latest) {
        avLatestJobByCode.set(k, latest);
      } else {
        avLatestJobByCode.delete(k);
        avAutoPlayPending.delete(k);
      }
      triggerAvCardRefresh(k);
    }

    function onAvWorkJobEvent(job, eventName) {
      const k = normCodeKey(job && job.code);
      if (!k) return;
      avLatestJobByCode.set(k, job);
      if ((job.status === "done" || eventName === "play_ready") && job.playRecord) {
        const prev = avWorkStatusMap.get(k) || { code: k, playlog: { found: false } };
        avWorkStatusMap.set(k, {
          ...prev,
          inLibrary: true,
          playRecord: job.playRecord,
        });
        if (avAutoPlayPending.has(k)) {
          avAutoPlayPending.delete(k);
          toast(k + " 115 入库完成，正在打开播放器…");
          launchPlayRecord(job.playRecord, k, prev.isVr || VR_CODE_RE.test(k));
        }
      } else if (job.status === "suspended" && avAutoPlayPending.has(k)) {
        const pend = avAutoPlayPending.get(k);
        if (!pend.notifiedSuspended) {
          pend.notifiedSuspended = true;
          toast(k + " 离线较慢已转后台挂起，完成后将自动就绪");
        }
      } else if (job.status === "error" && avAutoPlayPending.has(k)) {
        avAutoPlayPending.delete(k);
        toast(k + " 入库失败：" + (jobMessage(job) || "请检查推送队列"));
      }
      triggerAvCardRefresh(k);
    }

    async function refreshAvWorkStatuses(codes) {
      const uniq = [...new Set((codes || []).map(normCodeKey).filter(Boolean))];
      if (!uniq.length) return;
      try {
        const res = await api("/api/work/status/batch", {
          method: "POST",
          body: JSON.stringify({ codes: uniq }),
        });
        const map = res && res.items ? res.items : {};
        Object.keys(map).forEach((k) => {
          mapSetBounded(avWorkStatusMap, normCodeKey(k), map[k], 200);
        });
        uniq.forEach((k) => triggerAvCardRefresh(k, true));
        if (uniq.some((k) => avHotCodeSet.has(k))) {
          requestAvHotBarRender();
        }
      } catch (_) {}
    }

    async function fetchAvWorkPreview(code) {
      const k = normCodeKey(code);
      if (!k) return null;
      if (avWorkPreviewCache.has(k)) return avWorkPreviewCache.get(k);
      const res = await api("/api/work/preview?code=" + encodeURIComponent(k));
      if (res && res.work && (res.work.title || res.work.titleZh || res.work.coverUrl || (res.work.actors && res.work.actors.length))) {
        mapSetBounded(avWorkPreviewCache, k, res, 200);
      }
      if (res && res.code) {
        mapSetBounded(avWorkStatusMap, normCodeKey(res.code), {
          code: normCodeKey(res.code),
          inLibrary: !!res.inLibrary,
          isVr: !!res.isVr,
          playRecord: res.playRecord || null,
          playlog: res.playlog || { found: false },
        }, 200);
      }
      return res;
    }

    function jobStatusLabel(st) {
      switch (st) {
        case "queued": return "排队中";
        case "running": return "115 离线归档中";
        case "suspended": return "慢速挂起（后台轮询中）";
        case "done": return "已入库就绪";
        case "error": return "入库失败";
        default: return st || "";
      }
    }

    function renderJobStatusStrip(jobBarEl, code) {
      const k = normCodeKey(code);
      const job = avLatestJobByCode.get(k);
      if (!job || (job.status === "done" && avWorkStatusMap.get(k)?.inLibrary && !avAutoPlayPending.has(k))) {
        jobBarEl.hidden = true;
        jobBarEl.textContent = "";
        return;
      }
      jobBarEl.hidden = false;
      jobBarEl.className = "av-job-bar" + (
        job.status === "done" ? " is-ok" :
        (job.status === "error" ? " is-err" :
        (job.status === "suspended" ? " is-warn" : ""))
      );
      jobBarEl.textContent = "";
      const left = document.createElement("span");
      const autoTag = avAutoPlayPending.has(k) ? " [完成后自动播放]" : "";
      const msg = jobMessage(job);
      left.textContent = "推送任务 #" + job.id + " · " + jobStatusLabel(job.status) + autoTag + (msg ? (" — " + msg) : "");
      const qBtn = document.createElement("button");
      qBtn.type = "button";
      qBtn.className = "btn btn-sm";
      qBtn.textContent = "查看队列";
      qBtn.onclick = () => switchSection("queue");
      jobBarEl.append(left, qBtn);
    }

    async function submitInlinePush(code, magnetLink, autoPlay, drawerEl) {
      const k = normCodeKey(code);
      const link = String(magnetLink || "").trim();
      if (!link) { toast("请选择或粘贴磁力链接"); return; }
      try {
        if (autoPlay) {
          avAutoPlayPending.set(k, { notifiedSuspended: false });
        } else {
          avAutoPlayPending.delete(k);
        }
        const res = await api("/api/push", {
          method: "POST",
          body: JSON.stringify({ code: k, magnet: link }),
        });
        if (res && res.job) {
          jobsMap.set(res.job.id, res.job);
          avLatestJobByCode.set(k, res.job);
          renderJobs();
        }
        if (drawerEl) drawerEl.hidden = true;
        toast(autoPlay ? (k + " 已提交 115 入库，完成后自动播放") : (k + " 已提交 115 入库队列"));
        triggerAvCardRefresh(k);
      } catch (e) {
        avAutoPlayPending.delete(k);
        const msg = e.message || String(e);
        if (msg.includes("115") && (msg.includes("登录") || msg.includes("428"))) {
          toast("115 尚未登录，请先前往「系统与账号」扫码登录");
        } else {
          toast("提交失败：" + msg);
        }
      }
    }

    function scoreMagnetItem(it) {
      const t = String(it.title || "").toUpperCase();
      let s = 0;
      if (/(?:[-_.\s\[]C(?:H|HS|N)?(?:\]|$|\.)|中字|字幕|SUB)/i.test(t)) s += 40;
      if (/(?:UC|破解|无码|UNCENSORED|LEAK)/i.test(t)) s += 20;
      if (it.isLtx) s += 15;
      if (/(?:4K|2160P|1080P|FHD|HD)/i.test(t)) s += 10;
      if (it.sizeBytes >= 1024 * 1024 * 1024 && it.sizeBytes <= 12 * 1024 * 1024 * 1024) s += 12;
      s += Math.min(it.sourceCount || 1, 5) * 4;
      return s;
    }

    async function toggleInlineMagnetDrawer(drawerEl, code, mode) {
      const k = normCodeKey(code);
      const abortDrawer = () => {
        if (drawerEl._magCtrl) {
          try { drawerEl._magCtrl.abort(); } catch (_) {}
          drawerEl._magCtrl = null;
        }
      };
      if (!drawerEl.hidden && drawerEl.dataset.mode === mode) {
        abortDrawer();
        drawerEl.hidden = true;
        return;
      }
      abortDrawer();
      const ctrl = new AbortController();
      drawerEl._magCtrl = ctrl;
      const seq = (drawerEl._magSeq = (drawerEl._magSeq || 0) + 1);
      drawerEl.hidden = false;
      drawerEl.dataset.mode = mode;
      drawerEl.textContent = "";

      const head = document.createElement("div");
      head.className = "row";
      head.style.justifyContent = "space-between";
      const hTitle = document.createElement("strong");
      hTitle.style.fontSize = "12.5px";
      hTitle.textContent = mode === "play"
        ? ("为 " + k + " 选择磁力：入库完成后自动播放")
        : ("为 " + k + " 选择磁力提交 115 入库");
      const closeBtn = document.createElement("button");
      closeBtn.type = "button";
      closeBtn.className = "btn btn-sm";
      closeBtn.textContent = "收起";
      closeBtn.onclick = () => { abortDrawer(); drawerEl.hidden = true; };
      head.append(hTitle, closeBtn);
      drawerEl.append(head);

      const listBox = document.createElement("div");
      listBox.style.display = "flex";
      listBox.style.flexDirection = "column";
      listBox.style.gap = "6px";
      const loading = document.createElement("div");
      loading.className = "sub";
      loading.textContent = "正在从多源磁力引擎搜索 " + k + "…";
      listBox.append(loading);
      drawerEl.append(listBox);

      // Manual fallback input
      const manualRow = document.createElement("div");
      manualRow.className = "row-nowrap";
      const manualInp = document.createElement("input");
      manualInp.className = "mono";
      manualInp.style.flex = "1";
      manualInp.placeholder = "也可手动粘贴 magnet:?xt= 或 ed2k:// 链接…";
      const manualPushBtn = document.createElement("button");
      manualPushBtn.type = "button";
      manualPushBtn.className = mode === "play" ? "btn btn-sm" : "btn btn-sm btn-primary";
      manualPushBtn.textContent = "115 入库";
      manualPushBtn.onclick = () => submitInlinePush(k, manualInp.value, false, drawerEl);
      const manualPlayBtn = document.createElement("button");
      manualPlayBtn.type = "button";
      manualPlayBtn.className = mode === "play" ? "btn btn-sm btn-primary" : "btn btn-sm";
      manualPlayBtn.textContent = "入库并播放";
      manualPlayBtn.onclick = () => submitInlinePush(k, manualInp.value, true, drawerEl);
      manualRow.append(manualInp, manualPushBtn, manualPlayBtn);
      drawerEl.append(manualRow);

      try {
        const res = await api("/api/magnets?code=" + encodeURIComponent(k), { signal: ctrl.signal });
        if (drawerEl._magSeq !== seq || drawerEl.hidden || !document.body.contains(drawerEl)) return;
        const items = Array.isArray(res.items) ? [...res.items] : [];
        items.sort((a, b) => scoreMagnetItem(b) - scoreMagnetItem(a));
        listBox.textContent = "";
        if (!items.length) {
          const emp = document.createElement("div");
          emp.className = "sub";
          emp.textContent = "未搜到公开磁力，可直接在下方手动粘贴磁力链接提交入库。";
          listBox.append(emp);
          return;
        }
        items.slice(0, 8).forEach((it, idx) => {
          const row = document.createElement("div");
          row.className = "av-mag-row";

          const info = document.createElement("div");
          info.className = "av-mag-title";
          const titleDiv = document.createElement("div");
          titleDiv.textContent = (idx === 0 ? "★ " : "") + (it.title || it.hash || k);
          const tags = document.createElement("div");
          tags.className = "av-mag-tags mono";
          const addTag = (txt, hi) => {
            if (!txt) return;
            const sp = document.createElement("span");
            sp.className = "av-tag-mini" + (hi ? " is-hi" : "");
            sp.textContent = txt;
            tags.append(sp);
          };
          if (/(?:[-_.\s\[]C(?:H|HS|N)?(?:\]|$|\.)|中字|字幕)/i.test(it.title || "")) addTag("中字", true);
          if (/(?:UC|破解|无码|LEAK)/i.test(it.title || "")) addTag("破解/无码", true);
          if (it.isLtx) addTag("LTX", true);
          if (it.size) addTag(it.size, false);
          if (it.date) addTag(it.date, false);
          if (Array.isArray(it.sourceKeys) && it.sourceKeys.length) addTag(it.sourceKeys.join("+"), false);
          info.append(titleDiv, tags);

          const acts = document.createElement("div");
          acts.className = "row";
          const bPush = document.createElement("button");
          bPush.type = "button";
          bPush.className = (mode === "push" && idx === 0) ? "btn btn-sm btn-primary" : "btn btn-sm";
          bPush.textContent = "115 入库";
          bPush.onclick = () => submitInlinePush(k, it.maglink, false, drawerEl);

          const bPlay = document.createElement("button");
          bPlay.type = "button";
          bPlay.className = (mode === "play" && idx === 0) ? "btn btn-sm btn-primary" : "btn btn-sm btn-subtle";
          bPlay.textContent = "入库并播放";
          bPlay.onclick = () => submitInlinePush(k, it.maglink, true, drawerEl);

          acts.append(bPush, bPlay);
          row.append(info, acts);
          listBox.append(row);
        });
      } catch (e) {
        if ((e && e.name === "AbortError") || drawerEl._magSeq !== seq || drawerEl.hidden || !document.body.contains(drawerEl)) return;
        listBox.textContent = "";
        const errEl = document.createElement("div");
        errEl.className = "sub";
        errEl.style.color = "var(--danger-fg)";
        errEl.textContent = "磁力聚合查询失败：" + e.message + "（可手动粘贴磁力提交）";
        listBox.append(errEl);
      } finally {
        if (drawerEl._magCtrl === ctrl) drawerEl._magCtrl = null;
      }
    }

    function renderWorkStatusPills(pillHost, code, initialInLib, initialCount) {
      pillHost.textContent = "";
      const k = normCodeKey(code);
      const st = avWorkStatusMap.get(k);
      const inLib = st ? !!st.inLibrary : !!initialInLib;
      const cnt = st && st.playRecord ? st.playRecord.count : (initialCount || 1);

      const libPill = document.createElement("span");
      if (inLib) setPill(libPill, "ok", "已在 115 库" + (cnt > 1 ? (" (" + cnt + "P)") : ""));
      else setPill(libPill, "", "未入 115 库");
      pillHost.append(libPill);

      if (st && st.playlog && st.playlog.found) {
        const plPill = document.createElement("span");
        if (st.playlog.status === "completed") {
          setPill(plPill, "ok", "✓ 已看完");
        } else {
          const pct = Math.round(Number(st.playlog.progressPct || 0));
          setPill(plPill, "warn", "看到 " + pct + "%");
        }
        pillHost.append(plPill);
      }
    }

    function renderWorkActionButtons(btnHost, drawerEl, code, getTitleFn) {
      btnHost.textContent = "";
      const k = normCodeKey(code);
      const st = avWorkStatusMap.get(k);
      const inLib = !!(st && st.inLibrary && st.playRecord);

      // 1. Trailer play button (always available, dual-engine DMM + MTT fallback)
      const trBtn = document.createElement("button");
      trBtn.type = "button";
      trBtn.className = "btn btn-sm";
      trBtn.textContent = "▶ 预告片";
      trBtn.onclick = () => playGalleryTrailer(k, typeof getTitleFn === "function" ? getTitleFn() : "");
      btnHost.append(trBtn);

      if (inLib) {
        // 2a. Already in 115: direct Play button + optional magnet re-download button
        const pr = st.playRecord;
        const playUrl = (pr.isMultiPart && pr.m3uUrl) ? pr.m3uUrl : pr.shortUrl;
        const playCtrl = makePlayControl(playUrl, k, !!(st.isVr || VR_CODE_RE.test(k)));
        playCtrl.className = "btn btn-sm btn-primary";
        if (playCtrl.tagName === "A") {
          const mode = effectiveScheme(!!(st.isVr || VR_CODE_RE.test(k)));
          playCtrl.textContent = "▶ " + (PLAYER_LABELS[mode] || mode) + " 播放" + (pr.isMultiPart ? " (多P)" : "");
        } else {
          playCtrl.textContent = "▶ 复制播放短链";
        }
        btnHost.append(playCtrl);

        const magBtn = document.createElement("button");
        magBtn.type = "button";
        magBtn.className = "btn btn-sm btn-subtle";
        magBtn.textContent = "磁力/洗版";
        magBtn.onclick = () => toggleInlineMagnetDrawer(drawerEl, k, "push");
        btnHost.append(magBtn);
      } else {
        // 2b. Not in 115: 115 Push button + Play (auto-push if missing) button
        const pushBtn = document.createElement("button");
        pushBtn.type = "button";
        pushBtn.className = "btn btn-sm";
        pushBtn.textContent = "↓ 115 入库";
        pushBtn.onclick = () => toggleInlineMagnetDrawer(drawerEl, k, "push");
        btnHost.append(pushBtn);

        const autoPlayBtn = document.createElement("button");
        autoPlayBtn.type = "button";
        autoPlayBtn.className = "btn btn-sm btn-primary";
        autoPlayBtn.textContent = "▶ 播放 (自动入库)";
        autoPlayBtn.onclick = () => toggleInlineMagnetDrawer(drawerEl, k, "play");
        btnHost.append(autoPlayBtn);
      }

      // 3. Copy code
      const copyBtn = document.createElement("button");
      copyBtn.type = "button";
      copyBtn.className = "btn btn-sm btn-subtle";
      copyBtn.textContent = "复制番号";
      copyBtn.onclick = () => copyText(k, "已复制 " + k);
      btnHost.append(copyBtn);
    }

    function renderAvHotBar() {
      const bar = $("avHotBar");
      if (!bar) return;
      if (!avHotListCache.length) return;
      bar.textContent = "";
      avHotListCache.forEach((h) => {
        const k = normCodeKey(h.code);
        const st = avWorkStatusMap.get(k);
        const wrap = document.createElement("div");
        wrap.className = "av-hot-item" + (avSelectedHotCode === k ? " is-selected" : "");

        const playBtn = document.createElement("button");
        playBtn.type = "button";
        playBtn.className = "av-hot-play";
        playBtn.title = "播放 " + k + " 预告片";
        playBtn.setAttribute("aria-label", "播放 " + k + " 预告片");
        playBtn.textContent = "▶";
        playBtn.onclick = (e) => {
          e.stopPropagation();
          playGalleryTrailer(k, "");
        };

        const mainBtn = document.createElement("button");
        mainBtn.type = "button";
        mainBtn.className = "av-hot-main mono";
        mainBtn.title = "点击查看作品详情、演员与 115 状态";
        mainBtn.append(document.createTextNode(k + " (" + h.count + ")"));
        if (st && st.inLibrary) {
          const dot = document.createElement("span");
          dot.className = "av-hot-dot";
          dot.title = "已在 115 库";
          mainBtn.append(dot);
        }
        if (st && st.playlog && st.playlog.found && st.playlog.status === "completed") {
          const chk = document.createElement("span");
          chk.className = "av-hot-watched";
          chk.title = "已看完";
          chk.textContent = "✓";
          mainBtn.append(chk);
        }
        mainBtn.onclick = () => openHotWorkPreview(k);

        wrap.append(playBtn, mainBtn);
        bar.append(wrap);
      });
    }

    async function openHotWorkPreview(code) {
      const k = normCodeKey(code);
      const box = $("avHotPreview");
      const gen = ++avHotPreviewGen;
      if (avSelectedHotCode === k && !box.hidden) {
        avSelectedHotCode = "";
        box.hidden = true;
        renderAvHotBar();
        return;
      }
      avSelectedHotCode = k;
      renderAvHotBar();
      box.hidden = false;
      box.textContent = "";
      const loading = document.createElement("div");
      loading.className = "sub";
      loading.textContent = "正在加载 " + k + " 作品信息与 115 状态…";
      box.append(loading);

      await ensureAvActorsLoaded();
      if (gen !== avHotPreviewGen || avSelectedHotCode !== k) return;
      let prev = null;
      try {
        prev = await fetchAvWorkPreview(k);
      } catch (e) {
        if (gen !== avHotPreviewGen || avSelectedHotCode !== k) return;
        box.textContent = "";
        const errEl = document.createElement("div");
        errEl.className = "sub";
        errEl.style.color = "var(--danger-fg)";
        errEl.textContent = "加载 " + k + " 详情失败：" + e.message;
        box.append(errEl);
        return;
      }
      if (gen !== avHotPreviewGen || avSelectedHotCode !== k) return;

      const w = (prev && prev.work) || {};
      box.textContent = "";

      const body = document.createElement("div");
      body.className = "av-hot-preview-body";

      if (w.coverUrl) {
        const img = document.createElement("img");
        img.className = "av-hot-cover";
        img.referrerPolicy = "no-referrer";
        img.alt = k;
        img.src = w.coverUrl;
        img.onerror = () => { img.style.display = "none"; };
        body.append(img);
      }

      const col = document.createElement("div");
      col.style.flex = "1";
      col.style.minWidth = "260px";
      col.style.display = "flex";
      col.style.flexDirection = "column";
      col.style.gap = "8px";

      const head = document.createElement("div");
      head.className = "row";
      head.style.justifyContent = "space-between";
      head.style.flexWrap = "wrap";

      const left = document.createElement("div");
      left.className = "row";
      left.style.flexWrap = "wrap";
      const codeStrong = document.createElement("strong");
      codeStrong.className = "mono";
      codeStrong.style.fontSize = "15px";
      codeStrong.textContent = k;
      const pillsHost = document.createElement("div");
      pillsHost.className = "row";
      left.append(codeStrong, pillsHost);
      if (w.releaseDate) {
        const dt = document.createElement("span");
        dt.className = "sub mono";
        dt.textContent = w.releaseDate;
        left.append(dt);
      }
      if (w.maker) {
        const mk = document.createElement("span");
        mk.className = "sub";
        mk.textContent = w.maker;
        left.append(mk);
      }

      const closeBtn = document.createElement("button");
      closeBtn.type = "button";
      closeBtn.className = "btn btn-sm";
      closeBtn.textContent = "关闭";
      closeBtn.onclick = () => { avHotPreviewGen++; avSelectedHotCode = ""; box.hidden = true; renderAvHotBar(); };
      head.append(left, closeBtn);
      col.append(head);

      const titleTxt = w.titleZh || w.title || "";
      if (titleTxt) {
        const tEl = document.createElement("div");
        tEl.style.fontSize = "13px";
        tEl.style.color = "var(--fg-strong)";
        tEl.textContent = titleTxt;
        col.append(tEl);
      } else {
        const tEl = document.createElement("div");
        tEl.className = "sub";
        tEl.textContent = "暂未获取到标题元数据，仍可直接播放预告片或搜磁力入库";
        col.append(tEl);
      }

      const actorHost = document.createElement("div");
      col.append(actorHost);

      const actBtns = document.createElement("div");
      actBtns.className = "row";
      actBtns.style.flexWrap = "wrap";
      col.append(actBtns);

      body.append(col);
      box.append(body);

      const jobBar = document.createElement("div");
      jobBar.hidden = true;
      box.append(jobBar);

      const drawer = document.createElement("div");
      drawer.className = "av-mag-drawer";
      drawer.hidden = true;
      box.append(drawer);

      const paintDynamic = () => {
        if (!document.body.contains(body) || avSelectedHotCode !== k) return false;
        renderWorkStatusPills(pillsHost, k, prev && prev.inLibrary, 1);
        actorHost.textContent = "";
        const chips = buildActorChipsNode(w.actors);
        if (chips) actorHost.append(chips);
        renderWorkActionButtons(actBtns, drawer, k, () => titleTxt);
        renderJobStatusStrip(jobBar, k);
      };
      paintDynamic();
      registerAvCardRefresher(k, paintDynamic);
      renderAvHotBar();
    }

    async function loadAvscanStats() {
      try {
        ensureAvActorsLoaded();
        const d = await api("/api/avscan/stats?limit=12");
        $("avStatDaily").textContent = d.daily ? fmtNum(d.daily.count) : "-";
        $("avStatDailyDate").textContent = d.daily && d.daily.date ? ("统计日期 " + d.daily.date) : "avscan.cc 公开统计";
        $("avStatTitles").textContent = d.indexed ? fmtNum(d.indexed.title_count) : "-";
        $("avStatFrames").textContent = d.indexed ? fmtNum(d.indexed.frame_count) : "-";
        const bar = $("avHotBar");
        bar.textContent = "";
        const hot = Array.isArray(d.hot) ? d.hot : [];
        avHotListCache = hot;
        avHotCodeSet = new Set(hot.map((h) => normCodeKey(h.code)).filter(Boolean));
        if (!hot.length) {
          const s = document.createElement("span");
          s.className = "sub";
          s.textContent = "暂无热搜数据";
          bar.append(s);
          return;
        }
        requestAvHotBarRender();
        refreshAvWorkStatuses(hot.map((h) => h.code));
      } catch (e) {
        $("avHotBar").textContent = "获取 avscan.cc 统计失败：" + e.message;
      }
    }
    $("avRefreshStatsBtn").onclick = () => loadAvscanStats();

    function renderAvscanResults(data) {
      ensureAvActorsLoaded();
      $("avResultWrap").hidden = false;
      const metaParts = [];
      if (data.elapsedMs !== undefined) metaParts.push(data.elapsedMs + "ms");
      if (data.originalBytes) metaParts.push((data.originalBytes / 1024).toFixed(1) + "KB -> " + ((data.uploadedBytes || data.originalBytes) / 1024).toFixed(1) + "KB");
      if (data.cached) metaParts.push("缓存命中");
      if (data.imageSha256) metaParts.push("SHA256:" + String(data.imageSha256).slice(0, 10));
      $("avResultMeta").textContent = metaParts.join(" · ");

      const list = $("avResultsList");
      list.textContent = "";
      runAndPruneAllRefreshers();
      const results = Array.isArray(data.results) ? data.results : [];
      if (!results.length) {
        const empty = document.createElement("div");
        empty.className = "sub";
        empty.style.padding = "12px 0";
        empty.textContent = "未匹配到候选番号（可尝试裁剪掉水印/字幕后重试）";
        list.append(empty);
        return;
      }

      const codesToRefresh = [];
      results.forEach((w, idx) => {
        const code = normCodeKey(w.normalizedCode || w.videoCode || "");
        if (code) codesToRefresh.push(code);

        const card = document.createElement("div");
        card.className = "av-result-card";

        const head = document.createElement("div");
        head.className = "row";
        head.style.justifyContent = "space-between";
        head.style.flexWrap = "wrap";

        const left = document.createElement("div");
        left.className = "row";
        left.style.flexWrap = "wrap";
        const codeEl = document.createElement("strong");
        codeEl.className = "mono";
        codeEl.style.fontSize = "16px";
        codeEl.textContent = w.videoCode || code || "-";

        const simPill = document.createElement("span");
        const tierCls = w.tier === "high" ? "ok" : (w.tier === "medium" ? "warn" : "err");
        setPill(simPill, tierCls, Number(w.bestSimilarity || 0).toFixed(2) + "% (" + (w.tier || "low") + ")");

        const statusPillsHost = document.createElement("div");
        statusPillsHost.className = "row";
        left.append(codeEl, simPill, statusPillsHost);

        const right = document.createElement("div");
        right.className = "row";
        right.style.flexWrap = "wrap";
        head.append(left, right);
        card.append(head);

        const workMetaBox = document.createElement("div");
        workMetaBox.style.display = "flex";
        workMetaBox.style.flexDirection = "column";
        workMetaBox.style.gap = "6px";
        card.append(workMetaBox);

        let curWork = w.work || null;
        const paintMeta = () => {
          workMetaBox.textContent = "";
          if (!curWork) return;
          const t = curWork.titleZh || curWork.title || "";
          if (t || curWork.releaseDate) {
            const tEl = document.createElement("div");
            tEl.className = "sub";
            tEl.textContent = (t || "") + (curWork.releaseDate ? (" · " + curWork.releaseDate) : "");
            workMetaBox.append(tEl);
          }
          const chips = buildActorChipsNode(curWork.actors);
          if (chips) workMetaBox.append(chips);
        };
        paintMeta();

        const jobBar = document.createElement("div");
        jobBar.hidden = true;
        card.append(jobBar);

        const drawer = document.createElement("div");
        drawer.className = "av-mag-drawer";
        drawer.hidden = true;
        card.append(drawer);

        const frames = Array.isArray(w.frames) ? w.frames : [];
        if (frames.length) {
          const grid = document.createElement("div");
          grid.className = "av-frame-grid";
          frames.forEach((f) => {
            const item = document.createElement("div");
            item.className = "av-frame-item";
            const img = document.createElement("img");
            img.loading = "lazy";
            img.referrerPolicy = "no-referrer";
            img.alt = f.imageName || "";
            img.src = f.proxyThumbUrl || f.thumbUrl || "";
            const meta = document.createElement("div");
            meta.className = "av-frame-meta mono";
            const tsSpan = document.createElement("span");
            tsSpan.textContent = f.isCover ? "封面" : (f.timestamp || "--:--:--");
            const simSpan = document.createElement("span");
            simSpan.textContent = Number(f.similarity || 0).toFixed(2) + "%";
            meta.append(tsSpan, simSpan);
            item.append(img, meta);
            grid.append(item);
          });
          card.append(grid);
        }

        const paintDynamic = () => {
          if (!document.body.contains(card)) return false;
          renderWorkStatusPills(statusPillsHost, code, w.inLibrary, w.libraryItems ? w.libraryItems.length : 1);
          renderWorkActionButtons(right, drawer, code, () => (curWork && (curWork.titleZh || curWork.title)) || "");
          renderJobStatusStrip(jobBar, code);
          paintMeta();
        };
        paintDynamic();
        registerAvCardRefresher(code, paintDynamic);

        // Asynchronously enrich top 3 results lacking work metadata (actors + title for fav/blk highlight)
        if (idx < 3 && code && (!curWork || !curWork.actors || !curWork.actors.length)) {
          fetchAvWorkPreview(code).then((prev) => {
            if (prev && prev.work && (prev.work.title || prev.work.titleZh || (prev.work.actors && prev.work.actors.length))) {
              curWork = prev.work;
              paintDynamic();
            }
          }).catch(() => {});
        }

        list.append(card);
      });

      // Refresh live 115 ownership + playlog progress in one batch (works for both fresh scans & old history views!)
      refreshAvWorkStatuses(codesToRefresh);
    }

    $("avRunSearchBtn").onclick = async () => {
      const btn = $("avRunSearchBtn");
      const imgUrl = $("avImageUrlInput").value.trim();
      if (!avSelectedFile && !imgUrl) {
        toast("请先选择截图或输入图片 URL");
        return;
      }
      btn.disabled = true;
      btn.textContent = "识别中…";
      try {
        let res;
        if (avSelectedFile) {
          const fd = new FormData();
          fd.append("file", avSelectedFile, avSelectedFile.name || "screenshot.png");
          fd.append("compress", $("avOptCompress").checked ? "1" : "0");
          if ($("avOptForce").checked) fd.append("force", "1");
          res = await api("/api/avscan/search", { method: "POST", body: fd });
        } else {
          res = await api("/api/avscan/search", {
            method: "POST",
            body: JSON.stringify({
              imageUrl: imgUrl,
              compress: $("avOptCompress").checked,
              force: $("avOptForce").checked,
            }),
          });
        }
        renderAvscanResults(res);
        loadAvscanHistory(1);
        toast("识图完成，命中 " + (res.results ? res.results.length : 0) + " 部候选");
      } catch (e) {
        toast("识图失败：" + e.message);
      } finally {
        btn.disabled = false;
        btn.textContent = "开始以图搜番";
      }
    };

    let avHistAbortCtrl = null;
    let avHistReqSeq = 0;
    async function loadAvscanHistory(targetPage) {
      if (typeof targetPage === "number" && targetPage >= 1) {
        avHistPage = Math.floor(targetPage);
      }
      if (avHistAbortCtrl) avHistAbortCtrl.abort();
      avHistAbortCtrl = new AbortController();
      const mySeq = ++avHistReqSeq;
      try {
        const q = encodeURIComponent($("avHistQuery").value.trim());
        const d = await api("/api/avscan/history?page=" + avHistPage + "&pageSize=" + AV_HIST_PAGE_SIZE + "&q=" + q, { signal: avHistAbortCtrl.signal });
        if (mySeq !== avHistReqSeq) return;
        const total = d.total || 0;
        const totalPages = Math.max(1, Math.ceil(total / AV_HIST_PAGE_SIZE));
        const items = Array.isArray(d.items) ? d.items : [];
        if (!items.length && avHistPage > 1 && total > 0) {
          return loadAvscanHistory(Math.min(avHistPage - 1, totalPages));
        }
        $("avStatHistory").textContent = String(total);
        const badge = $("navAvscanBadge");
        badge.textContent = String(total);
        badge.hidden = total <= 0;

        const pager = $("avHistPager");
        if (pager) {
          pager.hidden = total <= AV_HIST_PAGE_SIZE;
          $("avHistPageInfo").textContent = "第 " + avHistPage + " / " + totalPages + " 页 · 共 " + total + " 条";
          $("avHistPrevBtn").disabled = avHistPage <= 1;
          $("avHistNextBtn").disabled = avHistPage >= totalPages;
        }

        const tbody = $("avHistTbody");
        tbody.textContent = "";
        if (!items.length) {
          const tr = document.createElement("tr");
          const td = document.createElement("td");
          td.colSpan = 6;
          td.className = "sub";
          td.style.textAlign = "center";
          td.style.padding = "18px";
          td.textContent = "暂无识图历史";
          tr.append(td);
          tbody.append(tr);
          return;
        }
        items.forEach((it) => {
          const tr = document.createElement("tr");
          const tStr = it.createdAt ? new Date(it.createdAt > 1e12 ? it.createdAt : it.createdAt * 1000).toLocaleString("zh-CN") : "-";
          [tStr, it.filename || "-", it.topCode || "-", Number(it.bestSimilarity || 0).toFixed(2) + "%", String(it.resultCount || 0)].forEach((txt, idx) => {
            const td = document.createElement("td");
            if (idx === 0 || idx === 2 || idx === 3) td.className = "mono";
            td.textContent = txt;
            tr.append(td);
          });
          const tdAct = document.createElement("td");
          tdAct.className = "row";
          const viewBtn = document.createElement("button");
          viewBtn.type = "button";
          viewBtn.className = "btn btn-sm";
          viewBtn.textContent = "查看";
          viewBtn.onclick = () => {
            setAvTab("Search");
            renderAvscanResults({ results: it.results || [], imageSha256: it.imageSha256, filename: it.filename });
          };
          const delBtn = document.createElement("button");
          delBtn.type = "button";
          delBtn.className = "btn btn-sm btn-danger";
          delBtn.textContent = "删除";
          delBtn.onclick = async () => {
            if (delBtn.disabled) return;
            delBtn.disabled = true;
            try {
              await api("/api/avscan/history?id=" + it.id, { method: "DELETE" });
              toast("已删除记录");
              loadAvscanHistory();
            } catch (e) { toast("删除失败：" + e.message); delBtn.disabled = false; }
          };
          tdAct.append(viewBtn, delBtn);
          tr.append(tdAct);
          tbody.append(tr);
        });
      } catch (e) {
        // Silently ignore 401 before token entered
      }
    }
    $("avHistRefreshBtn").onclick = () => loadAvscanHistory();
    $("avHistQuery").addEventListener("keydown", (e) => { if (e.key === "Enter") loadAvscanHistory(1); });
    $("avHistPrevBtn").onclick = () => { if (avHistPage > 1) loadAvscanHistory(avHistPage - 1); };
    $("avHistNextBtn").onclick = () => loadAvscanHistory(avHistPage + 1);
    $("avHistClearBtn").onclick = async () => {
      if (!confirm("确认清空全部识图历史？")) return;
      try {
        await api("/api/avscan/history", { method: "DELETE" });
        toast("已清空识图历史");
        loadAvscanHistory(1);
      } catch (e) { toast("清空失败：" + e.message); }
    };

    async function loadAvscanSettings() {
      try {
        const d = await api("/api/avscan/settings");
        const s = d.settings || {};
        $("avCfgBaseUrl").value = s.baseUrl || "https://avscan.cc";
        $("avCfgProxyUrl").value = s.proxyUrlMasked || "";
        $("avCfgClearProxy").checked = false;
        $("avCfgTimeout").value = s.timeoutSec || 30;
        $("avCfgMaxSide").value = s.maxSide || 1024;
        $("avCfgQuality").value = s.jpegQuality || 85;
        $("avCfgHistoryLimit").value = s.historyLimit !== undefined ? s.historyLimit : 200;
        $("avCfgCompress").checked = s.compress !== false;
        $("avOptCompress").checked = s.compress !== false;
      } catch (_) {}
    }

    $("avSaveCfgBtn").onclick = async () => {
      try {
        const patch = {
          baseUrl: $("avCfgBaseUrl").value.trim(),
          clearProxyUrl: $("avCfgClearProxy").checked,
          timeoutSec: parseNumOr($("avCfgTimeout").value, 30),
          maxSide: parseNumOr($("avCfgMaxSide").value, 1024),
          jpegQuality: parseNumOr($("avCfgQuality").value, 85),
          historyLimit: parseNumOr($("avCfgHistoryLimit").value, 200),
          compress: $("avCfgCompress").checked,
        };
        if (!$("avCfgClearProxy").checked) {
          patch.proxyUrl = $("avCfgProxyUrl").value.trim();
        }
        await api("/api/avscan/settings", { method: "PUT", body: JSON.stringify(patch) });
        toast("AVScan 设置已保存");
        loadAvscanSettings();
      } catch (e) { toast("保存失败：" + e.message); }
    };

    $("avTestConnBtn").onclick = async () => {
      const out = $("avTestOut");
      out.hidden = false;
      out.textContent = "正在探测 avscan.cc 连通性…";
      try {
        const body = {};
        const p = $("avCfgProxyUrl").value.trim();
        if (p && !$("avCfgClearProxy").checked) body.proxyUrl = p;
        const r = await api("/api/avscan/test", { method: "POST", body: JSON.stringify(body) });
        out.textContent = "连通成功 · 延迟 " + (r.elapsedMs ?? r.latencyMs ?? 0) + "ms · 已收录 " + fmtNum(r.indexed && r.indexed.title_count) + " 部 / " + fmtNum(r.indexed && r.indexed.frame_count) + " 帧";
      } catch (e) {
        out.textContent = "连通失败：" + e.message;
      }
    };

    $("avClearCacheBtn").onclick = async () => {
      try {
        await api("/api/avscan/cache", { method: "DELETE" });
        toast("已清空 AVScan 缓存并重置 429 冷却");
      } catch (e) { toast("清理失败：" + e.message); }
    };

    // ==================== MTT-LITE MODULE UI ====================
    function setMttTab(which) {
      ["Overview", "Tools", "Settings", "Logs"].forEach((k) => {
        $("tabMtt" + k).classList.toggle("active", k === which);
        $("paneMtt" + k).style.display = k === which ? "flex" : "none";
      });
      if (which === "Overview") loadMttHealth(false);
      if (which === "Settings") loadMttSettings();
      if (which === "Logs") loadMttLogs();
    }
    $("tabMttOverview").onclick = () => setMttTab("Overview");
    $("tabMttTools").onclick = () => setMttTab("Tools");
    $("tabMttSettings").onclick = () => setMttTab("Settings");
    $("tabMttLogs").onclick = () => setMttTab("Logs");

    function isLoopbackOrWildcardUrl(raw) {
      try {
        const u = new URL(raw);
        const h = (u.hostname || "").toLowerCase();
        return h === "127.0.0.1" || h === "localhost" || h === "0.0.0.0" || h === "::1" || h === "::";
      } catch (_) {
        return false;
      }
    }

    function updateMttUrls(publicBaseUrl) {
      const cleaned = (publicBaseUrl && publicBaseUrl.trim()) ? publicBaseUrl.replace(/\/+$/, "") : "";
      const browserIsRemote = !isLoopbackOrWildcardUrl(location.origin);
      const gwBase = (cleaned && !(browserIsRemote && isLoopbackOrWildcardUrl(cleaned)))
        ? cleaned
        : (location.origin + "/mtt");
      $("mttGwUrl").value = gwBase;
      const whKey = token ? ("?api_key=" + encodeURIComponent(token)) : "";
      $("mttWhUrl").value = gwBase + "/api/v1/webhooks/mediaserver" + whKey;
    }
    $("mttCopyGwBtn").onclick = () => copyText($("mttGwUrl").value, "已复制 MetaTube 网关地址");
    $("mttCopyWhBtn").onclick = () => copyText($("mttWhUrl").value, "已复制 Emby Webhook 地址");

    async function loadMttHealth(force) {
      try {
        const d = await api("/api/mtt/health" + (force ? "?refresh=1" : ""));
        $("mttStatMT").textContent = d.metatube_ok ? "在线" : "离线";
        $("mttStatMT").style.color = d.metatube_ok ? "var(--success-fg)" : "var(--danger-fg)";
        const navB = $("navMttBadge");
        navB.textContent = d.metatube_ok ? "OK" : "OFF";
        navB.hidden = false;

        if (d.metatube_ok && d.metatube_info && typeof d.metatube_info === "object") {
          const rawMP = d.providers && d.providers.movie_providers;
          const mpList = Array.isArray(rawMP) ? rawMP : (rawMP && typeof rawMP === "object" ? Object.keys(rawMP).sort() : []);
          $("mttStatMTSub").textContent = (d.metatube_info.version || "metatube") + " · " + mpList.length + " 电影源";
          $("mttProvidersLine").textContent = mpList.length
            ? ("可用电影源 (" + mpList.length + ")：" + mpList.join(", "))
            : "";
        } else {
          $("mttStatMTSub").textContent = typeof d.metatube_info === "string" ? d.metatube_info : "未连接";
          $("mttProvidersLine").textContent = "";
        }

        $("mttStatMS").textContent = d.mediaserver_ok ? "在线" : (d.mediaserver_type === "none" ? "未启用" : "未连接");
        if (d.mediaserver && d.mediaserver.connected) {
          $("mttStatMSSub").textContent = (d.mediaserver.server_name || d.mediaserver_type) + " · 电影 " + (d.mediaserver.total_movies || 0) + " / 剧照 " + (d.mediaserver.with_stills_count || 0) + " / 预告 " + (d.mediaserver.with_trailer_count || 0);
        } else {
          $("mttStatMSSub").textContent = typeof d.mediaserver_info === "string" ? d.mediaserver_info : "未配置";
        }
        $("mttStatTrans").textContent = fmtNum(d.translation_cache || 0);
        $("mttStatEvents").textContent = (d.gateway_events_24h || 0) + " / " + (d.mediaserver_events_24h || 0);
        updateMttUrls(d.public_base_url);

        const tbody = $("mttCacheTbody");
        tbody.textContent = "";
        const domains = Array.isArray(d.cache_domains) ? d.cache_domains : [];
        if (!domains.length) {
          const tr = document.createElement("tr");
          const td = document.createElement("td");
          td.colSpan = 4;
          td.className = "sub";
          td.style.textAlign = "center";
          td.textContent = "暂无缓存域数据";
          tr.append(td);
          tbody.append(tr);
        } else {
          domains.forEach((cd) => {
            const tr = document.createElement("tr");
            const td1 = document.createElement("td"); td1.className = "mono"; td1.textContent = cd.domain;
            const td2 = document.createElement("td"); td2.className = "mono"; td2.textContent = fmtNum(cd.entries || 0);
            const td3 = document.createElement("td"); td3.className = "mono"; td3.textContent = cd.bytes ? ((cd.bytes / 1024).toFixed(1) + " KB") : "-";
            const td4 = document.createElement("td");
            const btn = document.createElement("button");
            btn.type = "button";
            btn.className = "btn btn-sm";
            btn.textContent = "清空";
            btn.onclick = async () => {
              try {
                await api("/api/mtt/cache/domains/" + encodeURIComponent(cd.domain), { method: "DELETE" });
                toast("已清空 " + cd.domain + " 缓存");
                loadMttHealth(false);
              } catch (e) { toast("清空失败：" + e.message); }
            };
            td4.append(btn);
            tr.append(td1, td2, td3, td4);
            tbody.append(tr);
          });
        }
      } catch (_) {}
    }
    $("mttRefreshHealthBtn").onclick = () => { loadMttHealth(true); toast("正在刷新状态…"); };
    $("mttBackupBtn").onclick = async () => {
      try {
        const r = await api("/api/mtt/db/backup", { method: "POST" });
        toast("备份成功：" + r.path + " (" + ((r.size_bytes || 0) / 1024).toFixed(1) + " KB)");
      } catch (e) { toast("备份失败：" + e.message); }
    };
    $("mttClearAllCacheBtn").onclick = async () => {
      try {
        await api("/api/mtt/cache/domains/all", { method: "DELETE" });
        toast("已清空 MTT 全部缓存与冷却");
        loadMttHealth(false);
      } catch (e) { toast("清空失败：" + e.message); }
    };

    async function runMttCleanerTest() {
      const fn = $("mttCleanInput").value.trim();
      if (!fn) { toast("请输入文件名或番号"); return; }
      const btn = $("mttCleanRunBtn");
      btn.disabled = true;
      btn.textContent = "诊断中…";
      try {
        const res = await api("/api/mtt/cleaner/test", {
          method: "POST",
          body: JSON.stringify({
            filename: fn,
            live_search: $("mttCleanLive").checked,
            resolve_trailer: $("mttCleanTrailer").checked,
          }),
        });
        $("mttCleanResult").hidden = false;
        const badges = $("mttCleanBadges");
        badges.textContent = "";
        const p = res.parsed || {};
        [
          ["番号", p.number || "未识别"],
          p.short_number ? ["短番号", p.short_number] : null,
          p.cleaned ? ["清洗结果", p.cleaned] : null,
          p.resolution ? ["画质", p.resolution] : null,
          p.has_chinese_sub ? ["字幕", "中字"] : null,
          p.is_uncensored ? ["分类", "无码"] : null,
          p.part_index ? ["分卷", "CD" + p.part_index] : null,
        ].filter(Boolean).forEach((pair) => {
          const sp = document.createElement("span");
          sp.className = "pill mono";
          sp.textContent = pair[0] + ": " + pair[1];
          badges.append(sp);
        });

        const hitsWrap = $("mttCleanHitsWrap");
        hitsWrap.textContent = "";
        if (res.search_error) {
          const errDiv = document.createElement("div");
          errDiv.className = "sub";
          errDiv.style.color = "var(--danger-fg)";
          errDiv.textContent = "搜索失败：" + res.search_error;
          hitsWrap.append(errDiv);
        } else if (Array.isArray(res.hits) && res.hits.length) {
          const tbl = document.createElement("table");
          tbl.innerHTML = "<thead><tr><th style=\"width:110px\">源 (优先排序)</th><th style=\"width:135px\">ID</th><th style=\"width:120px\">番号</th><th>标题</th><th style=\"width:72px\">得分</th></tr></thead><tbody></tbody>";
          const tb = tbl.querySelector("tbody");
          res.hits.forEach((h) => {
            const tr = document.createElement("tr");
            [h.provider || "-", h.id || "-", h.number || "-", h.title || "-", h.score !== undefined ? String(h.score) : "-"].forEach((txt, i) => {
              const td = document.createElement("td");
              if (i < 3 || i === 4) td.className = "mono";
              td.textContent = txt;
              tr.append(td);
            });
            tb.append(tr);
          });
          hitsWrap.append(tbl);
        }

        const trWrap = $("mttCleanTrailerWrap");
        trWrap.textContent = "";
        if (res.signed_stream_url) {
          const box = document.createElement("div");
          box.className = "mtt-url-row";
          const inp = document.createElement("input");
          inp.className = "mono";
          inp.readOnly = true;
          inp.value = res.signed_stream_url;
          const cp = document.createElement("button");
          cp.type = "button";
          cp.className = "btn btn-sm";
          cp.textContent = "复制签名预告流";
          cp.onclick = () => copyText(res.signed_stream_url, "已复制 HMAC 签名预告片流地址");
          box.append(inp, cp);
          trWrap.append(box);
        }
      } catch (e) {
        toast("诊断失败：" + e.message);
      } finally {
        btn.disabled = false;
        btn.textContent = "开始诊断";
      }
    }
    $("mttCleanRunBtn").onclick = () => runMttCleanerTest();
    $("mttCleanInput").addEventListener("keydown", (e) => { if (e.key === "Enter") runMttCleanerTest(); });

    $("mttTrResolveBtn").onclick = async () => {
      const num = $("mttTrNum").value.trim();
      if (!num) { toast("请输入番号"); return; }
      const out = $("mttTrOut");
      out.hidden = false;
      out.textContent = "正在解析预告片候选…";
      try {
        const r = await api("/api/mtt/trailers/resolve/" + encodeURIComponent(num));
        const lines = [];
        if (r.signed_stream_url) lines.push("签名流地址: " + r.signed_stream_url);
        (r.candidates || []).slice(0, 6).forEach((c, idx) => {
          lines.push((idx + 1) + ". [" + c.provider + "] " + (c.quality || "") + " " + c.url);
        });
        out.textContent = lines.length ? lines.join("\n") : "未找到可用预告片候选";
      } catch (e) {
        out.textContent = "解析失败：" + e.message;
      }
    };
    $("mttClearCooldownBtn").onclick = async () => {
      try {
        await api("/api/mtt/trailers/cooldowns", { method: "DELETE" });
        toast("已清空预告片源冷却与胜者缓存");
      } catch (e) { toast("操作失败：" + e.message); }
    };

    async function runMttMsAction(label, btn, fn) {
      if (btn && btn.disabled) return;
      const origTxt = btn ? btn.textContent : "";
      if (btn) { btn.disabled = true; btn.textContent = "执行中…"; }
      const out = $("mttMsToolOut");
      out.hidden = false;
      out.textContent = label + " 执行中…";
      try {
        const res = await fn();
        out.textContent = label + " 完成：" + JSON.stringify(res);
        loadMttHealth(true);
      } catch (e) {
        out.textContent = label + " 失败：" + e.message;
      } finally {
        if (btn) { btn.disabled = false; btn.textContent = origTxt; }
      }
    }
    $("mttMsRefreshBtn").onclick = () => runMttMsAction("刷新媒体库", $("mttMsRefreshBtn"), () => api("/api/mtt/mediaserver/refresh", { method: "POST" }));
    $("mttMsEnrichBtn").onclick = () => runMttMsAction("补齐剧照", $("mttMsEnrichBtn"), () => api("/api/mtt/mediaserver/enrich", {
      method: "POST",
      body: JSON.stringify({
        item_id: $("mttMsItemId").value.trim(),
        limit: Number($("mttMsLimit").value) || 20,
        force: $("mttMsForce").checked,
      }),
    }));
    $("mttMsTrailerBtn").onclick = () => runMttMsAction("Generate Trailers", $("mttMsTrailerBtn"), () => api("/api/mtt/mediaserver/trailers/generate", { method: "POST" }));
    $("mttMsActorBtn").onclick = () => runMttMsAction("补齐演员头像", $("mttMsActorBtn"), () => api("/api/mtt/mediaserver/actors/backfill?limit=" + (Number($("mttMsLimit").value) || 25), { method: "POST" }));

    function syncMttTranslateEngineUI() {
      const p = ($("mttCfgTransEngine").value || "").toLowerCase();
      const f = ($("mttCfgTransFallback").value || "").toLowerCase();
      $("mttTransOpenAIBox").hidden = !(p === "openai" || f === "openai");
      $("mttTransDeepLBox").hidden = !(p === "deepl" || f === "deepl");
      $("mttTransGoogleBox").hidden = !(p === "google" || f === "google");
      $("mttTransBaiduBox").hidden = !(p === "baidu" || f === "baidu");
      $("mttImgOverrideBox").hidden = !$("mttCfgImgOverride").checked;
    }
    $("mttCfgTransEngine").onchange = syncMttTranslateEngineUI;
    $("mttCfgTransFallback").onchange = syncMttTranslateEngineUI;
    $("mttCfgImgOverride").onchange = syncMttTranslateEngineUI;

    function formatSubMap(obj) {
      if (!obj || typeof obj !== "object") return "";
      return Object.keys(obj).sort().map((k) => k + "=" + (obj[k] || "")).join("\n");
    }
    function parseSubMap(text) {
      const out = Object.create(null);
      String(text || "").split(/\r?\n/).forEach((rawLine) => {
        const line = rawLine.trim();
        if (!line || line.startsWith("#")) return;
        let idx = line.indexOf("=");
        if (idx <= 0) idx = line.indexOf("＝");
        if (idx <= 0) return;
        const k = line.slice(0, idx).trim();
        const v = line.slice(idx + 1).trim();
        if (k) out[k] = v;
      });
      return out;
    }
    function parseCSVUpper(text) {
      return String(text || "").split(/[,\s，]+/).map((x) => x.trim().toUpperCase()).filter(Boolean);
    }

    async function loadMttSettings() {
      try {
        const s = await api("/api/mtt/settings");
        $("mttCfgMtUrl").value = s.metatube_url || "";
        $("mttCfgMtToken").value = "";
        $("mttCfgMtToken").placeholder = (s.has_metatube_token || s.metatube_token_set) ? "已配置（留空保持不变）" : "未设置";
        $("mttCfgProxy").value = s.proxy_url || "";
        $("mttCfgPublicUrl").value = s.public_base_url || "";
        $("mttCfgMsType").value = s.media_server_type || "none";
        $("mttCfgMsUrl").value = s.media_server_url || "";
        $("mttCfgMsKey").value = "";
        $("mttCfgMsKey").placeholder = (s.has_media_server_api_key || s.media_server_api_key_set) ? "已配置（留空保持不变）" : "未设置";
        $("mttCfgMaxStills").value = s.max_stills_count || 8;
        $("mttCfgDebounce").value = s.media_server_debounce_sec || 15;
        $("mttCfgAutoActor").checked = !!s.media_server_auto_actor_sync;
        $("mttCfgTransEngine").value = s.translate_primary_engine || "googlefree";
        $("mttCfgTransFallback").value = s.translate_fallback_engine !== undefined ? s.translate_fallback_engine : "googlefree";
        $("mttCfgTransLang").value = s.translate_target_lang || "zh-CN";
        $("mttCfgTransTimeout").value = s.translate_timeout_sec || 60;
        $("mttCfgOpenAIUrl").value = s.translate_openai_url || "";
        $("mttCfgOpenAIModel").value = s.translate_openai_model || "";
        $("mttCfgOpenAIKey").value = "";
        $("mttCfgOpenAIKey").placeholder = s.has_translate_openai_key ? "已配置（留空保持不变）" : "sk-...";
        $("mttCfgClearOpenAIKey").checked = false;
        $("mttCfgOpenAIPrompt").value = s.translate_openai_prompt || "";
        $("mttCfgDeepLUrl").value = s.translate_deepl_url || "";
        $("mttCfgDeepLKey").value = "";
        $("mttCfgDeepLKey").placeholder = s.has_translate_deepl_key ? "已配置（留空保持不变）" : "DeepL Auth Key";
        $("mttCfgClearDeepLKey").checked = false;
        $("mttCfgGoogleKey").value = "";
        $("mttCfgGoogleKey").placeholder = s.has_translate_google_key ? "已配置（留空保持不变）" : "Google API Key";
        $("mttCfgClearGoogleKey").checked = false;
        $("mttCfgBaiduId").value = s.translate_baidu_app_id || "";
        $("mttCfgBaiduKey").value = "";
        $("mttCfgBaiduKey").placeholder = s.has_translate_baidu_app_key ? "已配置（留空保持不变）" : "百度 App Key";
        $("mttCfgClearBaiduKey").checked = false;
        $("mttCfgTrTimeout").value = s.trailer_idle_timeout_sec || 30;
        $("mttCfgTrCooldown").value = s.trailer_cooldown_minutes || 30;
        $("mttCfgTrProxy").checked = s.trailer_proxy_mode !== false;
        $("mttCfgTransOn").checked = !!s.translate_enabled;
        $("mttCfgTransTitle").checked = s.translate_title !== false;
        $("mttCfgTransSummary").checked = s.translate_summary !== false;
        $("mttCfgCleanWords").value = Array.isArray(s.cleaner_words) ? s.cleaner_words.join("\n") : "";
        $("mttCfgCleanRegexes").value = Array.isArray(s.cleaner_regexes) ? s.cleaner_regexes.join("\n") : "";
        $("mttCfgTitleTpl").value = s.title_template || "";
        $("mttCfgProvPrio").value = Array.isArray(s.provider_priority) ? s.provider_priority.join(",") : "";
        $("mttCfgProvDisabled").value = Array.isArray(s.disabled_providers) ? s.disabled_providers.join(",") : "";
        $("mttCfgGenreSubs").value = formatSubMap(s.genre_substitutions);
        $("mttCfgActorSubs").value = formatSubMap(s.actor_substitutions);
        $("mttCfgImgOverride").checked = !!s.image_override_enabled;
        $("mttCfgImgRatio").value = s.image_primary_ratio !== undefined ? s.image_primary_ratio : 0.7;
        $("mttCfgImgPos").value = s.image_primary_pos !== undefined ? s.image_primary_pos : -1;
        $("mttCfgImgQuality").value = s.image_quality || 90;
        $("mttCfgImgBadge").value = s.image_badge_url || "";
        $("mttCfgImgAuto").checked = s.image_auto_crop !== false;
        syncMttTranslateEngineUI();
        updateMttUrls(s.public_base_url);
      } catch (_) {}
    }

    function collectMttTranslatePatch() {
      const p = {
        translate_primary_engine: $("mttCfgTransEngine").value,
        translate_fallback_engine: $("mttCfgTransFallback").value,
        translate_target_lang: $("mttCfgTransLang").value.trim() || "zh-CN",
        translate_timeout_sec: Number($("mttCfgTransTimeout").value) || 60,
        translate_openai_url: $("mttCfgOpenAIUrl").value.trim(),
        translate_openai_model: $("mttCfgOpenAIModel").value.trim(),
        translate_openai_prompt: $("mttCfgOpenAIPrompt").value,
        translate_deepl_url: $("mttCfgDeepLUrl").value.trim(),
        translate_baidu_app_id: $("mttCfgBaiduId").value.trim(),
      };
      if ($("mttCfgClearOpenAIKey").checked) p.translate_openai_key = "";
      else if ($("mttCfgOpenAIKey").value.trim()) p.translate_openai_key = $("mttCfgOpenAIKey").value.trim();

      if ($("mttCfgClearDeepLKey").checked) p.translate_deepl_key = "";
      else if ($("mttCfgDeepLKey").value.trim()) p.translate_deepl_key = $("mttCfgDeepLKey").value.trim();

      if ($("mttCfgClearGoogleKey").checked) p.translate_google_key = "";
      else if ($("mttCfgGoogleKey").value.trim()) p.translate_google_key = $("mttCfgGoogleKey").value.trim();

      if ($("mttCfgClearBaiduKey").checked) p.translate_baidu_app_key = "";
      else if ($("mttCfgBaiduKey").value.trim()) p.translate_baidu_app_key = $("mttCfgBaiduKey").value.trim();
      return p;
    }

    $("mttTestTransBtn").onclick = async () => {
      const out = $("mttTestTransOut");
      out.hidden = false;
      out.textContent = "正在通过当前所选翻译引擎测试翻译…";
      try {
        const body = collectMttTranslatePatch();
        delete body.translate_fallback_engine;
        body.text = "新人デビュー 絶頂セックス";
        body.from = "ja";
        body.to = body.translate_target_lang;
        const r = await api("/api/mtt/settings/test-translate", { method: "POST", body: JSON.stringify(body) });
        out.textContent = "翻译成功 [" + r.engine + " · " + r.elapsed_ms + "ms]：" + r.source_text + " -> " + r.translated_text;
      } catch (e) {
        out.textContent = "翻译测试失败：" + e.message;
      }
    };

    $("mttSaveCfgBtn").onclick = async () => {
      try {
        const splitLines = (v) => v.split(/\r?\n/).map((x) => x.trim()).filter(Boolean);
        const patch = {
          ...collectMttTranslatePatch(),
          metatube_url: $("mttCfgMtUrl").value.trim(),
          proxy_url: $("mttCfgProxy").value.trim(),
          public_base_url: $("mttCfgPublicUrl").value.trim(),
          media_server_type: $("mttCfgMsType").value,
          media_server_url: $("mttCfgMsUrl").value.trim(),
          max_stills_count: Number($("mttCfgMaxStills").value) || 8,
          media_server_debounce_sec: Number($("mttCfgDebounce").value) || 15,
          media_server_auto_actor_sync: $("mttCfgAutoActor").checked,
          trailer_idle_timeout_sec: Number($("mttCfgTrTimeout").value) || 30,
          trailer_cooldown_minutes: Number($("mttCfgTrCooldown").value) || 30,
          trailer_proxy_mode: $("mttCfgTrProxy").checked,
          translate_enabled: $("mttCfgTransOn").checked,
          translate_title: $("mttCfgTransTitle").checked,
          translate_summary: $("mttCfgTransSummary").checked,
          cleaner_words: splitLines($("mttCfgCleanWords").value),
          cleaner_regexes: splitLines($("mttCfgCleanRegexes").value),
          title_template: $("mttCfgTitleTpl").value.trim(),
          provider_priority: parseCSVUpper($("mttCfgProvPrio").value),
          disabled_providers: parseCSVUpper($("mttCfgProvDisabled").value),
          genre_substitutions: parseSubMap($("mttCfgGenreSubs").value),
          actor_substitutions: parseSubMap($("mttCfgActorSubs").value),
          image_override_enabled: $("mttCfgImgOverride").checked,
          image_primary_ratio: parseNumOr($("mttCfgImgRatio").value, 0.7),
          image_primary_pos: parseNumOr($("mttCfgImgPos").value, -1),
          image_quality: parseNumOr($("mttCfgImgQuality").value, 90),
          image_badge_url: $("mttCfgImgBadge").value.trim(),
          image_auto_crop: $("mttCfgImgAuto").checked,
        };
        if ($("mttCfgMtToken").value.trim()) patch.metatube_token = $("mttCfgMtToken").value.trim();
        if ($("mttCfgMsKey").value.trim()) patch.media_server_api_key = $("mttCfgMsKey").value.trim();
        await api("/api/mtt/settings", { method: "PUT", body: JSON.stringify(patch) });
        toast("MTT 设置已保存并热生效");
        loadMttSettings();
        loadMttHealth(true);
      } catch (e) { toast("保存失败：" + e.message); }
    };

    $("mttTestMTBtn").onclick = async () => {
      const out = $("mttTestMTOut");
      out.hidden = false;
      out.textContent = "正在测试 MetaTube 连通性…";
      try {
        const body = {
          url: $("mttCfgMtUrl").value.trim(),
          proxy_url: $("mttCfgProxy").value.trim(),
        };
        if ($("mttCfgMtToken").value.trim()) body.token = $("mttCfgMtToken").value.trim();
        const r = await api("/api/mtt/settings/test-metatube", { method: "POST", body: JSON.stringify(body) });
        const rawMP = r.providers && r.providers.movie_providers;
        const mpCount = Array.isArray(rawMP) ? rawMP.length : (rawMP && typeof rawMP === "object" ? Object.keys(rawMP).length : 0);
        out.textContent = "连通成功 · " + ((r.info && r.info.version) || "metatube") + " · 可用电影源 " + mpCount + " 个";
      } catch (e) {
        out.textContent = "连通失败：" + e.message;
      }
    };

    $("mttTestMSBtn").onclick = async () => {
      const out = $("mttTestMSOut");
      out.hidden = false;
      out.textContent = "正在测试媒体服务器连通性…";
      try {
        const body = {
          media_server_type: $("mttCfgMsType").value,
          media_server_url: $("mttCfgMsUrl").value.trim(),
        };
        if ($("mttCfgMsKey").value.trim()) body.media_server_api_key = $("mttCfgMsKey").value.trim();
        const r = await api("/api/mtt/settings/test-mediaserver", { method: "POST", body: JSON.stringify(body) });
        out.textContent = "连通成功 · " + JSON.stringify(r.info || {});
      } catch (e) {
        out.textContent = "连通失败：" + e.message;
      }
    };

    let mttLogsAbortCtrl = null;
    let mttLogsReqSeq = 0;
    async function loadMttLogs() {
      if (mttLogsAbortCtrl) mttLogsAbortCtrl.abort();
      mttLogsAbortCtrl = new AbortController();
      const mySeq = ++mttLogsReqSeq;
      try {
        const mod = encodeURIComponent($("mttLogModFilter").value);
        const rows = await api("/api/mtt/logs?limit=100&module=" + mod, { signal: mttLogsAbortCtrl.signal });
        if (mySeq !== mttLogsReqSeq) return;
        const tbody = $("mttLogsTbody");
        tbody.textContent = "";
        if (!Array.isArray(rows) || !rows.length) {
          const tr = document.createElement("tr");
          const td = document.createElement("td");
          td.colSpan = 4;
          td.className = "sub";
          td.style.textAlign = "center";
          td.style.padding = "18px";
          td.textContent = "暂无日志";
          tr.append(td);
          tbody.append(tr);
          return;
        }
        const frag = document.createDocumentFragment();
        rows.forEach((l) => {
          const tr = document.createElement("tr");
          const ts = l.created_at ? new Date(l.created_at).toLocaleString("zh-CN") : "-";
          [ts, l.module || "-", (l.level || "info").toUpperCase(), l.message || ""].forEach((txt, i) => {
            const td = document.createElement("td");
            if (i < 3) td.className = "mono";
            td.textContent = txt;
            tr.append(td);
          });
          frag.append(tr);
        });
        tbody.append(frag);
      } catch (_) {}
    }
    $("mttLogRefreshBtn").onclick = () => loadMttLogs();
    $("mttLogModFilter").onchange = () => loadMttLogs();
    $("mttLogExportBtn").onclick = async () => {
      try {
        const headers = {};
        if (token) headers["Authorization"] = "Bearer " + token;
        const mod = encodeURIComponent($("mttLogModFilter").value);
        const res = await fetch("/api/mtt/logs/export?limit=500&module=" + mod, { headers });
        if (!res.ok) throw new Error("HTTP " + res.status);
        const txt = await res.text();
        const blob = new Blob([txt], { type: "text/plain;charset=utf-8" });
        const a = document.createElement("a");
        a.href = URL.createObjectURL(blob);
        a.download = "mtt-logs.txt";
        document.body.append(a);
        a.click();
        a.remove();
        setTimeout(() => URL.revokeObjectURL(a.href), 3000);
        toast("已导出脱敏日志");
      } catch (e) { toast("导出失败：" + e.message); }
    };

    // ==================== EMBY SERVER INTEGRATION UI ====================
    function setEmbyTab(which) {
      ["Config", "Bootstrap", "Items"].forEach((k) => {
        $("tabEmby" + k).classList.toggle("active", k === which);
        $("paneEmby" + k).style.display = k === which ? "flex" : "none";
      });
      if (which === "Config") loadEmbySettings();
      if (which === "Items") loadEmbyItems();
    }
    $("tabEmbyConfig").onclick = () => setEmbyTab("Config");
    $("tabEmbyBootstrap").onclick = () => setEmbyTab("Bootstrap");
    $("tabEmbyItems").onclick = () => setEmbyTab("Items");

    function updateEmbyKpis(s, st) {
      if (s) {
        $("embyStatState").textContent = s.configured ? "已就绪" : (s.enabled ? "待补全" : "未启用");
        $("embyStatServerSub").textContent = s.serverUrl ? ((s.serverName ? (s.serverName + " · ") : "") + s.serverUrl) : "请配置或一键初始化 Emby";
        $("embyStatDir").textContent = s.strmLocalDir || "-";
        $("embyStatMapSub").textContent = "容器路径：" + (s.strmEmbyPath || "/strm");
        const parts = [];
        if (s.writeNfo) parts.push("NFO");
        if (s.writeArtwork) parts.push("图");
        if (s.writeTrailer) parts.push("预告");
        if (s.extractMediaInfo !== false) parts.push("MediaInfo");
        $("embyStatMode").textContent = parts.length ? parts.join(" + ") : "仅 STRM";
      }
      if (st) {
        $("embyStatReady").textContent = String(st.ready ?? 0);
        $("embyStatSub").textContent = "共 " + (st.total ?? 0) + " 条（处理中 " + (st.pending ?? 0) + " · 异常 " + (st.errors ?? 0) + "）";
        const badge = $("navEmbyBadge");
        if (badge) {
          badge.textContent = String(st.ready ?? 0);
          badge.hidden = !(s && s.configured) && !(st.total > 0);
        }
      }
    }

    async function loadEmbySettings() {
      try {
        const res = await api("/api/emby/settings");
        const s = res.settings || {};
        $("embyCfgEnabled").checked = !!s.enabled;
        $("embyCfgServerUrl").value = s.serverUrl || "";
        $("embyCfgPublicUrl").value = s.publicUrl || "";
        $("embyCfgApiKey").value = "";
        $("embyCfgApiKey").placeholder = s.apiKeySet ? ("已保存 " + (s.apiKeyMasked || "") + "（留空保持不变）") : "填写 Emby API Key";
        $("embyCfgClearKey").checked = false;
        $("embyCfgPlayBase").value = s.playBaseUrl || location.origin;
        $("embyCfgLocalDir").value = s.strmLocalDir || "";
        $("embyCfgEmbyPath").value = s.strmEmbyPath || "/strm";
        $("embyCfgLibName").value = s.libraryName || "JAV";
        $("embyCfgLibId").value = s.libraryId || "";
        $("embyCfgWriteNfo").checked = s.writeNfo !== false;
        $("embyCfgWriteArt").checked = s.writeArtwork !== false;
        $("embyCfgWriteTr").checked = s.writeTrailer !== false;
        $("embyCfgMediaInfo").checked = s.extractMediaInfo !== false;
        $("embyCfgSyncMtt").checked = s.autoSyncMtt !== false;
        $("embyCfgMaxBd").value = s.maxBackdrops ?? 6;
        if (!$("embyBootLocalDir").value && s.strmLocalDir) $("embyBootLocalDir").value = s.strmLocalDir;
        if (!$("embyBootPlayBase").value) $("embyBootPlayBase").value = s.playBaseUrl || location.origin;
        updateEmbyKpis(s, res.stats);
      } catch (_) {}
    }

    function applyEmbySettingsForm(s, stats) {
      if (!s) return;
      $("embyCfgEnabled").checked = Boolean(s.enabled);
      $("embyCfgServerUrl").value = s.serverUrl || "";
      $("embyCfgPublicUrl").value = s.publicUrl || "";
      $("embyCfgApiKey").value = "";
      $("embyCfgApiKey").placeholder = s.apiKeySet ? ("已保存：" + (s.apiKeyMasked || "****") + "（留空保持不变）") : "粘贴 Emby API Key";
      $("embyCfgClearKey").checked = false;
      $("embyCfgPlayBase").value = s.playBaseUrl || "";
      $("embyCfgLocalDir").value = s.strmLocalDir || "";
      $("embyCfgEmbyPath").value = s.strmEmbyPath || "";
      $("embyCfgLibName").value = s.libraryName || "JAV";
      $("embyCfgLibId").value = s.libraryId || "";
      $("embyCfgWriteNfo").checked = s.writeNfo !== false;
      $("embyCfgWriteArt").checked = s.writeArtwork !== false;
      $("embyCfgWriteTr").checked = s.writeTrailer !== false;
      $("embyCfgMediaInfo").checked = s.extractMediaInfo !== false;
      $("embyCfgAutoPlay").checked = Boolean(s.autoPlayOnIngest);
      $("embyCfgSyncMtt").checked = s.autoSyncMtt !== false;
      $("embyCfgMaxBd").value = s.maxBackdrops ?? 6;
      if (!$("embyBootLocalDir").value && s.strmLocalDir) $("embyBootLocalDir").value = s.strmLocalDir;
      if (!$("embyBootPlayBase").value) $("embyBootPlayBase").value = s.playBaseUrl || location.origin;
      updateEmbyKpis(s, stats);
    }

    $("embySaveBtn").onclick = async () => {
      const btn = $("embySaveBtn");
      if (btn.disabled) return;
      btn.disabled = true;
      try {
        const patch = {
          enabled: $("embyCfgEnabled").checked,
          serverUrl: $("embyCfgServerUrl").value.trim(),
          publicUrl: $("embyCfgPublicUrl").value.trim(),
          clearApiKey: $("embyCfgClearKey").checked,
          playBaseUrl: $("embyCfgPlayBase").value.trim(),
          strmLocalDir: $("embyCfgLocalDir").value.trim(),
          strmEmbyPath: $("embyCfgEmbyPath").value.trim(),
          libraryName: $("embyCfgLibName").value.trim(),
          libraryId: $("embyCfgLibId").value.trim(),
          writeNfo: $("embyCfgWriteNfo").checked,
          writeArtwork: $("embyCfgWriteArt").checked,
          writeTrailer: $("embyCfgWriteTr").checked,
          extractMediaInfo: $("embyCfgMediaInfo").checked,
          autoPlayOnIngest: $("embyCfgAutoPlay").checked,
          autoSyncMtt: $("embyCfgSyncMtt").checked,
          maxBackdrops: parseNumOr($("embyCfgMaxBd").value, 6),
        };
        if (!$("embyCfgClearKey").checked && $("embyCfgApiKey").value.trim()) {
          patch.apiKey = $("embyCfgApiKey").value.trim();
        }
        const res = await api("/api/emby/settings", { method: "PUT", body: JSON.stringify(patch) });
        applyEmbySettingsForm(res.settings, res.stats);
        toast("Emby 设置已保存");
      } catch (e) { toast("保存失败：" + e.message); }
      finally { btn.disabled = false; }
    };

    $("embyTestBtn").onclick = async () => {
      const btn = $("embyTestBtn");
      if (btn.disabled) return;
      btn.disabled = true;
      const out = $("embyTestOut");
      out.hidden = false;
      out.textContent = "正在检测 Emby 连通性与本地 STRM 目录权限…";
      try {
        const body = {
          serverUrl: $("embyCfgServerUrl").value.trim(),
          strmLocalDir: $("embyCfgLocalDir").value.trim(),
        };
        if ($("embyCfgApiKey").value.trim()) body.apiKey = $("embyCfgApiKey").value.trim();
        const r = await api("/api/emby/test", { method: "POST", body: JSON.stringify(body) });
        const info = r.info || {};
        const libs = Array.isArray(r.libraries) ? r.libraries : [];
        if (!$("embyCfgLibId").value.trim() && libs.length) {
          const wantName = ($("embyCfgLibName").value || "JAV").trim().toLowerCase();
          const hit = libs.find((l) => String(l.Name || "").toLowerCase() === wantName) || libs[0];
          if (hit && hit.ItemId) $("embyCfgLibId").value = hit.ItemId;
        }
        out.textContent = "连通成功：" + (info.ServerName || "Emby") + " v" + (info.Version || "-") +
          " · 媒体库 " + libs.map((l) => l.Name + "(#" + l.ItemId + ")").join(", ") +
          " · 本地 STRM 目录 " + (r.strmDirWritable ? "可写 ✓" : ("不可写: " + (r.strmDirError || "权限不足")));
      } catch (e) {
        out.textContent = "检测失败：" + e.message;
      } finally { btn.disabled = false; }
    };

    $("embySyncBtn").onclick = async () => {
      const btn = $("embySyncBtn");
      if (btn.disabled) return;
      btn.disabled = true;
      const origTxt = btn.textContent;
      btn.textContent = "同步中…";
      toast("正在同步 Emby 媒体库索引…");
      try {
        const r = await api("/api/emby/sync", { method: "POST" });
        const sr = r.result || {};
        updateEmbyKpis(null, r.stats);
        toast("Emby 同步完成：扫描 " + (sr.scanned || 0) + " 部，匹配番号 " + (sr.matched || 0) + " 部（" + (sr.elapsedMs || 0) + "ms）");
        loadEmbyItems();
      } catch (e) { toast("同步失败：" + e.message); }
      finally { btn.disabled = false; btn.textContent = origTxt; }
    };

    $("embyProbeAllBtn").onclick = async () => {
      const btn = $("embyProbeAllBtn");
      if (btn.disabled) return;
      btn.disabled = true;
      btn.textContent = "提取中…";
      try {
        const r = await api("/api/emby/mediainfo", { method: "POST", body: JSON.stringify({ limit: 50 }) });
        toast("MediaInfo 补提取完成：新提取 " + (r.probed || 0) + " 部 · 已有跳过 " + (r.skipped || 0) + " 部（" + ((r.elapsedMs || 0) / 1000).toFixed(1) + "s）");
        loadEmbyItems();
      } catch (e) { toast("补提取失败：" + e.message); }
      finally { btn.disabled = false; btn.textContent = "补提取 MediaInfo"; }
    };

    $("embyBootRunBtn").onclick = async () => {
      const url = $("embyBootUrl").value.trim();
      const pass = $("embyBootPass").value;
      if (!url || !pass) {
        toast("请填写 Emby 地址和管理员密码");
        return;
      }
      const btn = $("embyBootRunBtn");
      if (btn.disabled) return;
      const out = $("embyBootOut");
      btn.disabled = true;
      btn.textContent = "正在自动初始化 Emby…";
      out.hidden = false;
      out.textContent = "正在执行向导初始化、建号、提取 API Key、优化扫库延迟、配置 MetaTube/Webhook 与媒体库…";
      try {
        const payload = {
          serverUrl: url,
          publicUrl: $("embyBootPubUrl").value.trim() || url,
          adminUsername: $("embyBootUser").value.trim() || "admin",
          adminPassword: pass,
          libraryName: $("embyBootLibName").value.trim() || "JAV",
          strmLocalDir: $("embyBootLocalDir").value.trim(),
          strmEmbyPath: $("embyBootEmbyPath").value.trim() || "/strm",
          playBaseUrl: $("embyBootPlayBase").value.trim() || location.origin,
          monitorDelaySec: 1,
        };
        const r = await api("/api/emby/bootstrap", { method: "POST", body: JSON.stringify(payload) });
        const steps = (r.result && r.result.steps) || [];
        out.textContent = steps.map((st) => (st.ok ? "✓ " : "⚠ ") + st.step + "：" + st.detail).join("\n");
        applyEmbySettingsForm(r.settings, r.stats);
        toast("Emby 一键初始化并自动对接完成！");
      } catch (e) {
        out.textContent = "初始化失败：" + e.message;
        toast("初始化失败：" + e.message);
      } finally {
        btn.disabled = false;
        btn.textContent = "一键初始化并自动配置 Emby";
      }
    };

    $("embyCopyComposeBtn").onclick = () => copyText($("embyComposeTpl").textContent, "已复制 Docker Compose 模板");

    let embyItemsAbortCtrl = null;
    let embyItemsReqSeq = 0;
    let embyRefreshTimer = null;
    function scheduleEmbyItemsRefresh(delayMs) {
      if (embyRefreshTimer) clearTimeout(embyRefreshTimer);
      embyRefreshTimer = setTimeout(() => {
        embyRefreshTimer = null;
        if (currentSection === "emby" && !document.hidden) loadEmbyItems();
      }, delayMs || 2500);
    }

    async function loadEmbyItems() {
      if (embyItemsAbortCtrl) embyItemsAbortCtrl.abort();
      embyItemsAbortCtrl = new AbortController();
      const mySeq = ++embyItemsReqSeq;
      try {
        const q = encodeURIComponent(($("embyItemQuery").value || "").trim());
        const r = await api("/api/emby/items?limit=150&q=" + q, { signal: embyItemsAbortCtrl.signal });
        if (mySeq !== embyItemsReqSeq) return;
        updateEmbyKpis(null, r.stats);
        const tbody = $("embyItemsTbody");
        tbody.textContent = "";
        const items = Array.isArray(r.items) ? r.items : [];
        if (!items.length) {
          const tr = document.createElement("tr");
          const td = document.createElement("td");
          td.colSpan = 6;
          td.className = "sub";
          td.style.textAlign = "center";
          td.style.padding = "18px";
          td.textContent = "暂无 Emby 入库记录";
          tr.append(td);
          tbody.append(tr);
          return;
        }
        const frag = document.createDocumentFragment();
        items.forEach((it) => {
          const tr = document.createElement("tr");
          const tdCode = document.createElement("td");
          tdCode.className = "mono";
          const stStrong = document.createElement("strong");
          stStrong.textContent = it.code;
          tdCode.append(stStrong);

          const tdSt = document.createElement("td");
          const pill = document.createElement("span");
          if (it.status === "ready") setPill(pill, "ok", "已入库" + (it.embyItemId ? (" #" + it.embyItemId) : ""));
          else if (it.status === "error") setPill(pill, "err", "异常");
          else setPill(pill, "warn", it.status || "处理中");
          if (it.errorMessage) pill.title = it.errorMessage;
          tdSt.append(pill);

          const tdTitle = document.createElement("td");
          const titleWrap = document.createElement("div");
          titleWrap.className = "emby-cell-ellipsis";
          const titleSpan = document.createElement("span");
          titleSpan.className = "emby-title-text";
          const rawTitle = it.title || "-";
          titleSpan.textContent = rawTitle;
          titleSpan.title = it.scrapedSource ? (rawTitle + " [" + it.scrapedSource + "]") : rawTitle;
          titleWrap.append(titleSpan);
          if (it.scrapedSource) {
            const srcBadge = document.createElement("span");
            srcBadge.className = "emby-src-tag";
            srcBadge.textContent = it.scrapedSource;
            titleWrap.append(srcBadge);
          }
          tdTitle.append(titleWrap);

          const tdFiles = document.createElement("td");
          const filesSpan = document.createElement("span");
          filesSpan.className = "mono emby-files-text";
          const strmTxt = Array.isArray(it.strmFiles) && it.strmFiles.length ? it.strmFiles.join(", ") : (it.strmDir || "-");
          const fullFiles = it.mediaInfo ? (strmTxt + " · " + it.mediaInfo) : strmTxt;
          filesSpan.textContent = fullFiles;
          filesSpan.title = fullFiles;
          tdFiles.append(filesSpan);

          const tdMs = document.createElement("td");
          tdMs.className = "mono emby-col-ms";
          tdMs.textContent = it.lastElapsedMs ? ((it.lastElapsedMs / 1000).toFixed(2) + "s") : "-";

          const tdAct = document.createElement("td");
          const actRow = document.createElement("div");
          actRow.className = "emby-act-row";
          if (it.embyUrl && /^https?:\/\//i.test(it.embyUrl)) {
            const openA = document.createElement("a");
            openA.className = "btn btn-sm btn-primary";
            openA.href = it.embyUrl;
            openA.target = "_blank";
            openA.rel = "noopener noreferrer";
            openA.textContent = "打开 Emby";
            actRow.append(openA);
          }
          const reBtn = document.createElement("button");
          reBtn.type = "button";
          reBtn.className = "btn btn-sm";
          reBtn.textContent = "重刮";
          reBtn.onclick = async () => {
            if (reBtn.disabled) return;
            reBtn.disabled = true;
            try {
              await api("/api/emby/ingest", { method: "POST", body: JSON.stringify({ code: it.code, forceRescrape: true }) });
              toast("已触发 " + it.code + " 重新刮削与 Emby 扫库");
              scheduleEmbyItemsRefresh(2500);
            } catch (e) { toast("重刮失败：" + e.message); }
            finally { reBtn.disabled = false; }
          };
          const delBtn = document.createElement("button");
          delBtn.type = "button";
          delBtn.className = "btn btn-sm btn-danger";
          delBtn.textContent = "移除";
          delBtn.onclick = () => openDeleteWorkModal({
            code: it.code,
            pickCode: "",
            desc: it.code + " · " + (it.title || it.strmDir || ""),
            defaultLocal: false,
            defaultEmby: true,
            default115: false,
            has115: true,
            onDone: () => { loadEmbyItems(); loadHealth(); },
          });
          actRow.append(reBtn, delBtn);
          tdAct.append(actRow);
          tr.append(tdCode, tdSt, tdTitle, tdFiles, tdMs, tdAct);
          frag.append(tr);
        });
        tbody.append(frag);
      } catch (_) {}
    }
    $("embyItemsRefreshBtn").onclick = () => loadEmbyItems();
    $("embyItemQuery").addEventListener("keydown", (e) => { if (e.key === "Enter") loadEmbyItems(); });
    $("embyQuickIngestBtn").onclick = async () => {
      const btn = $("embyQuickIngestBtn");
      if (btn.disabled) return;
      const code = ($("embyQuickCode").value || "").trim();
      if (!code) { toast("请输入已入库 115 的番号"); return; }
      btn.disabled = true;
      try {
        const r = await api("/api/emby/ingest", { method: "POST", body: JSON.stringify({ code }) });
        toast("已触发 " + r.code + " 并发入库 Emby（模式：" + r.mode + "）");
        $("embyQuickCode").value = "";
        scheduleEmbyItemsRefresh(2500);
      } catch (e) { toast("触发失败：" + e.message); }
      finally { btn.disabled = false; }
    };

    // ---- Unified Delete Work Modal (Local Index + Emby STRM + 115 Recycle Bin) ----
    let delModalState = null;
    let delInFlight = false;
    function syncDeleteModalUI() {
      const del115 = $("delOpt115").checked;
      $("delOpt115Wrap").classList.toggle("is-danger", del115);
      if (del115) {
        $("delOptLocal").checked = true;
      }
      const btn = $("delWorkConfirmBtn");
      btn.textContent = del115 ? "确认删除（含 115 网盘）" : "确认删除";
    }
    function closeDeleteWorkModal(force) {
      if (delInFlight && !force) return;
      $("deleteWorkModal").hidden = true;
      delModalState = null;
    }
    function openDeleteWorkModal(opts) {
      if (delInFlight) return;
      delModalState = opts || {};
      $("delWorkTitle").textContent = "删除 " + (opts.code || opts.pickCode || "作品");
      $("delWorkDesc").textContent = opts.desc || "";
      $("delOptLocal").checked = opts.defaultLocal !== false;
      $("delOptEmby").checked = opts.defaultEmby !== false;
      $("delOpt115").checked = Boolean(opts.default115);
      $("delOpt115Wrap").hidden = opts.has115 === false;
      syncDeleteModalUI();
      $("deleteWorkModal").hidden = false;
    }
    $("delOpt115").onchange = syncDeleteModalUI;
    $("delWorkClose").onclick = () => closeDeleteWorkModal(false);
    $("delWorkCancelBtn").onclick = () => closeDeleteWorkModal(false);
    $("deleteWorkModal").addEventListener("click", (e) => {
      if (e.target === $("deleteWorkModal")) closeDeleteWorkModal(false);
    });
    $("delWorkConfirmBtn").onclick = async () => {
      if (!delModalState || delInFlight) return;
      const btn = $("delWorkConfirmBtn");
      if (btn.disabled) return;
      const deleteLocal = $("delOptLocal").checked;
      const deleteEmby = $("delOptEmby").checked;
      const delete115 = $("delOpt115").checked;
      if (!deleteLocal && !deleteEmby && !delete115) {
        toast("请至少勾选一项要删除的内容");
        return;
      }
      delInFlight = true;
      btn.disabled = true;
      btn.textContent = delete115 ? "正在删除 115 与本地…" : "正在删除…";
      const curState = delModalState;
      try {
        const res = await api("/api/work/delete", {
          method: "POST",
          body: JSON.stringify({
            code: curState.code || "",
            pickCode: curState.pickCode || "",
            deleteLocal,
            deleteEmby,
            delete115,
          }),
        });
        if ((deleteLocal || delete115) && curState.code && typeof normCodeKey === "function") {
          const k = normCodeKey(curState.code);
          if (k) {
            avWorkStatusMap.delete(k);
            avWorkPreviewCache.delete(k);
            if (typeof triggerAvCardRefresh === "function") triggerAvCardRefresh(k);
          }
        }
        closeDeleteWorkModal(true);
        toast((curState.code || curState.pickCode || "") + "：" + (res.message || "已删除"));
        if (typeof curState.onDone === "function") curState.onDone(res);
      } catch (e) {
        toast("删除失败：" + (e.message || e));
      } finally {
        delInFlight = false;
        btn.disabled = false;
        syncDeleteModalUI();
      }
    };

    window.addEventListener("beforeunload", () => {
      qrPollGen++;
      if (sse) sse.close();
      closePlaylogSSE();
      stopGalMetaPoll();
      if (healthPollTimer) clearTimeout(healthPollTimer);
      if (sseHealthSyncTimer) clearTimeout(sseHealthSyncTimer);
      if (embyRefreshTimer) clearTimeout(embyRefreshTimer);
    });
    const initHash = (location.hash || "").replace(/^#/, "");
    loadHealth().then(() => {
      if (SECTION_TITLES[initHash]) {
        switchSection(initHash);
      }
      loadAuth();
      connectSSE();
      scheduleHealthPoll();
    });
  </script>
</body>
</html>`
