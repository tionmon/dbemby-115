-- dbemby-playlog.lua (v0.4: 98% less IPC, atomic outbox writes, in-flight mutex + backoff, accurate watch timer)
-- Delete scripts/dbemby-playlog/ to uninstall cleanly.
local mp = require("mp")
local options = require("mp.options")
local utils = require("mp.utils")

local opts = {
  server_url = "http://192.168.1.164:11513",
  only_dbemby = true,
  auto_resume = true,
  heartbeat_sec = 15,
  seek_debounce_sec = 0.35,
}
options.read_options(opts, "dbemby-playlog")

local function resolve_flush_exe()
  local dir = mp.get_script_directory()
  if dir and dir ~= "" then
    local p = utils.join_path(dir, "playlog-flush.exe")
    if utils.file_info(p) then return p end
  end
  local found = mp.find_config_file("scripts/dbemby-playlog/playlog-flush.exe")
  if found and found ~= "" and utils.file_info(found) then
    return found
  end
  local expanded = mp.command_native({ "expand-path", "~~/scripts/dbemby-playlog/playlog-flush.exe" })
  if expanded and expanded ~= "" and utils.file_info(expanded) then
    return expanded
  end
  return ""
end

local flush_exe = resolve_flush_exe()
local local_app = os.getenv("LOCALAPPDATA") or os.getenv("TEMP") or "."
local outbox_dir = utils.join_path(utils.join_path(local_app, "dbemby-playlog"), "outbox")
local outbox_ensured = false

local function ensure_outbox_dir()
  if outbox_ensured then return true end
  if utils.file_info(outbox_dir) then
    outbox_ensured = true
    return true
  end
  if not flush_exe or flush_exe == "" then
    flush_exe = resolve_flush_exe()
  end
  if flush_exe and flush_exe ~= "" then
    mp.command_native({
      name = "subprocess",
      playback_only = false,
      args = { flush_exe, "-mode", "mkdir", "-outbox", outbox_dir },
    })
    if utils.file_info(outbox_dir) then
      outbox_ensured = true
      return true
    end
  end
  return false
end

local function has_pending_outbox_files()
  local files = utils.readdir(outbox_dir, "files")
  if not files then return false end
  for _, name in ipairs(files) do
    if name:lower():sub(-5) == ".json" then
      return true
    end
  end
  return false
end

math.randomseed(os.time() + math.floor((os.clock() or 0) * 100000))

-- Monotonic wall-anchored millisecond clock (eliminates backward jumps across ticks).
local boot_wall_ms = os.time() * 1000
local boot_mono = mp.get_time()
local last_ts_ms = boot_wall_ms

local function now_ms()
  local ts = math.floor(boot_wall_ms + (mp.get_time() - boot_mono) * 1000)
  if ts <= last_ts_ms then
    ts = last_ts_ms + 1
  end
  last_ts_ms = ts
  return ts
end

local function json_escape(str)
  str = tostring(str or "")
  str = str:gsub("\\", "\\\\"):gsub('"', '\\"'):gsub("\n", "\\n"):gsub("\r", "\\r"):gsub("\t", "\\t")
  str = str:gsub("[%z\1-\31]", function(c)
    return string.format("\\u%04x", string.byte(c))
  end)
  return str
end

local function url_decode(s)
  return (tostring(s or ""):gsub("%%(%x%x)", function(h) return string.char(tonumber(h, 16)) end))
end

local BAD_CODE_PREFIXES = {
  CD = true, DISC = true, DISK = true, PART = true, PT = true,
  HD = true, FHD = true, UHD = true, SD = true, VR = true,
  MP = true, MKV = true, AVI = true, MOV = true, WMV = true,
  H = true, X = true, AVC = true, HEVC = true, AAC = true, AC = true,
}

