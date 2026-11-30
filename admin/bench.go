package main

// 遠隔のベンチマーク（/api/remote/bench*）。LAN の私的アドレスだけ・遠隔のスイッチで閉じる。token は不要（利用者の決定 2026-11-30。更新・負荷・書き出しは token のまま）。
//
// 流れ: POST で仕事（記事の要約・翻訳・話題の語・短い質問）と llama.cpp の設定を受ける → 1 つずつ流す。流している間は
// ほかの LLM の要求を待たせる（manager.benchMu）。設定とモデルはメモリの上書き（manager.benchOverride）だけで変える。
// config.env には書かないので、途中で落ちても再起動すれば保存済みの設定に戻る。終わったら（失敗・取り消しでも）もとのモデルと設定で
// 立て直す。結果はメモリに持ち、終わったときに 1 度だけ記録（bench-results.json・最大 50 件）へまとめ書きする。
// 記事は呼び手が渡す。QNAP は記事を保存しない（記録には答えを 2000 字までと、仕事の見出し・長さだけを残す）。

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

const (
	benchMaxTasks       = 24
	benchMaxTextRunes   = 8000
	benchMaxTotalRunes  = 60000
	benchMaxTitleRunes  = 200
	benchMaxAnswerRunes = 2000
	benchMaxRecords     = 50
	benchDefaultTokens  = 256
	benchMaxTokens      = 1024
)

var benchResultsPath = "/share/Public/QnapAssistant/bench-results.json"

type benchSettings struct {
	Threads        *int    `json:"threads,omitempty"`
	ThreadsBatch   *int    `json:"threads_batch,omitempty"`
	Context        *int    `json:"context,omitempty"`
	Batch          *int    `json:"batch,omitempty"`
	Ubatch         *int    `json:"ubatch,omitempty"`
	PromptCache    *bool   `json:"prompt_cache,omitempty"`
	CacheReuse     *int    `json:"cache_reuse,omitempty"`
	CacheRAM       *int    `json:"cache_ram,omitempty"`
	Device         string  `json:"device,omitempty"` // auto / cpu / gpu
	GPULayers      string  `json:"gpu_layers,omitempty"`
	Thinking       bool    `json:"thinking"` // false（既定）= 思考を切る
	SpecDraftModel *string `json:"spec_draft_model,omitempty"`
	SpecDraftNMax  *int    `json:"spec_draft_n_max,omitempty"`
}

type benchTaskReq struct {
	ID        string `json:"id"`
	Kind      string `json:"kind"` // short / summary / translate / keywords
	Title     string `json:"title"`
	Text      string `json:"text"`
	MaxTokens int    `json:"max_tokens"`
}

type benchRequest struct {
	Label    string         `json:"label"`
	Model    string         `json:"model"` // MODEL_DIR 直下の .gguf のパス。空なら今のモデル
	Settings benchSettings  `json:"settings"`
	Tasks    []benchTaskReq `json:"tasks"`
}

type benchTaskResult struct {
	ID           string  `json:"id"`
	Kind         string  `json:"kind"`
	Title        string  `json:"title,omitempty"`
	InputChars   int     `json:"input_chars"`
	OK           bool    `json:"ok"`
	Error        string  `json:"error,omitempty"`
	Seconds      float64 `json:"seconds"`
	PromptTokens int     `json:"prompt_tokens"`
	PromptTPS    float64 `json:"prompt_tps"`
	CachedTokens int     `json:"cached_tokens"`
	GenTokens    int     `json:"gen_tokens"`
	GenTPS       float64 `json:"gen_tps"`
	Answer       string  `json:"answer"`
	ServerRSS    int64   `json:"server_rss_peak_bytes"`   // llama-server の VmHWM（ここまでの最大）
	MemAvailMin  int64   `json:"mem_available_min_bytes"` // 仕事の間の MemAvailable の最小
	TempMaxC     float64 `json:"temp_max_c"`
}

