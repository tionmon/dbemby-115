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
    .token-bar {
      display: flex;
      align-items: center;
      gap: 8px;
      flex: none;
    }
    .token-bar input {
      width: 196px;
      height: 32px;
      font-size: 12.5px;
    }
    .token-bar .btn {
      height: 32px;
      padding: 0 11px;
      font-size: 12.5px;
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
      gap: 10px;
      flex-wrap: wrap;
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
  </style>
</head>
<body>
  <div class="shell">
    <aside class="sidebar">
      <div class="brand">
        <span class="brand-mark">115</span>
        <span class="brand-title">dbemby-115</span>
        <span id="verPill" class="brand-ver">v1.1.0</span>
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
          <div class="token-bar">
            <input id="tokenInput" type="password" placeholder="输入 API Token" class="mono" />
            <button id="saveTokenBtn" type="button" class="btn">保存 Token</button>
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
                <input id="cfgTrailerProxy" class="mono" placeholder="留空直连，或填写反代地址 / 含 {url} 模板" />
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
      if (opts.body && !headers["Content-Type"]) headers["Content-Type"] = "application/json";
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
      if (name === "queue" && queueDomDirty) renderJobs(true);
      if (name === "gallery") loadGallery();
      if (name === "playlog") { loadPlaylog(); connectPlaylogSSE(); }
      if (name === "library") loadItems();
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
        const tWarm = h.trailerStats ? (h.trailerStats.warmUrls || 0) : 0;
        $("stCache").textContent = (h.cacheSize ?? 0) + " / " + tWarm;
        $("memPill").textContent = h.allocMB + " / " + h.sysMB + " MB";
        $("ovRootBadge").textContent = "/" + (h.root || "nsfw/dbemby") + " · " + (h.minSizeMb ?? 1024) + " MB";
        $("uaInfo").textContent = "已学习播放器 UA：" + ((h.observedPlayerUas || []).join(" · ") || "尚未记录");
        updateTrailerStats(h.trailerStats);
      } catch (e) {}
    }

    async function loadAuth() {
      try {
        const res = await api("/api/auth/status");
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
          del.textContent = "移出";
          del.onclick = async () => {
            try {
              await api("/api/item/" + encodeURIComponent(it.pickCode), { method: "DELETE" });
              toast("已移出索引 " + it.code);
              loadItems(); loadHealth();
            } catch (e) { toast("移出失败：" + e.message); }
          };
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
        body.innerHTML = '<tr><td colspan="5" class="sub" style="text-align:center;padding:24px">请先在右上角保存有效的 API Token</td></tr>';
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
          const u = isMulti
            ? (location.origin + "/m3u/" + encodeURIComponent(j.playItems[0].code) + ".m3u")
            : (location.origin + "/p/" + encodeURIComponent(j.playItems[0].pickCode) + "/" + encodeURIComponent(j.playItems[0].fileName));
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
      if (authRequired && !token) return;
      const qs = token ? ("?token=" + encodeURIComponent(token)) : "";
      sse = new EventSource("/api/jobs/stream" + qs);
      sse.addEventListener("snapshot", (ev) => {
        const d = JSON.parse(ev.data);
        jobsMap.clear();
        for (const j of (d.jobs || [])) jobsMap.set(j.id, j);
        renderJobs();
      });
      sse.addEventListener("job_update", (ev) => {
        const d = JSON.parse(ev.data);
        if (d.job) { jobsMap.set(d.job.id, d.job); renderJobs(); }
        if (d.job && d.job.status === "done") scheduleSseSideRefresh();
      });
      sse.addEventListener("play_ready", (ev) => {
        const d = JSON.parse(ev.data);
        if (d.job) { jobsMap.set(d.job.id, d.job); renderJobs(); scheduleSseSideRefresh(); }
      });
      sse.addEventListener("job_deleted", (ev) => {
        const d = JSON.parse(ev.data);
        jobsMap.delete(d.id);
        expandedLogIds.delete(d.id);
        jobDraftMagnets.delete(d.id);
        renderJobs();
      });
    }

    // QR & Cookie Auth
    let qrPollGen = 0;
    $("qrBtn").onclick = async () => {
      const myGen = ++qrPollGen;
      try {
        const res = await api("/api/auth/qrcode/start", { method: "POST", body: JSON.stringify({ app: $("qrApp").value }) });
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
      } catch (e) { toast("获取二维码失败：" + e.message); }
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
    function closeTrailerModal() {
      const modal = $("trailerModal");
      const vid = $("trailerModalVideo");
      if (vid) {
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

    async function playGalleryTrailer(code, titleText) {
      const modal = $("trailerModal");
      const vid = $("trailerModalVideo");
      const st = $("trailerModalStatus");
      $("trailerModalTitle").textContent = titleText ? (code + " · " + titleText) : code;
      vid.pause();
      vid.removeAttribute("src");
      vid.hidden = true;
      st.hidden = false;
      st.textContent = "正在解析 " + code + " 的 DMM 预告片直链…";
      modal.hidden = false;
      try {
        const res = await api("/api/trailer?code=" + encodeURIComponent(code));
        if (!res.url) throw new Error("未获取到预告片地址");
        st.hidden = true;
        vid.src = res.url;
        vid.hidden = false;
        vid.play().catch(() => {});
      } catch (e) {
        st.textContent = "暂无可播预告片：" + (e.message || e);
      }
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
          galYear = ""; galGroupId = 0; galActor = ""; galTag = ""; $("galSearchInput").value = ""; galPage = 1; loadGallery();
        };
        box.append(clr);
      }
    }

    let lastGalFacetsSig = "";
    function syncGalFacetActiveClasses() {
      $("galYearFacets")?.querySelectorAll(".gal-facet-btn").forEach((b) => b.classList.toggle("is-active", b.dataset.val === galYear));
      $("galGroupFacets")?.querySelectorAll(".gal-facet-btn").forEach((b) => b.classList.toggle("is-active", Number(b.dataset.val) === galGroupId));
      $("galActorFacets")?.querySelectorAll(".gal-facet-btn").forEach((b) => b.classList.toggle("is-active", b.dataset.val === galActor));
      $("galTagFacets")?.querySelectorAll(".gal-facet-btn").forEach((b) => b.classList.toggle("is-active", b.dataset.val === galTag));
    }

    function renderGalFacets(facets) {
      const years = Array.isArray(facets?.years) ? facets.years : [];
      const groups = Array.isArray(facets?.groups) ? facets.groups : [];
      const actors = Array.isArray(facets?.topActors) ? facets.topActors : [];
      const tags = Array.isArray(facets?.topTags) ? facets.topTags : [];
      galGroupsCache = groups;
      const box = $("galFacetsBox");
      box.hidden = false;

      const sig = JSON.stringify([years, groups, actors, tags]);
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

    function stopGalMetaPoll() {
      if (galMetaPollTimer) { clearTimeout(galMetaPollTimer); galMetaPollTimer = null; }
    }
    function scheduleGalMetaPoll() {
      if (galMetaPollTimer) return;
      galMetaPollTimer = setTimeout(async () => {
        galMetaPollTimer = null;
        if (document.hidden) { scheduleGalMetaPoll(); return; }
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
      tr.append(bindBtn, refBtn);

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

      const tags = Array.isArray(m.tags) ? m.tags : [];
      if (tags.length) {
        const tagsRow = document.createElement("div");
        tagsRow.className = "gal-tags";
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
        p.textContent = "加载媒体库失败（请先保存有效 API Token）：" + (e.message || e);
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
    $("plCleanMode").onchange = syncCronInputs;

    function renderRetention(ret) {
      if (!ret) return;
      $("plCleanMode").value = ret.enabled ? (ret.mode || "daily") : "off";
      $("plKeepDays").value = ret.keepDays ?? 30;
      $("plCronExpr").value = ret.cronExpr || "0 4 * * *";
      syncCronInputs();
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
        const nextKeys = items.map((it) => it.workKey + "|" + (it.coverUrl || ""));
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
              left.className = "row";
              const codeEl = document.createElement("span");
              codeEl.className = "mono";
              codeEl.style.fontWeight = "700";
              codeEl.style.color = "var(--fg-strong)";
              codeEl.textContent = it.code || it.workKey;
              const stPill = document.createElement("span");
              stPill.className = "pill " + (it.status === "completed" ? "ok" : it.status === "quick_preview" ? "warn" : "");
              stPill.textContent = PL_STATUS_LABELS[it.status] || it.status;
              const nameEl = document.createElement("span");
              nameEl.className = "sub";
              nameEl.textContent = it.title || it.fileName || "";
              left.append(codeEl, stPill, nameEl);

              const right = document.createElement("div");
              right.className = "row";
              let resumeLabel = null;
              let isCopy = false;
              if (it.sourceUrl && /^https?:\/\//i.test(it.sourceUrl)) {
                const isVr = VR_CODE_RE.test(it.code || "");
                const mode = effectiveScheme(isVr);
                if (mode === "copy") {
                  isCopy = true;
                  const cpBtn = document.createElement("button");
                  cpBtn.type = "button";
                  cpBtn.className = "btn btn-sm btn-primary";
                  cpBtn.textContent = "复制续播链 (" + fmtDurationSec(it.positionSec) + ")";
                  cpBtn.onclick = () => copyText(it.sourceUrl, "已复制 " + (it.code || it.workKey) + " 播放链接");
                  resumeLabel = cpBtn;
                  right.append(cpBtn);
                } else {
                  const a = document.createElement("a");
                  a.className = "btn btn-sm btn-primary";
                  a.href = buildPlayerHref(it.sourceUrl, isVr);
                  a.textContent = "▶ 续播 (" + fmtDurationSec(it.positionSec) + ")";
                  resumeLabel = a;
                  right.append(a);
                }
              }
              const del = document.createElement("button");
              del.type = "button";
              del.className = "btn btn-sm";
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
        renderRetention(res.retention);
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
        closePlaylogSSE();
      } else {
        loadHealth();
        if (currentSection === "playlog") { loadPlaylog(); connectPlaylogSSE(); }
      }
    });

    $("saveTokenBtn").onclick = () => {
      token = $("tokenInput").value.trim();
      localStorage.setItem(TOKEN_KEY, token);
      toast("Token 已保存");
      loadAuth();
      if (currentSection === "settings" || currentSection === "trailers") { loadSettings(); if (currentSection === "settings") loadActors(); }
      if (currentSection === "library") loadItems();
      if (currentSection === "gallery") loadGallery();
      if (currentSection === "playlog") { loadPlaylog(); connectPlaylogSSE(); }
      connectSSE();
    };
    $("refreshAuthBtn").onclick = () => { loadAuth(); loadHealth(); };

    window.addEventListener("beforeunload", () => {
      if (sse) sse.close();
      closePlaylogSSE();
      stopGalMetaPoll();
      if (healthPollTimer) clearTimeout(healthPollTimer);
      if (sseHealthSyncTimer) clearTimeout(sseHealthSyncTimer);
    });
    const initHash = (location.hash || "").replace(/^#/, "");
    loadHealth().then(() => {
      if (SECTION_TITLES[initHash]) {
        switchSection(initHash);
      } else {
        loadAuth();
      }
      if (SECTION_TITLES[initHash] && initHash !== "overview") loadAuth();
      connectSSE();
      scheduleHealthPoll();
    });
  </script>
</body>
</html>`