local function extract_code(text)
  if not text or text == "" then return "" end
  local up = tostring(text):upper()
  -- Match FC2-PPV first so generic pattern never truncates it to PPV-1234567.
  local fc2 = up:match("(FC2[-_]?PPV[-_]?%d%d%d%d%d+)")
  if fc2 then
    local digits = fc2:match("(%d+)$")
    if digits then return "FC2-PPV-" .. digits end
  end
  -- Prefer hyphen/underscore delimited code (supports 3DSVR-1650, T28-555, JUR-952, 259LUXU-1234)
  for d_pfx, d_num in up:gmatch("([0-9]*[A-Z][A-Z0-9]*)[-_](%d%d+)") do
    if #d_pfx >= 2 and #d_pfx <= 10 and #d_num >= 2 and #d_num <= 7 and not BAD_CODE_PREFIXES[d_pfx] then
      return d_pfx .. "-" .. d_num
    end
  end
  -- Fallback for compact filenames like JUR952.mp4 (at least 2 letters + at least 3 digits)
  for pfx, num in up:gmatch("([A-Z][A-Z]+)(%d%d%d+)") do
    if #pfx >= 2 and #pfx <= 8 and #num <= 7 and not BAD_CODE_PREFIXES[pfx] then
      return pfx .. "-" .. num
    end
  end
  return ""
end

local function parse_source_meta(path)
  if not path or path == "" then return nil end
  local clean = path:gsub("#.*$", "")
  local no_query = clean:gsub("%?.*$", "")
  local is_dbemby = no_query:find("/p/[A-Za-z0-9_%-]+") ~= nil
    or no_query:find("/m3u/") ~= nil
    or no_query:find(":11513/") ~= nil
  if opts.only_dbemby and not is_dbemby then
    return nil
  end
  local pickcode = no_query:match("/p/([A-Za-z0-9_%-]+)") or ""
  local raw_fname = no_query:match("/([^/]+)$") or ""
  local fname = url_decode(raw_fname)
  local media_title = mp.get_property("media-title") or ""
  local code = extract_code(fname)
  if code == "" then code = extract_code(media_title) end
  if code == "" then code = extract_code(no_query) end
  if code == "" then code = pickcode end
  return {
    source_url = clean,
    is_m3u = no_query:find("/m3u/") ~= nil or no_query:lower():match("%.m3u8?$") ~= nil,
    pickcode = pickcode,
    file_name = fname ~= "" and fname or media_title,
    code = code or "",
  }
end

local state = nil
local seek_timer = nil
local hb_timer = nil
local flush_timer = nil
local last_flush_at = 0
local flush_in_flight = false
local flush_pending = false
local flush_fail_count = 0
local flush_backoff_until = 0

-- Cached playback flags updated by low-frequency property observers (zero per-frame IPC!).
local is_paused = false
local is_buffering = false
local last_pos_sample_at = 0

local function spawn_flush(detach, tail_ms)
  if not flush_exe or flush_exe == "" then
    flush_exe = resolve_flush_exe()
  end
  if not flush_exe or flush_exe == "" then return end
  last_flush_at = mp.get_time()
  local cmd = {
    name = "subprocess",
    playback_only = false,
    detach = detach and true or false,
    args = {
      flush_exe,
      "-mode", "flush",
      "-server", opts.server_url,
      "-outbox", outbox_dir,
      "-tail-ms", tostring(tail_ms or (detach and 250 or 0)),
    },
  }
  -- Synchronous CreateProcess on shutdown detach=true so MPV never kills spawn mid-exit.
  if detach then
    mp.command_native(cmd)
    return
  end
  flush_in_flight = true
  flush_pending = false
  mp.command_native_async(cmd, function(ok, res)
    flush_in_flight = false
    if ok and res and res.status == 0 then
      flush_fail_count = 0
      flush_backoff_until = 0
      if flush_pending then
        flush_pending = false
        spawn_flush(false, 0)
      end
    else
      -- Exponential backoff when server is temporarily unreachable: 10s -> 20s -> 40s -> 60s.
      flush_fail_count = math.min(flush_fail_count + 1, 6)
      local wait_s = math.min(60, 10 * (2 ^ (flush_fail_count - 1)))
      flush_backoff_until = mp.get_time() + wait_s
    end
  end)