type benchSummary struct {
	Tasks      int     `json:"tasks"`
	OKTasks    int     `json:"ok_tasks"`
	Seconds    float64 `json:"seconds"`
	PromptTPS  float64 `json:"prompt_tps"`
	GenTPS     float64 `json:"gen_tps"`
	TempMaxC   float64 `json:"temp_max_c"`
	RSSPeak    int64   `json:"server_rss_peak_bytes"`
	MemAvailMn int64   `json:"mem_available_min_bytes"`
}

type benchRecord struct {
	ID           string            `json:"id"`
	Label        string            `json:"label,omitempty"`
	Status       string            `json:"status"` // queued / waiting / loading / running / restoring / done / failed / cancelled
	Error        string            `json:"error,omitempty"`
	StartedAt    int64             `json:"started_at"`
	FinishedAt   int64             `json:"finished_at,omitempty"`
	Model        string            `json:"model"`
	Device       string            `json:"device,omitempty"` // 実際に使った端末（cpu / gpu）
	DeviceNote   string            `json:"device_note,omitempty"`
	Effective    map[string]string `json:"effective,omitempty"`
	LoadSeconds  float64           `json:"load_seconds"`
	Total        int               `json:"total"`
	Done         int               `json:"done"`
	Current      string            `json:"current,omitempty"`
	Results      []benchTaskResult `json:"results"`
	Summary      *benchSummary     `json:"summary,omitempty"`
	Restored     bool              `json:"restored"`
	RestoreError string            `json:"restore_error,omitempty"`
}

type benchRunState struct {
	mu     sync.Mutex
	rec    benchRecord
	cancel context.CancelFunc
}

func (r *benchRunState) snapshot() benchRecord {
	r.mu.Lock()
	defer r.mu.Unlock()
	c := r.rec
	c.Results = append([]benchTaskResult{}, r.rec.Results...)
	return c
}

func (r *benchRunState) update(f func(*benchRecord)) {
	r.mu.Lock()
	f(&r.rec)
	r.mu.Unlock()
}

// ---- 記録（まとめ書き・上限つき） ----

type benchStore struct {
	mu      sync.Mutex
	loaded  bool
	records []benchRecord // 古い順
}

var benchHistory = &benchStore{}

func (s *benchStore) loadLocked() {
	if s.loaded {
		return
	}
	s.loaded = true
	var file struct {
		Records []benchRecord `json:"records"`
	}
	if b, err := os.ReadFile(benchResultsPath); err == nil && json.Unmarshal(b, &file) == nil {
		s.records = file.Records
	}
}

func (s *benchStore) add(rec benchRecord) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.loadLocked()
	s.records = append(s.records, rec)
	if len(s.records) > benchMaxRecords {
		s.records = s.records[len(s.records)-benchMaxRecords:]
	}
	b, err := json.Marshal(map[string]any{"records": s.records})
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(benchResultsPath), 0755); err != nil {
		return err
	}
	tmp := benchResultsPath + ".tmp"
	if err := os.WriteFile(tmp, b, 0644); err != nil {
		return err
	}
	return os.Rename(tmp, benchResultsPath)
}

// list は新しい順。
func (s *benchStore) list(limit int) []benchRecord {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.loadLocked()
	out := []benchRecord{}
	for i := len(s.records) - 1; i >= 0 && len(out) < limit; i-- {
		out = append(out, s.records[i])
	}
	return out
}

func (s *benchStore) get(id string) (benchRecord, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.loadLocked()
	for _, r := range s.records {
		if r.ID == id {
			return r, true
		}
	}
	return benchRecord{}, false
}

// ---- 他の LLM の要求を待たせる ----

// waitBenchIdle はベンチマークが LLM を持っている間だけ待つ（持っていなければ即戻る）。
func (m *manager) waitBenchIdle() {
	m.benchMu.RLock()
	m.benchMu.RUnlock() //nolint:staticcheck // 待つだけ
}

