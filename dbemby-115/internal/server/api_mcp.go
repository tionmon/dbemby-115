package server

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"

	"dbemby-115/internal/drive"
)

type mcpRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      any             `json:"id"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params"`
}

func (s *Server) handleMCPGet(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":      true,
		"service": "dbemby-115-mcp",
		"version": Version,
	})
}

// handleMCP implements Streamable HTTP MCP compatibility so javdb-helper v0.8.0 works with ZERO changes!
func (s *Server) handleMCP(w http.ResponseWriter, r *http.Request) {
	var req mcpRequest
	if err := readJSONBody(r, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{
			"jsonrpc": "2.0",
			"error":   map[string]any{"code": -32700, "message": "parse error"},
		})
		return
	}
	sid := strings.TrimSpace(r.Header.Get("Mcp-Session-Id"))
	if sid == "" {
		sid = "db115-" + strings.ReplaceAll(uuid.NewString(), "-", "")[:16]
	}
	w.Header().Set("Mcp-Session-Id", sid)

	switch req.Method {
	case "initialize":
		writeJSON(w, http.StatusOK, map[string]any{
			"jsonrpc": "2.0",
			"id":      req.ID,
			"result": map[string]any{
				"protocolVersion": "2025-03-26",
				"capabilities":    map[string]any{"tools": map[string]any{}},
				"serverInfo": map[string]any{
					"name":    "dbemby-115",
					"version": Version,
				},
			},
		})
		return
	case "notifications/initialized":
		w.WriteHeader(http.StatusAccepted)
		return
	case "tools/list":
		names := []string{
			"create_folder_path", "list_files", "list_all_files", "get_folder_tree",
			"get_file_detail", "add_offline_download", "get_offline_tasks",
			"delete_offline_task", "move_files", "rename_file", "batch_rename",
			"delete_files", "get_download_url",
		}
		tools := make([]map[string]any, len(names))
		for i, n := range names {
			tools[i] = map[string]any{"name": n, "description": "dbemby-115 native tool: " + n}
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"jsonrpc": "2.0",
			"id":      req.ID,
			"result":  map[string]any{"tools": tools},
		})
		return
	case "tools/call":
		var params struct {
			Name      string         `json:"name"`
			Arguments map[string]any `json:"arguments"`
		}
		if err := json.Unmarshal(req.Params, &params); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{
				"jsonrpc": "2.0",
				"id":      req.ID,
				"error":   map[string]any{"code": -32602, "message": "invalid params"},
			})
			return
		}
		started := time.Now()
		payload, err := s.dispatchMCPTool(r.Context(), params.Name, params.Arguments)
		elapsedMs := time.Since(started).Milliseconds()
		if err != nil {
			log.Printf("MCP %s | ERR (%dms): %v", params.Name, elapsedMs, err)
			errObj := map[string]any{"state": false, "error": err.Error(), "message": err.Error()}
			if params.Name == "delete_files" {
				errObj["batches"] = []map[string]any{{"batch": 1, "state": false, "error": err.Error()}}
			}
			errText, _ := json.Marshal(errObj)
			writeJSON(w, http.StatusOK, map[string]any{
				"jsonrpc": "2.0",
				"id":      req.ID,
				"result": map[string]any{
					"isError": false,
					"content": []map[string]any{{"type": "text", "text": string(errText)}},
				},
			})
			return
		}
		log.Printf("MCP %s | OK | %dms", params.Name, elapsedMs)
		text, _ := json.Marshal(payload)
		writeJSON(w, http.StatusOK, map[string]any{
			"jsonrpc": "2.0",
			"id":      req.ID,
			"result": map[string]any{
				"content": []map[string]any{{"type": "text", "text": string(text)}},
			},
		})
		return
	default:
		writeJSON(w, http.StatusOK, map[string]any{
			"jsonrpc": "2.0",
			"id":      req.ID,
			"error":   map[string]any{"code": -32601, "message": "method not found: " + req.Method},
		})
	}
}