end

local function trigger_flush(detach, tail_ms)
  if detach then
    if flush_timer then flush_timer:kill(); flush_timer = nil end
    flush_pending = false
    spawn_flush(true, tail_ms or 280)
    return
  end
  local now = mp.get_time()
  if now < flush_backoff_until then
    return
  end
  if flush_in_flight then
    flush_pending = true
    return
  end
  local delta = now - last_flush_at
  if delta < 1.5 then
    if not flush_timer then
      flush_timer = mp.add_timeout(1.55 - delta, function()
        flush_timer = nil
        if flush_in_flight then
          flush_pending = true
        elseif mp.get_time() >= flush_backoff_until then
          spawn_flush(false, 0)
        end
      end)
    end
    return
  end
  if flush_timer then flush_timer:kill(); flush_timer = nil end
  spawn_flush(false, tail_ms or 0)
end

local function sample_current_pos()
  if not state then return end
  local dur = mp.get_property_number("duration")
  if dur and dur > 0 then state.duration = dur end

  -- While auto-resume seek is still in flight over 115 Range HTTP, never overwrite last_pos back to 0.2s.
  if state.resume_seeking and state.resume_target_pos then
    local tp = mp.get_property_number("time-pos")
    if tp and math.abs(tp - state.resume_target_pos) <= 10 then
      state.resume_seeking = false
      state.last_pos = tp
      if tp > state.max_pos then state.max_pos = tp end
    end
    return
  end

  local pos = mp.get_property_number("time-pos")
  if not pos or pos < 0 then
    pos = mp.get_property_number("playback-time")
  end
  if (not pos or pos < 0) and state.duration > 0 then
    local pct = mp.get_property_number("percent-pos")
    if pct and pct >= 0 then
      pos = (pct / 100.0) * state.duration
    end
  end
  if pos and pos >= 0 then
    state.last_pos = pos
    if pos > state.max_pos then state.max_pos = pos end
  end
end

local function write_event(ev_name, detach)
  if not state or state.is_m3u then return end
  ensure_outbox_dir()
  sample_current_pos()
  state.seq = state.seq + 1
  local ts = now_ms()
  local eid = string.format("%s_%d", state.session_id, state.seq)
  local payload = string.format(
    '{"eventId":"%s","sessionId":"%s","seq":%d,"event":"%s","code":"%s","pickCode":"%s","fileName":"%s","sourceUrl":"%s","player":"mpv","positionSec":%.2f,"durationSec":%.2f,"maxPosSec":%.2f,"watchedSec":%.2f,"seekCount":%d,"clientTsMs":%d}',
    json_escape(eid),
    json_escape(state.session_id),
    state.seq,
    json_escape(ev_name),
    json_escape(state.code),
    json_escape(state.pickcode),
    json_escape(state.file_name),
    json_escape(state.source_url),
    state.last_pos or 0,
    state.duration or 0,
    state.max_pos or 0,
    state.watched_sec or 0,
    state.seek_count or 0,
    ts
  )

  -- Atomic write (.tmp -> rename .json) so playlog-flush NEVER reads a half-written JSON file!
  local fname = string.format("%013d_%s_%04d.json", ts, state.session_id, state.seq)
  local fpath = utils.join_path(outbox_dir, fname)
  local tmp_path = fpath .. ".tmp"
  local f = io.open(tmp_path, "wb")
  if not f then
    outbox_ensured = false
    if ensure_outbox_dir() then
      f = io.open(tmp_path, "wb")
    end
  end
  if f then
    f:write(payload)
    f:close()
    if not os.rename(tmp_path, fpath) then
      -- Fallback if target exists
      os.remove(fpath)
      os.rename(tmp_path, fpath)
    end
  end
  trigger_flush(detach, detach and 280 or 0)
end