// ---- 口 ----

func (m *manager) registerBench(mux *http.ServeMux) {
	g := func(h http.HandlerFunc) http.HandlerFunc { return remoteGate(false, h) }
	mux.HandleFunc("/api/remote/bench", g(m.handleBench))
	mux.HandleFunc("/api/remote/bench/", g(m.handleBenchOne))
	mux.HandleFunc("/api/remote/models", g(m.handleModels))
	mux.HandleFunc("/api/remote/models/download", g(m.handleRemoteModelDownload))
}

// methodScoped は方法ごとの振り分け。ベンチマークとモデル取得の口は token 不要（利用者の決定 2026-11-30）:
// 守りは remoteGate（LAN の私的アドレスだけ・遠隔の無効スイッチで閉じる）と、仕事の上限・Hugging Face の URL と SHA-256 の必須。
func methodScoped(get, post, del http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		switch {
		case r.Method == http.MethodGet && get != nil:
			get(w, r)
		case r.Method == http.MethodPost && post != nil:
			post(w, r)
		case r.Method == http.MethodDelete && del != nil:
			del(w, r)
		default:
			w.Header().Set("Allow", "GET, POST, DELETE")
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	}
}

func (m *manager) handleBench(w http.ResponseWriter, r *http.Request) {
	methodScoped(m.handleBenchList, m.handleBenchStart, nil)(w, r)
}

func (m *manager) handleBenchOne(w http.ResponseWriter, r *http.Request) {
	methodScoped(m.handleBenchGet, nil, m.handleBenchCancel)(w, r)
}

func (m *manager) currentBench() *benchRunState {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.benchRun
}

func (m *manager) handleBenchList(w http.ResponseWriter, r *http.Request) {
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	if limit <= 0 || limit > benchMaxRecords {
		limit = 20
	}
	out := map[string]any{"runs": benchHistory.list(limit), "now": time.Now().Unix()}
	if run := m.currentBench(); run != nil {
		cur := run.snapshot()
		out["running"] = cur
	}
	writeJSON(w, out)
}

func (m *manager) handleBenchGet(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimPrefix(r.URL.Path, "/api/remote/bench/")
	if run := m.currentBench(); run != nil {
		if cur := run.snapshot(); cur.ID == id {
			writeJSON(w, cur)
			return
		}
	}
	if rec, ok := benchHistory.get(id); ok {
		writeJSON(w, rec)
		return
	}
	http.Error(w, "unknown bench id", http.StatusNotFound)
}

func (m *manager) handleBenchCancel(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimPrefix(r.URL.Path, "/api/remote/bench/")
	run := m.currentBench()
	if run == nil || run.snapshot().ID != id {
		http.Error(w, "no such running bench", http.StatusNotFound)
		return
	}
	run.cancel()
	writeJSON(w, map[string]any{"ok": true})
}

func newBenchID() string {
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	return "b" + hex.EncodeToString(b)
}

func clampRunes(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	r := []rune(s)
	return string(r[:n])
}

// isTranslationModel は、翻訳専用に作られたモデル（指示文ではなく本文だけを受ける）かをファイル名で判定する。
func isTranslationModel(path string) bool {
	name := strings.ToLower(filepath.Base(path))
	return strings.Contains(name, "plamo") && strings.Contains(name, "translate")
}

func benchPrompt(t benchTaskReq) string {
	body := t.Text
	if t.Title != "" {
		body = "# " + t.Title + "\n" + t.Text
	}
	switch t.Kind {
	case "summary":
		return "次の記事を日本語で3文以内に要約してください。\n\n" + body
	case "translate":
		return "次の英語の記事を自然な日本語に翻訳してください。\n\n" + body
	case "keywords":
		return "次の記事が扱っている話題を表す語を5つ、読点（、）で区切って答えてください。説明は不要です。\n\n" + body
	default:
		if strings.TrimSpace(t.Text) == "" {
			return "日本の首都はどこですか。理由を添えて一文で答えてください。"
		}
		return t.Text
	}
}

