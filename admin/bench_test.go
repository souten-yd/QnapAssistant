package main

// ベンチマークの口と llama.cpp の速さの設定の試験。
//
// 目的: ①ベンチマークの口は token 不要でも LAN の私的アドレスだけ・遠隔の無効スイッチで閉じる ②仕事は 1 つずつ流れ、流している間は
// ほかの LLM の要求（beginLLMUse）が待たされる ③設定とモデルは一時の上書きだけで、config.env は変わらず、終わるともとへ戻る
// ④結果（秒・読み込みと生成の tok/s・トークン数・答え・端末・メモリ・温度）が記録に残る ⑤不正な要求（種類・件数・モデルの場所・端末）は断る
// ⑥モデルの遠隔取得は Hugging Face の https と SHA-256 が要る ⑦速さの設定が llama-server の引数になる。
// 根拠: 利用者の決定（2026-11-30）「ベンチマークは LAN だけ・鍵なしでよい。更新の口は token のまま」。
// llama-server は python の模擬（引数と本文を記録）。QNAP の実機・外部には触れない。

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const fakeLlamaPy = `import sys,os,json,time
from http.server import BaseHTTPRequestHandler,HTTPServer
a=sys.argv[1:]
port=int(a[a.index('--port')+1])
open(os.environ['FAKE_ARGS_LOG'],'a').write(' '.join(a)+'\n')
class H(BaseHTTPRequestHandler):
    def log_message(self,*x): pass
    def do_GET(self):
        self.send_response(200); self.send_header('Content-Type','application/json'); self.end_headers(); self.wfile.write(b'{"status":"ok"}')
    def do_POST(self):
        n=int(self.headers.get('Content-Length','0')); body=self.rfile.read(n).decode()
        open(os.environ['FAKE_BODY_LOG'],'a').write(body+'\n')
        time.sleep(float(os.environ.get('FAKE_DELAY','0')))
        out={"choices":[{"message":{"content":"ANSWER"}}],"usage":{"prompt_tokens":10,"completion_tokens":5},"timings":{"prompt_n":10,"prompt_per_second":20.5,"predicted_n":5,"predicted_per_second":3.2,"cache_n":0}}
        b=json.dumps(out).encode()
        self.send_response(200); self.send_header('Content-Type','application/json'); self.end_headers(); self.wfile.write(b)
HTTPServer(('127.0.0.1',port),H).serve_forever()
`

func freePort(t *testing.T) string {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return fmt.Sprint(l.Addr().(*net.TCPAddr).Port)
}

func newBenchTestEnv(t *testing.T, delay string) (*manager, *http.ServeMux, string) {
	t.Helper()
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 not available")
	}
	m, mux, dir := newRemoteTestEnv(t)
	benchResultsPath = filepath.Join(dir, "bench-results.json")
	benchHistory = &benchStore{}
	oldLog := llamaLogPath
	llamaLogPath = filepath.Join(dir, "llama.log")
	t.Cleanup(func() { llamaLogPath = oldLog })
	if err := os.MkdirAll(filepath.Join(dir, "bin"), 0755); err != nil {
		t.Fatal(err)
	}
	py := filepath.Join(dir, "fake.py")
	_ = os.WriteFile(py, []byte(fakeLlamaPy), 0644)
	_ = os.WriteFile(filepath.Join(dir, "bin", "llama-server"), []byte("#!/bin/sh\nexec python3 "+py+" \"$@\"\n"), 0755)
	t.Setenv("FAKE_ARGS_LOG", filepath.Join(dir, "args.log"))
	t.Setenv("FAKE_BODY_LOG", filepath.Join(dir, "body.log"))
	t.Setenv("FAKE_DELAY", delay)
	for _, n := range []string{"a.gguf", "b.gguf", "mtp-b.gguf"} {
		_ = os.WriteFile(filepath.Join(dir, n), []byte("GGUFxxxx"), 0644)
	}
	cfg := config{"MODEL_DIR": dir, "MODEL_PATH": filepath.Join(dir, "a.gguf"), "MIN_MODEL_BYTES": "1", "BACKEND_PORT": freePort(t),
		"THREADS": "4", "LLM_DEVICE": "cpu", "LLM_LOAD_TIMEOUT_SECONDS": "60"}
	if err := saveConfig(m.configPath, cfg); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = m.stopBackend() })
	return m, mux, dir
}