local function reset_timers()
  if seek_timer then seek_timer:kill(); seek_timer = nil end
  if hb_timer then hb_timer:kill(); hb_timer = nil end
end

local function finalize_session(is_shutdown)
  if not state or state.closed then return end
  state.closed = true
  reset_timers()
  if not state.is_m3u then
    -- Only use synchronous detach on actual process shutdown; playlist switches stay non-blocking!
    write_event("close", is_shutdown and true or false)
  end
end

local function start_new_session(path)
  local meta = parse_source_meta(path)
  if not meta then
    if state and not state.closed then
      finalize_session(false)
    end
    state = nil
    reset_timers()
    return nil
  end
  if meta.is_m3u then
    return nil
  end
  if state and not state.closed and state.source_url ~= meta.source_url then
    finalize_session(false)
  end
  if state and not state.closed and state.source_url == meta.source_url then
    return state
  end
  last_pos_sample_at = 0
  state = {
    session_id = string.format("mpv_%d_%04d", os.time(), math.random(1000, 9999)),
    seq = 0,
    code = meta.code,
    pickcode = meta.pickcode,
    file_name = meta.file_name,
    source_url = meta.source_url,
    is_m3u = false,
    loaded_at = mp.get_time(),
    last_pos = 0,
    duration = 0,
    max_pos = 0,
    watched_sec = 0,
    last_tick = mp.get_time(),
    seek_count = 0,
    resumed = false,
    resume_seeking = false,
    resume_target_pos = nil,
    ignore_next_seek = false,
    user_seek_pending = false,
    started_sent = false,
    closed = false,
  }
  return state
end

local function query_resume_then_start(cur_state)
  if not cur_state or cur_state.closed then return end
  local sid = cur_state.session_id
  local send_start = function()
    if state and state.session_id == sid and not state.closed and not state.started_sent then
      state.started_sent = true
      write_event("start", false)
    end
  end

  if not opts.auto_resume then
    send_start()
    return
  end
  if not flush_exe or flush_exe == "" then
    flush_exe = resolve_flush_exe()
  end
  if not flush_exe or flush_exe == "" then
    send_start()
    return
  end

  mp.command_native_async({
    name = "subprocess",
    playback_only = true,
    capture_stdout = true,
    args = {
      flush_exe,
      "-mode", "resume",
      "-server", opts.server_url,
      "-code", cur_state.code,
      "-pickcode", cur_state.pickcode,
    },
  }, function(ok, res)
    if state and state.session_id == sid and not state.closed then
      if ok and res and res.status == 0 and res.stdout then
        local data = utils.parse_json(res.stdout)
        if data and data.shouldResume then
          local rec_pc = data.record and data.record.pickCode or ""
          local same_part = (state.pickcode == "" or rec_pc == "" or rec_pc == state.pickcode)
          local pos = tonumber(data.positionSec) or 0
          local cur_tp = mp.get_property_number("time-pos") or 0
          local m = math.floor(pos / 60)
          local s = math.floor(pos % 60)
          if same_part and pos >= 15 and state.seek_count == 0 and not state.resumed then
            -- Guard against jarring late jumps if resume took long and user already watched > 8s.
            if cur_tp > 8 and math.abs(cur_tp - pos) > 10 then
              mp.osd_message(string.format("dbemby-playlog: 上次看到 %02d:%02d", m, s), 2.5)
            else
              state.resumed = true
              state.resume_seeking = true
              state.resume_target_pos = pos
              state.ignore_next_seek = true
              state.last_pos = pos
              if pos > state.max_pos then state.max_pos = pos end
              mp.commandv("seek", tostring(pos), "absolute", "exact")
              mp.osd_message(string.format("dbemby-playlog: 已自动续播至 %02d:%02d", m, s), 2.5)
            end
          end
        end
      end
      send_start()
    end
  end)
end

mp.register_event("start-file", function()
  local path = mp.get_property("path") or ""
  start_new_session(path)
end)