// validateBenchRequest は要求を確かめ、一時の上書き設定（キーは config.env の名前）とモデルのパスを返す。
func (m *manager) validateBenchRequest(req *benchRequest) (config, string, string) {
	cfg := m.effectiveConfig()
	if normalizedLLMProvider(cfg) != "local" {
		return nil, "", "benchmark needs LLM_PROVIDER=local"
	}
	if len(req.Tasks) == 0 || len(req.Tasks) > benchMaxTasks {
		return nil, "", fmt.Sprintf("tasks must contain 1..%d items", benchMaxTasks)
	}
	total := 0
	for i := range req.Tasks {
		t := &req.Tasks[i]
		switch t.Kind {
		case "short", "summary", "translate", "keywords":
		default:
			return nil, "", "task kind must be short, summary, translate or keywords"
		}
		if t.Kind != "short" && strings.TrimSpace(t.Text) == "" {
			return nil, "", "task text is required for " + t.Kind
		}
		if utf8.RuneCountInString(t.Text) > benchMaxTextRunes {
			return nil, "", fmt.Sprintf("task text must be at most %d characters", benchMaxTextRunes)
		}
		t.Title = clampRunes(t.Title, benchMaxTitleRunes)
		t.ID = clampRunes(t.ID, 64)
		if t.ID == "" {
			t.ID = strconv.Itoa(i + 1)
		}
		total += utf8.RuneCountInString(t.Text)
		if t.MaxTokens <= 0 {
			t.MaxTokens = benchDefaultTokens
		}
		if t.MaxTokens > benchMaxTokens {
			t.MaxTokens = benchMaxTokens
		}
	}
	if total > benchMaxTotalRunes {
		return nil, "", fmt.Sprintf("total task text must be at most %d characters", benchMaxTotalRunes)
	}
	req.Label = clampRunes(strings.TrimSpace(req.Label), 80)
	over := config{}
	model := cfg["MODEL_PATH"]
	if p := strings.TrimSpace(req.Model); p != "" {
		clean, dir := filepath.Clean(p), filepath.Clean(cfg["MODEL_DIR"])
		if filepath.Dir(clean) != dir || !strings.HasSuffix(strings.ToLower(clean), ".gguf") {
			return nil, "", "model must be a GGUF directly under MODEL_DIR"
		}
		if st, err := os.Stat(clean); err != nil || st.IsDir() {
			return nil, "", "model not found"
		}
		model = clean
		over["MODEL_PATH"] = clean
	}
	s := req.Settings
	setInt := func(key string, v *int, lo, hi int) string {
		if v == nil {
			return ""
		}
		if *v < lo || *v > hi {
			return fmt.Sprintf("%s must be between %d and %d", key, lo, hi)
		}
		over[key] = strconv.Itoa(*v)
		return ""
	}
	for _, c := range []struct {
		k      string
		v      *int
		lo, hi int
	}{{"THREADS", s.Threads, 1, 32}, {"THREADS_BATCH", s.ThreadsBatch, 1, 32}, {"CONTEXT", s.Context, 256, 262144},
		{"BATCH", s.Batch, 16, 8192}, {"UBATCH", s.Ubatch, 16, 8192}, {"CACHE_REUSE", s.CacheReuse, 0, 65536},
		{"CACHE_RAM", s.CacheRAM, -1, 1048576}, {"SPEC_DRAFT_N_MAX", s.SpecDraftNMax, 0, 16}} {
		if msg := setInt(c.k, c.v, c.lo, c.hi); msg != "" {
			return nil, "", msg
		}
	}
	if s.PromptCache != nil {
		if *s.PromptCache {
			over["PROMPT_CACHE"] = "1"
		} else {
			over["PROMPT_CACHE"] = "0"
		}
	}
	if s.Device != "" {
		d := strings.ToLower(s.Device)
		if d != deviceAuto && d != deviceCPU && d != deviceGPU {
			return nil, "", "device must be auto, cpu or gpu"
		}
		over["LLM_DEVICE"] = d
	}
	if s.GPULayers != "" {
		over["GPU_LAYERS"] = s.GPULayers
	}
	if s.SpecDraftModel != nil {
		over["SPEC_DRAFT_MODEL"] = strings.TrimSpace(*s.SpecDraftModel)
	}
	merged := config{}
	for k, v := range cfg {
		merged[k] = v
	}
	for k, v := range over {
		merged[k] = v
	}
	if _, ok := gpuLayersArg(merged); !ok {
		return nil, "", "gpu_layers must be all or a number between 0 and 999"
	}
	if msg := validateSpeedConfig(merged); msg != "" {
		return nil, "", msg
	}
	if p, _ := draftModelPath(merged); p != "" {
		if _, err := os.Stat(p); err != nil {
			return nil, "", "spec_draft_model not found"
		}
	}
	return over, model, ""
}

