package main

// 遠隔の操作の口（/api/remote/*）。新しく足した口は token が必須（ペアの開始・取り消しは画面からの同じ origin だけ。remote_auth.go）。

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

func (m *manager) registerRemote(mux *http.ServeMux) {
	g := func(h http.HandlerFunc) http.HandlerFunc { return remoteGate(false, h) }
	mux.HandleFunc("/api/remote/enabled", remoteGate(true, m.handleRemoteEnabled))
	mux.HandleFunc("/api/remote/pair/start", g(m.handleRemotePairStart))
	mux.HandleFunc("/api/remote/pair", g(m.handleRemotePair))
	mux.HandleFunc("/api/remote/tokens", g(m.handleRemoteTokens))
	mux.HandleFunc("/api/remote/tokens/revoke", g(m.handleRemoteTokenRevoke))
	mux.HandleFunc("/api/remote/load/settings", g(m.handleRemoteLoadSettings))
	mux.HandleFunc("/api/remote/update", g(m.handleRemoteUpdate))
	mux.HandleFunc("/api/remote/load", g(requireToken(scopeRead, m.handleRemoteLoad)))
	mux.HandleFunc("/api/remote/export", g(requireToken(scopeRead, m.handleRemoteExport)))
	m.registerBench(mux)
}

// handleRemoteUpdate: GET は read、POST は update の権限の token だけ。
func (m *manager) handleRemoteUpdate(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		requireToken(scopeRead, m.handleRemoteUpdateGet)(w, r)
	case http.MethodPost:
		requireToken(scopeUpdate, m.handleRemoteUpdatePost)(w, r)
	default:
		w.Header().Set("Allow", "GET, POST")
		w.WriteHeader(http.StatusMethodNotAllowed)
	}
}

// GET /api/remote/load?since=<unix秒>&limit=: since より後の点（古い順）。差分の取り込み用。
func (m *manager) handleRemoteLoad(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	since, _ := strconv.ParseInt(r.URL.Query().Get("since"), 10, 64)
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	rows, more := remoteLoad.feed(since, limit)
	latest := since
	if len(rows) > 0 {
		latest = rows[len(rows)-1].T
	}
	if rows == nil {
		rows = []loadSample{}
	}
	writeJSON(w, map[string]any{"samples": rows, "latest": latest, "has_more": more, "interval": int(loadSampleEvery.Seconds()), "now": time.Now().Unix(), "recorder": remoteLoad.status()})
}

// 設定の書き出しから外す鍵（名前に含まれる語）。QnapAssistant の設定に鍵は無い（OpenRouter の鍵は別の場所）が、増えても漏れないようにする。
var exportSecretWords = []string{"KEY", "TOKEN", "SECRET", "PASSWORD", "PASSWD", "AUTH"}

func exportableConfig(c config) map[string]string {
	out := map[string]string{}
	for k, v := range c {
		secret := false
		for _, w := range exportSecretWords {
			if strings.Contains(strings.ToUpper(k), w) {
				secret = true
			}
		}
		if !secret {
			out[k] = v
		}
	}
	return out
}

// GET /api/remote/export: 設定（鍵の類を除く）・モデルの一覧・処理の履歴（中身の無い要約）・負荷の記録の状態・版。
// 会話の本文は QnapAssistant が保存していないので含まれない（プロンプトも出力も、ジョブ ID も出さない）。
func (m *manager) handleRemoteExport(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	cfg, _ := loadConfig(m.configPath)
	cfg = defaults(cfg)
	type model struct {
		Name     string `json:"name"`
		Size     int64  `json:"size"`
		Selected bool   `json:"selected"`
	}
	models := []model{}
	if entries, err := os.ReadDir(cfg["MODEL_DIR"]); err == nil {
		for _, e := range entries {
			if e.IsDir() || !strings.HasSuffix(strings.ToLower(e.Name()), ".gguf") {
				continue
			}
			if info, err := e.Info(); err == nil {
				models = append(models, model{e.Name(), info.Size(), filepath.Join(cfg["MODEL_DIR"], e.Name()) == cfg["MODEL_PATH"]})
			}
		}
	}
	memTotal, memAvail, _ := systemStats()
	enc := json.NewEncoder(w)
	w.Header().Set("Content-Type", "application/json")
	_ = enc.Encode(map[string]any{
		"exported_at": time.Now().Unix(), "version": m.currentQPKGVersion(), "config": exportableConfig(cfg), "models": models,
		"recent_jobs": recentJobs.list(), "load_recorder": remoteLoad.status(),
		"system":  map[string]any{"memory_total_bytes": memTotal, "memory_available_bytes": memAvail},
		"history": map[string]any{"stored": false, "note": "QnapAssistant does not persist conversation text; only content-free job summaries (recent_jobs) are exported."},
	})
}