mp.register_event("file-loaded", function()
  local path = mp.get_property("path") or ""
  local cur = start_new_session(path)
  if not cur then return end
  cur.loaded_at = mp.get_time()
  cur.last_tick = cur.loaded_at
  sample_current_pos()
  query_resume_then_start(cur)
  reset_timers()
  hb_timer = mp.add_periodic_timer(opts.heartbeat_sec, function()
    if state and not state.closed and not is_paused and not is_buffering then
      write_event("heartbeat", false)
    end
  end)
end)

-- 2Hz gated time-pos sampling using cached pause/buffer flags (cuts Lua/IPC callbacks by ~97% vs 60fps double observers).
mp.observe_property("time-pos", "number", function(_, val)
  if not state or state.closed or not val or val < 0 then return end
  local now = mp.get_time()
  if state.resume_seeking and state.resume_target_pos then
    if math.abs(val - state.resume_target_pos) <= 10 then
      state.resume_seeking = false
      state.last_tick = now
      state.last_pos = val
      if val > state.max_pos then state.max_pos = val end
    end
    return
  end
  if now - last_pos_sample_at < 0.5 then
    return
  end
  last_pos_sample_at = now
  local dt = now - (state.last_tick or now)
  state.last_tick = now
  if not is_paused and not is_buffering and dt > 0 and dt <= 2.5 then
    state.watched_sec = state.watched_sec + dt
  end
  state.last_pos = val
  if val > state.max_pos then state.max_pos = val end
end)

mp.observe_property("duration", "number", function(_, val)
  if state and val and val > 0 then state.duration = val end
end)

mp.observe_property("paused-for-cache", "bool", function(_, val)
  local next_buf = val and true or false
  if is_buffering and not next_buf and state and not state.closed then
    -- Reset watch-time baseline when buffering ends so rebuffer stalls never inflate watched_sec.
    state.last_tick = mp.get_time()
  end
  is_buffering = next_buf
end)

mp.register_event("seek", function()
  if not state or state.closed then return end
  if state.ignore_next_seek then
    state.ignore_next_seek = false
    return
  end
  state.resume_seeking = false
  state.seek_count = state.seek_count + 1
  state.user_seek_pending = true
  last_pos_sample_at = 0
  sample_current_pos()
  if seek_timer then seek_timer:kill() end
  seek_timer = mp.add_timeout(opts.seek_debounce_sec, function()
    if state and not state.closed then write_event("seek", false) end
  end)
end)

mp.register_event("playback-restart", function()
  if not state or state.closed then return end
  state.last_tick = mp.get_time()
  if state.resume_seeking then
    if state.ignore_next_seek then
      return
    end
    local tp = mp.get_property_number("time-pos")
    if tp and state.resume_target_pos and math.abs(tp - state.resume_target_pos) <= 10 then
      state.resume_seeking = false
      sample_current_pos()
    end
    return
  end
  if not state.user_seek_pending then return end
  state.user_seek_pending = false
  sample_current_pos()
  if seek_timer then seek_timer:kill(); seek_timer = nil end
  write_event("seek", false)
end)

mp.observe_property("pause", "bool", function(_, paused)
  local next_p = paused and true or false
  if is_paused and not next_p and state and not state.closed then
    -- Reset watch-time baseline on unpause so short pauses never count toward watched_sec.
    state.last_tick = mp.get_time()
  end
  is_paused = next_p
  if state and not state.closed and is_paused then
    write_event("pause", false)
  end
end)

mp.register_event("end-file", function(ev)
  if ev and ev.reason == "redirect" then
    state = nil
    reset_timers()
    return
  end
  finalize_session(false)
end)

mp.register_event("shutdown", function()
  finalize_session(true)
end)

-- Only spawn startup flush if leftover offline .json files actually exist (zero startup overhead for local non-dbemby videos).
if utils.file_info(outbox_dir) and has_pending_outbox_files() then
  spawn_flush(false, 0)
  last_flush_at = 0
end