func (m *manager) handleBenchStart(w http.ResponseWriter, r *http.Request) {
	var req benchRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&req); err != nil {
		http.Error(w, "invalid JSON", http.StatusBadRequest)
		return
	}
	over, model, msg := m.validateBenchRequest(&req)
	if msg != "" {
		http.Error(w, msg, http.StatusBadRequest)
		return
	}
	m.mu.Lock()
	if m.benchRun != nil {
		m.mu.Unlock()
		http.Error(w, "a benchmark is already running", http.StatusConflict)
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	run := &benchRunState{cancel: cancel, rec: benchRecord{ID: newBenchID(), Label: req.Label, Status: "queued", StartedAt: time.Now().Unix(),
		Model: filepath.Base(model), Total: len(req.Tasks), Results: []benchTaskResult{}}}
	m.benchRun = run
	m.mu.Unlock()
	go m.runBench(ctx, run, req, over)
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusAccepted)
	writeJSON(w, map[string]any{"ok": true, "id": run.rec.ID, "total": len(req.Tasks)})
}

// runBench は 1 回のベンチマークの本体。LLM を独り占めし、終わったら（失敗・取り消しでも）もとへ戻す。
func (m *manager) runBench(ctx context.Context, run *benchRunState, req benchRequest, over config) {
	var wasRunning, prevGPUFailed bool
	holding := false
	restore := func() {
		run.update(func(r *benchRecord) { r.Status = "restoring"; r.Current = "" })
		m.mu.Lock()
		m.benchOverride = nil
		if holding && m.activeRequests > 0 {
			m.activeRequests--
		}
		m.gpuFailed = prevGPUFailed
		m.lastUsed = time.Now()
		m.mu.Unlock()
		var rerr error
		if holding {
			_ = m.stopBackend()
			if wasRunning {
				cfg := m.effectiveConfig()
				rc, cancel := context.WithTimeout(context.Background(), time.Duration(llmLoadTimeout(cfg))*time.Second)
				rerr = m.ensureReadyNoGate(rc)
				cancel()
			}
			m.benchMu.Unlock()
		}
		run.update(func(r *benchRecord) {
			r.Restored = rerr == nil
			if rerr != nil {
				r.RestoreError = rerr.Error()
			}
		})
	}
	finish := func(status, errMsg string) {
		restore()
		run.update(func(r *benchRecord) {
			r.Status, r.Error, r.FinishedAt = status, errMsg, time.Now().Unix()
			r.Summary = summarizeBench(r.Results)
		})
		rec := run.snapshot()
		if err := benchHistory.add(rec); err != nil {
			fmt.Fprintf(os.Stderr, "bench: cannot save record: %v\n", err)
		}
		m.mu.Lock()
		m.benchRun = nil
		m.mu.Unlock()
		run.cancel()
	}

	run.update(func(r *benchRecord) { r.Status = "waiting" })
	m.benchMu.Lock() // これ以後、ほかの LLM の要求は beginLLMUse / ensureReady で待つ
	holding = true
	// 進行中の要求が終わるのを待つ
	for deadline := time.Now().Add(10 * time.Minute); ; {
		m.mu.Lock()
		n := m.activeRequests
		m.mu.Unlock()
		if n == 0 {
			break
		}
		if ctx.Err() != nil {
			finish("cancelled", "")
			return
		}
		if time.Now().After(deadline) {
			finish("failed", "other LLM requests did not finish within 10 minutes")
			return
		}
		time.Sleep(500 * time.Millisecond)
	}
	m.mu.Lock()
	wasRunning = m.backendRunningLocked()
	prevGPUFailed = m.gpuFailed
	m.gpuFailed = false
	m.benchOverride = over
	m.activeRequests++ // 自動のアンロードを止める
	m.mu.Unlock()
	_ = m.stopBackend()

	cfg := m.effectiveConfig()
	run.update(func(r *benchRecord) {
		r.Status = "loading"
		r.Effective = effectiveSettings(cfg)
	})
	t0 := time.Now()
	lctx, lcancel := context.WithTimeout(ctx, time.Duration(llmLoadTimeout(cfg))*time.Second)
	err := m.ensureReadyNoGate(lctx)
	lcancel()
	if err != nil {
		if ctx.Err() != nil {
			finish("cancelled", "")
		} else {
			finish("failed", "model start failed: "+err.Error())
		}
		return
	}
	m.mu.Lock()
	dev, note := m.activeDevice, m.activeNote
	m.mu.Unlock()
	run.update(func(r *benchRecord) {
		r.Status, r.Device, r.DeviceNote, r.LoadSeconds = "running", dev, note, rounded(time.Since(t0).Seconds(), 100)
	})
	cacheOn := !offValue(get(cfg, "PROMPT_CACHE", "1"))
	for i, t := range req.Tasks {
		if ctx.Err() != nil {
			finish("cancelled", "")
			return
		}
		run.update(func(r *benchRecord) { r.Current = t.ID })
		res := m.benchOne(ctx, cfg, t, req.Settings.Thinking, cacheOn)
		run.update(func(r *benchRecord) { r.Results = append(r.Results, res); r.Done = i + 1 })
	}
	finish("done", "")
}