func (s *Server) dispatchMCPTool(ctx context.Context, name string, args map[string]any) (any, error) {
	if args == nil {
		args = map[string]any{}
	}
	switch name {
	case "create_folder_path":
		pid := argStr(args, "pid", "0")
		p := argStr(args, "path", "")
		cid, err := s.client.CreateFolderPath(ctx, pid, p)
		if err != nil {
			return nil, err
		}
		return map[string]any{"state": true, "cid": cid, "file_id": cid}, nil

	case "list_files":
		cid := argStr(args, "cid", "0")
		offset := argInt(args, "offset", 0)
		limit := argInt(args, "limit", 1000)
		if offset < 0 {
			offset = 0
		}
		if limit <= 0 {
			limit = 1000
		} else if limit > 10000 {
			limit = 10000
		}
		files, err := s.client.ListFiles(ctx, cid)
		if err != nil {
			return nil, err
		}
		if files == nil {
			files = make([]drive.FileItem, 0)
		}
		total := len(files)
		if offset > total {
			offset = total
		}
		end := offset + limit
		if end > total {
			end = total
		}
		return map[string]any{"state": true, "total": total, "files": files[offset:end]}, nil

	case "list_all_files":
		cid := argStr(args, "cid", "0")
		offset := argInt(args, "offset", 0)
		limit := argInt(args, "limit", 1000)
		if offset < 0 {
			offset = 0
		}
		if limit <= 0 {
			limit = 1000
		} else if limit > 10000 {
			limit = 10000
		}
		files, err := s.client.ListAllFiles(ctx, cid)
		if err != nil {
			return nil, err
		}
		if files == nil {
			files = make([]drive.FileItem, 0)
		}
		total := len(files)
		if offset > total {
			offset = total
		}
		end := offset + limit
		if end > total {
			end = total
		}
		return map[string]any{"state": true, "total": total, "files": files[offset:end]}, nil

	case "get_folder_tree":
		cid := argStr(args, "cid", "0")
		depth := argInt(args, "depth", 4)
		tree, err := s.client.GetFolderTree(ctx, cid, depth)
		if err != nil {
			return nil, err
		}
		return map[string]any{"state": true, "data": tree}, nil

	case "get_file_detail":
		fid := argStr(args, "file_id", "")
		detail, err := s.client.GetFileDetail(ctx, fid)
		if err != nil {
			return nil, err
		}
		cat := "1"
		if detail.IsDirectory {
			cat = "0"
		}
		return map[string]any{
			"state":         true,
			"file_id":       detail.FileID,
			"file_name":     detail.FileName,
			"pick_code":     detail.PickCode,
			"file_category": cat,
			"file_count":    detail.FileCount,
			"folder_count":  detail.FolderCount,
			"paths":         detail.Paths,
		}, nil

	case "add_offline_download":
		saveDir := argStr(args, "save_dir_id", "0")
		urls := argStrSlice(args, "urls")
		if len(urls) == 0 {
			if single := argStr(args, "url", ""); single != "" {
				urls = []string{single}
			}
		}
		if len(urls) == 0 {
			return nil, fmt.Errorf("urls 不能为空")
		}
		results := make([]map[string]any, 0, len(urls))
		successCount := 0
		failedCount := 0
		firstHash := ""
		var firstErr error
		for _, u := range urls {
			cleanURL := strings.TrimSpace(u)
			if cleanURL == "" {
				continue
			}
			hash, err := s.client.AddOfflineDownload(ctx, cleanURL, saveDir)
			if err != nil {
				failedCount++
				if firstErr == nil {
					firstErr = err
				}
				results = append(results, map[string]any{"state": false, "error": err.Error(), "url": cleanURL})
				continue
			}
			successCount++
			if firstHash == "" {
				firstHash = hash
			}
			results = append(results, map[string]any{"state": true, "info_hash": hash, "url": cleanURL})
		}
		if successCount == 0 {
			if firstErr != nil {
				return nil, firstErr
			}
			return nil, fmt.Errorf("urls 不能为空")
		}
		return map[string]any{
			"state":     true,
			"success":   successCount,
			"failed":    failedCount,
			"info_hash": firstHash,
			"results":   results,
		}, nil

	case "get_offline_tasks":
		page := argInt(args, "page", 1)
		res, err := s.client.ListOfflineTasks(ctx, page)
		if err != nil {
			return nil, err
		}
		tasks := res.Tasks
		if tasks == nil {
			tasks = make([]drive.OfflineTask, 0)
		}
		return map[string]any{
			"state":      true,
			"total":      res.Total,
			"count":      res.Count,
			"page":       res.Page,
			"page_count": res.PageCount,
			"quota":      res.Quota,
			"tasks":      tasks,
		}, nil

	case "delete_offline_task":
		hash := argStr(args, "info_hash", "")
		delSrc := argBool(args, "del_source_file", false)
		if err := s.client.DeleteOfflineTask(ctx, hash, delSrc); err != nil {
			return nil, err
		}
		return map[string]any{"state": true}, nil

	case "move_files":
		ids := argStrSlice(args, "file_ids")
		toCID := argStr(args, "to_cid", "")
		if err := s.client.MoveFiles(ctx, ids, toCID); err != nil {
			return nil, err
		}
		return map[string]any{"state": true, "moved": len(ids)}, nil

	case "rename_file":
		fid := argStr(args, "file_id", "")
		newName := argStr(args, "name", "")
		if err := s.client.RenameFile(ctx, fid, newName); err != nil {
			return nil, err
		}
		return map[string]any{"state": true}, nil

	case "batch_rename":
		rawMap, ok := args["renames"].(map[string]any)
		if !ok || len(rawMap) == 0 {
			return nil, fmt.Errorf("renames 不能为空")
		}
		renames := make(map[string]string, len(rawMap))
		for k, v := range rawMap {
			fid := strings.TrimSpace(k)
			name, okStr := v.(string)
			name = strings.TrimSpace(name)
			if fid == "" || !okStr || name == "" {
				return nil, fmt.Errorf("renames 包含无效条目（file_id=%q）", k)
			}
			renames[fid] = name
		}
		if err := s.client.BatchRename(ctx, renames); err != nil {
			return nil, err
		}
		return map[string]any{"state": true, "success": len(renames), "failed": 0}, nil

	case "delete_files":
		ids := argStrSlice(args, "file_ids")
		pid := argStr(args, "parent_id", "")
		if err := s.client.DeleteFiles(ctx, ids, pid); err != nil {
			return nil, err
		}
		return map[string]any{
			"state":   true,
			"total":   len(ids),
			"batches": []map[string]any{{"batch": 1, "count": len(ids), "state": true}},
		}, nil

	case "get_download_url":
		pc := argStr(args, "pick_code", "")
		ua := argStr(args, "user_agent", "PotPlayer")
		res, err := s.client.GetDownloadURL(ctx, pc, ua)
		if err != nil {
			return nil, err
		}
		flatHeaders := make(map[string]string)
		for k, v := range res.Headers {
			if len(v) > 0 {
				flatHeaders[k] = v[0]
			}
		}
		return map[string]any{
			"state":     true,
			"url":       res.URL,
			"file_name": res.FileName,
			"file_size": res.FileSize,
			"headers":   flatHeaders,
		}, nil

	default:
		return nil, fmt.Errorf("unknown MCP tool: %s", name)
	}
}

func argStr(args map[string]any, key, def string) string {
	v, ok := args[key]
	if !ok || v == nil {
		return def
	}
	s := strings.TrimSpace(fmt.Sprint(v))
	if s == "" {
		return def
	}
	return s
}

func argInt(args map[string]any, key string, def int) int {
	v, ok := args[key]
	if !ok || v == nil {
		return def
	}
	switch n := v.(type) {
	case float64:
		return int(n)
	case int:
		return n
	default:
		return def
	}
}

func argBool(args map[string]any, key string, def bool) bool {
	v, ok := args[key]
	if !ok || v == nil {
		return def
	}
	if b, ok := v.(bool); ok {
		return b
	}
	return def
}

func argStrSlice(args map[string]any, key string) []string {
	raw, ok := args[key].([]any)
	if !ok {
		return nil
	}
	out := make([]string, 0, len(raw))
	for _, it := range raw {
		if it != nil {
			if s := strings.TrimSpace(fmt.Sprint(it)); s != "" {
				out = append(out, s)
			}
		}
	}
	return out
}