func waitBench(t *testing.T, mux http.Handler, id string) benchRecord {
	t.Helper()
	for i := 0; i < 200; i++ {
		rr := do(mux, "GET", "/api/remote/bench/"+id, "", "", nil)
		var rec benchRecord
		if rr.Code == 200 && json.Unmarshal(rr.Body.Bytes(), &rec) == nil && (rec.Status == "done" || rec.Status == "failed" || rec.Status == "cancelled") {
			return rec
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatal("bench did not finish")
	return benchRecord{}
}

func startBench(t *testing.T, mux http.Handler, body string) string {
	t.Helper()
	rr := do(mux, "POST", "/api/remote/bench", "", body, nil)
	if rr.Code != 202 {
		t.Fatalf("start: %d %s", rr.Code, rr.Body)
	}
	var out struct{ ID string }
	_ = json.Unmarshal(rr.Body.Bytes(), &out)
	return out.ID
}

func TestBenchIsLANOnlyAndClosedBySwitchButNeedsNoToken(t *testing.T) {
	_, mux, _ := newBenchTestEnv(t, "0")
	if rr := do(mux, "GET", "/api/remote/bench", "", "", nil); rr.Code != 200 {
		t.Fatalf("LAN without token: %d", rr.Code)
	}
	req := httptest.NewRequest("GET", "/api/remote/bench", nil)
	req.RemoteAddr = "8.8.8.8:1234"
	rr := httptest.NewRecorder()
	mux.ServeHTTP(rr, req)
	if rr.Code != 403 {
		t.Fatalf("internet peer: %d", rr.Code)
	}
	if err := remoteAuthState.setEnabled(false); err != nil {
		t.Fatal(err)
	}
	if rr := do(mux, "GET", "/api/remote/bench", "", "", nil); rr.Code != 403 {
		t.Fatalf("disabled switch: %d", rr.Code)
	}
	if rr := do(mux, "POST", "/api/remote/models/download", "", `{}`, nil); rr.Code != 403 {
		t.Fatalf("disabled switch (download): %d", rr.Code)
	}
}

func TestBenchRunsOneByOneBlocksOthersAndRestores(t *testing.T) {
	m, mux, dir := newBenchTestEnv(t, "0.5")
	before, _ := os.ReadFile(m.configPath)
	body := fmt.Sprintf(`{"label":"t1","model":%q,"settings":{"threads":2,"prompt_cache":false,"device":"cpu","cache_reuse":0,"spec_draft_model":"mtp-b.gguf","spec_draft_n_max":3},
	  "tasks":[{"kind":"short"},{"kind":"summary","title":"T","text":"hello article"},{"kind":"translate","text":"english text"},{"kind":"keywords","text":"x"}]}`, filepath.Join(dir, "b.gguf"))
	id := startBench(t, mux, body)
	if rr := do(mux, "POST", "/api/remote/bench", "", body, nil); rr.Code != 409 {
		t.Fatalf("second bench while running: %d", rr.Code)
	}
	// 流している間、ほかの LLM の要求は待たされる
	time.Sleep(700 * time.Millisecond)
	blocked := make(chan struct{})
	go func() {
		release := m.beginLLMUse()
		release()
		close(blocked)
	}()
	select {
	case <-blocked:
		t.Fatal("another LLM request was not held back while the benchmark ran")
	case <-time.After(300 * time.Millisecond):
	}
	rec := waitBench(t, mux, id)
	select {
	case <-blocked:
	case <-time.After(5 * time.Second):
		t.Fatal("waiting request was not released after the benchmark")
	}
	if rec.Status != "done" || len(rec.Results) != 4 || !rec.Restored {
		t.Fatalf("%+v", rec)
	}
	r := rec.Results[1]
	if !r.OK || r.Answer != "ANSWER" || r.PromptTPS != 20.5 || r.GenTPS != 3.2 || r.PromptTokens != 10 || r.GenTokens != 5 || r.Seconds < 0.4 {
		t.Fatalf("%+v", r)
	}
	if rec.Device != "cpu" || rec.Model != "b.gguf" || rec.Summary == nil || rec.Summary.OKTasks != 4 {
		t.Fatalf("%+v", rec)
	}
	args, _ := os.ReadFile(filepath.Join(dir, "args.log"))
	a := string(args)
	for _, want := range []string{"--model " + filepath.Join(dir, "b.gguf"), "--threads 2 ", "--no-cache-prompt", "--spec-draft-model " + filepath.Join(dir, "mtp-b.gguf"), "--spec-type draft-mtp", "--spec-draft-n-max 3"} {
		if !strings.Contains(a, want) {
			t.Fatalf("missing %q in %q", want, a)
		}
	}
	bodies, _ := os.ReadFile(filepath.Join(dir, "body.log"))
	if !strings.Contains(string(bodies), `"enable_thinking":false`) || !strings.Contains(string(bodies), `"reasoning_format":"none"`) || !strings.Contains(string(bodies), `"temperature":0`) {
		t.Fatalf("thinking is not switched off: %s", bodies)
	}
	after, _ := os.ReadFile(m.configPath)
	if string(before) != string(after) {
		t.Fatal("config.env changed during the benchmark")
	}
	if m.benchOverride != nil || m.currentBench() != nil || m.backendRunningLocked() {
		t.Fatal("override or backend left behind")
	}
	rr := do(mux, "GET", "/api/remote/bench", "", "", nil)
	var list struct{ Runs []benchRecord }
	_ = json.Unmarshal(rr.Body.Bytes(), &list)
	if len(list.Runs) != 1 || list.Runs[0].ID != id {
		t.Fatalf("record not listed: %s", rr.Body)
	}
	if _, err := os.Stat(benchResultsPath); err != nil {
		t.Fatal("record not written")
	}
}

func TestBenchRestoresRunningModel(t *testing.T) {
	m, mux, dir := newBenchTestEnv(t, "0")
	if err := m.ensureReady(context.Background()); err != nil {
		t.Fatal(err)
	}
	id := startBench(t, mux, fmt.Sprintf(`{"model":%q,"tasks":[{"kind":"short"}]}`, filepath.Join(dir, "b.gguf")))
	rec := waitBench(t, mux, id)
	if rec.Status != "done" || !rec.Restored {
		t.Fatalf("%+v", rec)
	}
	if !m.backendRunningLocked() {
		t.Fatal("original model was not started again")
	}
	args, _ := os.ReadFile(filepath.Join(dir, "args.log"))
	lines := strings.Split(strings.TrimSpace(string(args)), "\n")
	if len(lines) != 3 || !strings.Contains(lines[0], "a.gguf") || !strings.Contains(lines[1], "b.gguf") || !strings.Contains(lines[2], "a.gguf") {
		t.Fatalf("want a, b, a; got %q", lines)
	}
}

func TestBenchRejectsBadRequests(t *testing.T) {
	_, mux, dir := newBenchTestEnv(t, "0")
	many := strings.Repeat(`{"kind":"short"},`, benchMaxTasks) + `{"kind":"short"}`
	for name, body := range map[string]string{
		"kind":      `{"tasks":[{"kind":"nope"}]}`,
		"empty":     `{"tasks":[]}`,
		"text":      `{"tasks":[{"kind":"summary"}]}`,
		"too many":  `{"tasks":[` + many + `]}`,
		"outside":   `{"model":"/etc/passwd.gguf","tasks":[{"kind":"short"}]}`,
		"missing":   fmt.Sprintf(`{"model":%q,"tasks":[{"kind":"short"}]}`, filepath.Join(dir, "none.gguf")),
		"device":    `{"settings":{"device":"tpu"},"tasks":[{"kind":"short"}]}`,
		"threads":   `{"settings":{"threads":0},"tasks":[{"kind":"short"}]}`,
		"draft":     `{"settings":{"spec_draft_model":"../x.gguf"},"tasks":[{"kind":"short"}]}`,
		"not json":  `x`,
		"long text": `{"tasks":[{"kind":"summary","text":"` + strings.Repeat("a", benchMaxTextRunes+1) + `"}]}`,
	} {
		if rr := do(mux, "POST", "/api/remote/bench", "", body, nil); rr.Code != 400 {
			t.Fatalf("%s: %d %s", name, rr.Code, rr.Body)
		}
	}
	if rr := do(mux, "GET", "/api/remote/bench/unknown", "", "", nil); rr.Code != 404 {
		t.Fatalf("unknown id: %d", rr.Code)
	}
}

func TestRemoteModelDownloadNeedsHuggingFaceAndSHA(t *testing.T) {
	_, mux, _ := newBenchTestEnv(t, "0")
	sha := strings.Repeat("a", 64)
	for name, body := range map[string]string{
		"host":  `{"url":"https://example.com/x.gguf","filename":"x.gguf","sha256":"` + sha + `"}`,
		"http":  `{"url":"http://huggingface.co/x/resolve/main/x.gguf","filename":"x.gguf","sha256":"` + sha + `"}`,
		"nosha": `{"url":"https://huggingface.co/x/resolve/main/x.gguf","filename":"x.gguf"}`,
		"name":  `{"url":"https://huggingface.co/x/resolve/main/x.gguf","filename":"../x.gguf","sha256":"` + sha + `"}`,
	} {
		if rr := do(mux, "POST", "/api/remote/models/download", "", body, nil); rr.Code != 400 {
			t.Fatalf("%s: %d %s", name, rr.Code, rr.Body)
		}
	}
	if rr := do(mux, "GET", "/api/remote/models", "", "", nil); rr.Code != 200 {
		t.Fatalf("models list: %d", rr.Code)
	}
}

func TestUpdateAndLoadStillNeedToken(t *testing.T) {
	_, mux, _ := newBenchTestEnv(t, "0")
	for _, ep := range [][2]string{{"POST", "/api/remote/update"}, {"GET", "/api/remote/load"}, {"GET", "/api/remote/export"}} {
		if rr := do(mux, ep[0], ep[1], "", "{}", nil); rr.Code != 401 {
			t.Fatalf("%s %s: %d", ep[0], ep[1], rr.Code)
		}
	}
}

func TestLlamaSpeedArgs(t *testing.T) {
	dir := t.TempDir()
	_ = os.WriteFile(filepath.Join(dir, "mtp.gguf"), []byte("GGUF"), 0644)
	base := config{"MODEL_DIR": dir}
	if a, err := llamaSpeedArgs(defaults(config{"MODEL_DIR": dir})); err != nil || len(a) != 0 {
		t.Fatalf("defaults must add nothing: %v %v", a, err)
	}
	c := defaults(config{"MODEL_DIR": dir, "PROMPT_CACHE": "0", "CACHE_REUSE": "256", "CACHE_RAM": "512", "SPEC_DRAFT_MODEL": "mtp.gguf", "SPEC_DRAFT_N_MAX": "4"})
	a, err := llamaSpeedArgs(c)
	if err != nil {
		t.Fatal(err)
	}
	got := strings.Join(a, " ")
	want := "--no-cache-prompt --cache-ram 512 --spec-draft-model " + filepath.Join(dir, "mtp.gguf") + " --spec-type draft-mtp --spec-draft-n-max 4"
	if got != want {
		t.Fatalf("got %q want %q", got, want)
	}
	c["PROMPT_CACHE"] = "1"
	a, _ = llamaSpeedArgs(c)
	if !strings.Contains(strings.Join(a, " "), "--cache-reuse 256") {
		t.Fatalf("cache-reuse missing: %v", a)
	}
	for _, bad := range []config{{"CACHE_REUSE": "-1"}, {"SPEC_DRAFT_N_MAX": "99"}, {"SPEC_DRAFT_MODEL": "../a.gguf"}, {"PROMPT_CACHE": "maybe"}, {"CACHE_RAM": "x"}} {
		for k, v := range base {
			bad[k] = v
		}
		if _, err := llamaSpeedArgs(defaults(bad)); err == nil {
			t.Fatalf("accepted %v", bad)
		}
	}
	if _, err := llamaSpeedArgs(defaults(config{"MODEL_DIR": dir, "SPEC_DRAFT_MODEL": "absent.gguf"})); err == nil {
		t.Fatal("missing draft model accepted")
	}
}

// 翻訳専用のモデル（PLaMo Translate）には、指示文を付けずに本文だけを送り、target_lang で訳す先を渡す。
// 根拠: 2026-11-30 QNAP の実機で、指示文「次の英語の記事を自然な日本語に翻訳してください」まで訳されて返った。
func TestIsTranslationModel(t *testing.T) {
	cases := map[string]bool{
		"/share/Public/plamo-3-translate-0.8b-Q4_0.gguf": true,
		"/share/Public/PLaMo-3-Translate-2B-Q4_K_M.gguf": true,
		"/share/Public/gemma-4-E2B-it-Q4_0.gguf":         false,
		"/share/Public/plamo-3-instruct.gguf":            false,
	}
	for path, want := range cases {
		if got := isTranslationModel(path); got != want {
			t.Errorf("%s: got %v want %v", path, got, want)
		}
	}
}