func effectiveSettings(cfg config) map[string]string {
	out := map[string]string{}
	for _, k := range []string{"MODEL_PATH", "THREADS", "THREADS_BATCH", "CONTEXT", "BATCH", "UBATCH", "PARALLEL", "LLM_DEVICE", "GPU_LAYERS", "PROMPT_CACHE", "CACHE_REUSE", "CACHE_RAM", "SPEC_DRAFT_MODEL", "SPEC_DRAFT_N_MAX"} {
		v := cfg[k]
		if k == "MODEL_PATH" {
			v = filepath.Base(v)
		}
		out[k] = v
	}
	return out
}

func (m *manager) backendPID() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.cmd != nil && m.cmd.Process != nil {
		return m.cmd.Process.Pid
	}
	return 0
}

// vmHWM は /proc/<pid>/status の VmHWM（バイト）。
func vmHWM(pid int) int64 {
	b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/status")
	if err != nil {
		return 0
	}
	for _, line := range strings.Split(string(b), "\n") {
		if strings.HasPrefix(line, "VmHWM:") {
			f := strings.Fields(line)
			if len(f) >= 2 {
				kb, _ := strconv.ParseInt(f[1], 10, 64)
				return kb * 1024
			}
		}
	}
	return 0
}

type benchTimings struct {
	PromptN      int     `json:"prompt_n"`
	PromptPerSec float64 `json:"prompt_per_second"`
	PredictedN   int     `json:"predicted_n"`
	PredictedPS  float64 `json:"predicted_per_second"`
	CacheN       int     `json:"cache_n"`
}

func (m *manager) benchOne(ctx context.Context, cfg config, t benchTaskReq, thinking, cacheOn bool) benchTaskResult {
	res := benchTaskResult{ID: t.ID, Kind: t.Kind, Title: t.Title, InputChars: utf8.RuneCountInString(t.Text)}
	content := benchPrompt(t)
	dedicated := t.Kind == "translate" && isTranslationModel(cfg["MODEL_PATH"])
	if dedicated {
		// 翻訳専用のモデル（PLaMo Translate など）は、指示文まで訳してしまう。本文だけを送り、
		// 訳す先の言語は chat template の target_lang で渡す（2026-11-30 実機: 指示文が訳されて返っていた）。
		content = t.Text
		if t.Title != "" && strings.TrimSpace(t.Text) == "" {
			content = t.Title
		}
	}
	payload := map[string]any{
		"model": "bench", "messages": []map[string]string{{"role": "user", "content": content}},
		"temperature": 0, "max_tokens": t.MaxTokens, "stream": false, "cache_prompt": cacheOn,
	}
	if !thinking {
		payload["chat_template_kwargs"] = map[string]any{"enable_thinking": false}
		payload["reasoning_format"] = "none"
	}
	if dedicated {
		payload["chat_template_kwargs"] = map[string]any{"target_lang": "ja", "enable_thinking": false}
		payload["stop"] = []string{"<|plamo:tag|>", "<|plamo:bos|>"}
	}
	body, _ := json.Marshal(payload)
	timeout := time.Duration(llmGenerateTimeout(cfg)) * time.Second
	rctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	target := "http://" + net.JoinHostPort("127.0.0.1", cfg["BACKEND_PORT"]) + "/v1/chat/completions"
	hreq, err := http.NewRequestWithContext(rctx, http.MethodPost, target, bytes.NewReader(body))
	if err != nil {
		res.Error = err.Error()
		return res
	}
	hreq.Header.Set("Content-Type", "application/json")

	// 仕事の間、メモリの空きと温度を 0.5 秒ごとに見て最大・最小を残す。
	stop := make(chan struct{})
	done := make(chan struct{})
	res.MemAvailMin = -1
	go func() {
		defer close(done)
		tick := time.NewTicker(500 * time.Millisecond)
		defer tick.Stop()
		sample := func() {
			if _, avail, _ := systemStats(); avail > 0 && (res.MemAvailMin < 0 || avail < res.MemAvailMin) {
				res.MemAvailMin = avail
			}
			if c := readTempC(); c > res.TempMaxC {
				res.TempMaxC = c
			}
		}
		sample()
		for {
			select {
			case <-stop:
				sample()
				return
			case <-tick.C:
				sample()
			}
		}
	}()

	start := time.Now()
	client := &http.Client{Transport: &http.Transport{Proxy: nil, DialContext: (&net.Dialer{Timeout: 10 * time.Second}).DialContext}}
	defer client.CloseIdleConnections()
	resp, err := client.Do(hreq)
	var raw []byte
	if err == nil {
		raw, _ = io.ReadAll(io.LimitReader(resp.Body, 4<<20))
		resp.Body.Close()
	}
	res.Seconds = rounded(time.Since(start).Seconds(), 100)
	close(stop)
	<-done
	if res.MemAvailMin < 0 {
		res.MemAvailMin = 0
	}
	res.ServerRSS = vmHWM(m.backendPID())
	if err != nil {
		res.Error = "request failed: " + err.Error()
		return res
	}
	if resp.StatusCode != http.StatusOK {
		res.Error = fmt.Sprintf("llama-server returned HTTP %d", resp.StatusCode)
		return res
	}
	var out struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
		Usage struct {
			Prompt     int `json:"prompt_tokens"`
			Completion int `json:"completion_tokens"`
		} `json:"usage"`
		Timings benchTimings `json:"timings"`
	}
	if json.Unmarshal(raw, &out) != nil || len(out.Choices) == 0 {
		res.Error = "unexpected llama-server response"
		return res
	}
	res.OK = true
	res.Answer = clampRunes(out.Choices[0].Message.Content, benchMaxAnswerRunes)
	res.PromptTokens, res.GenTokens = out.Timings.PromptN, out.Timings.PredictedN
	res.PromptTPS, res.GenTPS, res.CachedTokens = rounded(out.Timings.PromptPerSec, 100), rounded(out.Timings.PredictedPS, 100), out.Timings.CacheN
	if res.PromptTokens == 0 {
		res.PromptTokens = out.Usage.Prompt - out.Timings.CacheN
	}
	if res.GenTokens == 0 {
		res.GenTokens = out.Usage.Completion
	}
	return res
}

func summarizeBench(rs []benchTaskResult) *benchSummary {
	s := &benchSummary{Tasks: len(rs)}
	var pn, gn int
	var pt, gt float64
	for _, r := range rs {
		s.Seconds += r.Seconds
		if r.TempMaxC > s.TempMaxC {
			s.TempMaxC = r.TempMaxC
		}
		if r.ServerRSS > s.RSSPeak {
			s.RSSPeak = r.ServerRSS
		}
		if r.MemAvailMin > 0 && (s.MemAvailMn == 0 || r.MemAvailMin < s.MemAvailMn) {
			s.MemAvailMn = r.MemAvailMin
		}
		if !r.OK {
			continue
		}
		s.OKTasks++
		if r.PromptTPS > 0 {
			pn += r.PromptTokens
			pt += float64(r.PromptTokens) / r.PromptTPS
		}
		if r.GenTPS > 0 {
			gn += r.GenTokens
			gt += float64(r.GenTokens) / r.GenTPS
		}
	}
	s.Seconds = rounded(s.Seconds, 100)
	if pt > 0 {
		s.PromptTPS = rounded(float64(pn)/pt, 100)
	}
	if gt > 0 {
		s.GenTPS = rounded(float64(gn)/gt, 100)
	}
	return s
}

// ---- 遠隔のモデル取得（token 不要・Hugging Face の URL と SHA-256 が必須） ----

func (m *manager) handleRemoteModelDownload(w http.ResponseWriter, r *http.Request) {
	methodScoped(m.handleModelDownload, m.handleRemoteModelDownloadPost, nil)(w, r)
}

func (m *manager) handleRemoteModelDownloadPost(w http.ResponseWriter, r *http.Request) {
	raw, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		http.Error(w, "invalid download request", http.StatusBadRequest)
		return
	}
	var req struct {
		URL      string `json:"url"`
		Filename string `json:"filename"`
		SHA256   string `json:"sha256"`
	}
	if json.Unmarshal(raw, &req) != nil {
		http.Error(w, "invalid download request", http.StatusBadRequest)
		return
	}
	u, err := url.Parse(strings.TrimSpace(req.URL))
	if err != nil || u.Scheme != "https" || !(strings.EqualFold(u.Hostname(), "huggingface.co") || strings.EqualFold(u.Hostname(), "hf.co")) {
		http.Error(w, "remote model download accepts only https://huggingface.co/ URLs", http.StatusBadRequest)
		return
	}
	if len(strings.TrimSpace(req.SHA256)) != 64 {
		http.Error(w, "sha256 (64 hex characters) is required", http.StatusBadRequest)
		return
	}
	if m.currentBench() != nil {
		http.Error(w, "a benchmark is running; download after it finishes", http.StatusConflict)
		return
	}
	// 検証・開始は画面と同じ処理（.gguf・MODEL_DIR 直下・SHA-256・同時 1 件）。大文字の SHA-256 の key を画面の形に合わせて渡す。
	body, _ := json.Marshal(map[string]string{"URL": req.URL, "Filename": req.Filename, "SHA256": req.SHA256})
	r2 := r.Clone(r.Context())
	r2.Body = io.NopCloser(bytes.NewReader(body))
	m.handleModelDownload(w, r2)
}
