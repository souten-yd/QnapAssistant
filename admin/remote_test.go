package main

// 遠隔の操作（/api/remote/*）の試験。
//
// 目的: ①新しい口は token が無い・違うと 401、権限（read/update）が足りなければ 403 ②ペアリングは番号 1 回きり・期限・総当たりの上限
// ③token はハッシュだけを 0600 で保存し、取り消せる ④更新は決まったリポジトリの Release だけ・SHA-256 が合わなければ何も入れない
// ⑤負荷の記録は「メモリに積む → まとめ書き（選択した間隔か量の上限）」で、保持の日数と MB の上限が効く ⑥書き出しに鍵の類が入らない。
// 根拠: 利用者の決まり（2026-11-30）「新しく足す口は token 必須・今の口は変えない」・QNAP は読み書き最小（まとめ書き・既定 1 時間・量の上限で前倒し）。
// 外への通信は httptest の模擬だけ。QNAP の実機・GitHub には触れない。

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func newRemoteTestEnv(t *testing.T) (*manager, *http.ServeMux, string) {
	t.Helper()
	dir := t.TempDir()
	remoteAuthState = &remoteAuth{lastUsed: map[string]int64{}, path: filepath.Join(dir, "remote.json")}
	remoteLoad = &loadRecorder{dir: filepath.Join(dir, "load"), wakeCh: make(chan struct{}, 1), prevProc: map[int]procPrev{}}
	updateStatePath = filepath.Join(dir, "update-state")
	previousVersionPath = filepath.Join(dir, "prev")
	cfgPath := filepath.Join(dir, "config.env")
	_ = os.WriteFile(cfgPath, []byte("MODEL_DIR="+dir+"\nOPENROUTER_API_KEY=sk-secret\nSOME_TOKEN=abc\n"), 0600)
	m := &manager{qpkgDir: dir, configPath: cfgPath}
	mux := http.NewServeMux()
	m.registerRemote(mux)
	resetUpdateTestGlobals()
	t.Cleanup(resetUpdateTestGlobals)
	return m, mux, dir
}

func do(mux http.Handler, method, path, token string, body string, hdr map[string]string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.RemoteAddr = "192.168.1.20:50000"
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	rr := httptest.NewRecorder()
	mux.ServeHTTP(rr, req)
	return rr
}

func pairToken(t *testing.T, mux http.Handler, scopes string) string {
	t.Helper()
	rr := do(mux, "POST", "/api/remote/pair/start", "", "{}", map[string]string{"Origin": "http://example.com"})
	if rr.Code != 200 {
		t.Fatalf("pair/start: %d %s", rr.Code, rr.Body)
	}
	var s struct{ Code string }
	_ = json.Unmarshal(rr.Body.Bytes(), &s)
	rr = do(mux, "POST", "/api/remote/pair", "", `{"code":"`+s.Code+`","name":"pc","scopes":`+scopes+`}`, nil)
	if rr.Code != 200 {
		t.Fatalf("pair: %d %s", rr.Code, rr.Body)
	}
	var p struct{ Token string }
	_ = json.Unmarshal(rr.Body.Bytes(), &p)
	return p.Token
}

func TestNewEndpointsRequireToken(t *testing.T) {
	_, mux, _ := newRemoteTestEnv(t)
	good := pairToken(t, mux, `["read","update"]`)
	for _, ep := range [][2]string{{"GET", "/api/remote/load"}, {"GET", "/api/remote/export"}, {"GET", "/api/remote/update"}, {"POST", "/api/remote/update"}} {
		for _, tok := range []string{"", "qa_wrong", "not-a-token", good + "x"} {
			if rr := do(mux, ep[0], ep[1], tok, "{}", nil); rr.Code != 401 {
				t.Fatalf("%s %s token=%q: %d, want 401", ep[0], ep[1], tok, rr.Code)
			}
		}
	}
	if rr := do(mux, "GET", "/api/remote/load", good, "", nil); rr.Code != 200 {
		t.Fatalf("valid token: %d %s", rr.Code, rr.Body)
	}
}

func TestExistingPortsStayOpen(t *testing.T) {
	// 今の口は変えない（利用者の決定）。/api/remote 以外は requireToken を通らない。
	src, _ := os.ReadFile("main.go")
	if !strings.Contains(string(src), "m.registerRemote(mux)") || strings.Contains(string(src), "requireToken(") {
		t.Fatal("main.go must only register the new remote routes and must not wrap the existing ones")
	}
}

func TestScopeIsEnforced(t *testing.T) {
	_, mux, _ := newRemoteTestEnv(t)
	ro := pairToken(t, mux, `["read"]`)
	if rr := do(mux, "POST", "/api/remote/update", ro, "{}", map[string]string{"X-Qnap-Update-Confirm": "install"}); rr.Code != 403 {
		t.Fatalf("read-only token must not update: %d", rr.Code)
	}
	if rr := do(mux, "GET", "/api/remote/update", ro, "", nil); rr.Code != 200 {
		t.Fatalf("read-only token can read update status: %d", rr.Code)
	}
}

func TestPairingIsOneShotExpiringAndLimited(t *testing.T) {
	_, mux, dir := newRemoteTestEnv(t)
	// Origin の無い開始（curl など）は断る
	if rr := do(mux, "POST", "/api/remote/pair/start", "", "{}", nil); rr.Code != 403 {
		t.Fatalf("pair/start without Origin: %d", rr.Code)
	}
	if rr := do(mux, "POST", "/api/remote/pair/start", "", "{}", map[string]string{"Origin": "http://evil.example"}); rr.Code != 403 {
		t.Fatalf("cross-origin pair/start: %d", rr.Code)
	}
	tok := pairToken(t, mux, `["read"]`)
	// token の本体はディスクに無く、ファイルは 0600
	b, _ := os.ReadFile(filepath.Join(dir, "remote.json"))
	if bytes.Contains(b, []byte(tok)) || !bytes.Contains(b, []byte(hashToken(tok))) {
		t.Fatal("only the token hash may be stored")
	}
	if st, _ := os.Stat(filepath.Join(dir, "remote.json")); st.Mode().Perm() != 0600 {
		t.Fatalf("mode %v", st.Mode().Perm())
	}
	// 同じ番号は 2 回使えない
	remoteAuthState.mu.Lock()
	remoteAuthState.pairCode = ""
	remoteAuthState.mu.Unlock()
	code, _, _ := remoteAuthState.startPairing()
	if rr := do(mux, "POST", "/api/remote/pair", "", `{"code":"`+code+`","name":"a"}`, nil); rr.Code != 200 {
		t.Fatalf("first use: %d", rr.Code)
	}
	if rr := do(mux, "POST", "/api/remote/pair", "", `{"code":"`+code+`","name":"b"}`, nil); rr.Code != 403 {
		t.Fatalf("second use must fail: %d", rr.Code)
	}
	// 5 回違えたら正しい番号でも無効
	code, _, _ = remoteAuthState.startPairing()
	wrong := "000000"
	if code == wrong {
		wrong = "000001"
	}
	for i := 0; i < pairMaxAttempts; i++ {
		do(mux, "POST", "/api/remote/pair", "", `{"code":"`+wrong+`"}`, nil)
	}
	if rr := do(mux, "POST", "/api/remote/pair", "", `{"code":"`+code+`"}`, nil); rr.Code != 403 {
		t.Fatalf("code must be dead after too many failures: %d", rr.Code)
	}
	// 期限切れ
	code, _, _ = remoteAuthState.startPairing()
	remoteAuthState.mu.Lock()
	remoteAuthState.pairExp = time.Now().Add(-time.Second)
	remoteAuthState.mu.Unlock()
	if rr := do(mux, "POST", "/api/remote/pair", "", `{"code":"`+code+`"}`, nil); rr.Code != 403 {
		t.Fatalf("expired code: %d", rr.Code)
	}
}

func TestRevokeStopsToken(t *testing.T) {
	_, mux, _ := newRemoteTestEnv(t)
	tok := pairToken(t, mux, `["read"]`)
	id := hashToken(tok)[:12]
	if rr := do(mux, "POST", "/api/remote/tokens/revoke", "", `{"id":"`+id+`"}`, map[string]string{"Origin": "http://example.com"}); rr.Code != 200 {
		t.Fatalf("revoke: %d", rr.Code)
	}
	if rr := do(mux, "GET", "/api/remote/load", tok, "", nil); rr.Code != 401 {
		t.Fatalf("revoked token: %d", rr.Code)
	}
	// 一覧に token の本体もハッシュも出ない
	tok2 := pairToken(t, mux, `["read"]`)
	rr := do(mux, "GET", "/api/remote/tokens", "", "", nil)
	if strings.Contains(rr.Body.String(), tok2) || strings.Contains(rr.Body.String(), hashToken(tok2)) {
		t.Fatal("token list leaks secrets")
	}
}

func TestBruteForceIsThrottled(t *testing.T) {
	_, mux, _ := newRemoteTestEnv(t)
	for i := 0; i < authFailPerMin; i++ {
		do(mux, "GET", "/api/remote/load", "qa_guess", "", nil)
	}
	if rr := do(mux, "GET", "/api/remote/load", "qa_guess", "", nil); rr.Code != 429 {
		t.Fatalf("want 429 after repeated failures, got %d", rr.Code)
	}
}

func TestUpdateOnlyFromPinnedRepository(t *testing.T) {
	m, mux, _ := newRemoteTestEnv(t)
	tok := pairToken(t, mux, `["read","update"]`)
	hdr := map[string]string{"X-Qnap-Update-Confirm": "install"}
	// 版の指定は semver だけ（URL・パスは入れられない）
	for _, bad := range []string{"../../evil", "http://evil/x", "1.2", "1.2.3/../../x"} {
		if rr := do(mux, "POST", "/api/remote/update", tok, `{"version":"`+bad+`"}`, hdr); rr.Code != 400 && rr.Code != 503 {
			t.Fatalf("version %q: %d", bad, rr.Code)
		}
		if _, ok := releaseAPIForVersion(bad); ok {
			t.Fatalf("releaseAPIForVersion accepted %q", bad)
		}
	}
	if u, ok := releaseAPIForVersion("v0.5.2"); !ok || u != "https://api.github.com/repos/souten-yd/QnapAssistant/releases/tags/v0.5.2" {
		t.Fatalf("tag api: %q", u)
	}
	// 確認ヘッダが無ければ動かない
	if rr := do(mux, "POST", "/api/remote/update", tok, "{}", nil); rr.Code != 400 {
		t.Fatalf("no confirm header: %d", rr.Code)
	}
	// 別のホストの資産を持つ Release は断る（job を起動しない）
	fake := filepath.Join(t.TempDir(), "qpkg_cli")
	_ = os.WriteFile(fake, []byte("#!/bin/sh\n"), 0755)
	qpkgCLIPath = fake
	t.Cleanup(func() { qpkgCLIPath = "/sbin/qpkg_cli" })
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(githubRelease{TagName: "v9.9.9", Assets: []githubReleaseAsset{
			{Name: "QnapAssistant_9.9.9_x86_64.qpkg", BrowserDownloadURL: "https://evil.example/souten-yd/QnapAssistant/releases/download/v9.9.9/a.qpkg"},
			{Name: "QnapAssistant_9.9.9_x86_64.qpkg.sha256", BrowserDownloadURL: "https://evil.example/x.sha256"},
		}})
	}))
	defer ts.Close()
	updateReleaseAPI = ts.URL + "/repos/souten-yd/QnapAssistant/releases/latest"
	_ = os.WriteFile(filepath.Join(m.qpkgDir, "qpkg.cfg"), []byte("QPKG_VER=\"0.1.0\"\n"), 0644)
	if rr := do(mux, "POST", "/api/remote/update", tok, "{}", hdr); rr.Code != 502 {
		t.Fatalf("foreign asset host must be refused: %d %s", rr.Code, rr.Body)
	}
	if st := readUpdateState(updateStatePath); st.Status != "idle" {
		t.Fatalf("no job may start: %+v", st)
	}
}

func TestUpdateScriptRefusesChecksumMismatch(t *testing.T) {
	// 目的: SHA-256 が合わなければ qpkg_cli を呼ばない（何も入れない）。合えば qpkg_cli を呼ぶ。
	work := t.TempDir()
	pkg := filepath.Join(work, "QnapAssistant_1.0.0_x86_64.qpkg")
	_ = os.WriteFile(pkg, []byte("fake qpkg"), 0644)
	sum := sha256.Sum256([]byte("fake qpkg"))
	marker := filepath.Join(work, "installed")
	cli := filepath.Join(work, "qpkg_cli")
	_ = os.WriteFile(cli, []byte("#!/bin/sh\ncase \"$1\" in -m) echo \"$2\" > "+marker+";; esac\n"), 0755)
	getcfg := filepath.Join(work, "getcfg")
	_ = os.WriteFile(getcfg, []byte("#!/bin/sh\necho 1.0.0\n"), 0755)
	run := func(sha string) (string, string) {
		_ = os.Remove(marker)
		shaFile := pkg + ".sha256"
		_ = os.WriteFile(shaFile, []byte(sha+"  x\n"), 0644)
		state := filepath.Join(work, "state")
		cmd := exec.Command("/bin/sh", "../shared/update-self.sh", "file://"+pkg, "file://"+shaFile, "1.0.0", filepath.Base(pkg), state)
		cmd.Env = append(os.Environ(), "QNAPASSISTANT_DATA_DIR="+filepath.Join(work, "data"), "QNAPASSISTANT_QPKG_CLI="+cli, "QNAPASSISTANT_GETCFG="+getcfg, "QNAPASSISTANT_UPDATE_LOG="+filepath.Join(work, "log"))
		_ = cmd.Run()
		b, _ := os.ReadFile(state)
		return string(b), marker
	}
	st, mk := run(strings.Repeat("0", 64))
	if _, err := os.Stat(mk); err == nil || !strings.Contains(st, "status=failed") || !strings.Contains(st, "SHA-256 mismatch") {
		t.Fatalf("mismatch must fail without installing: state=%q installed=%v", st, err == nil)
	}
	st, mk = run(hex.EncodeToString(sum[:]))
	if _, err := os.Stat(mk); err != nil || !strings.Contains(st, "status=complete") {
		t.Fatalf("matching checksum must install: state=%q", st)
	}
}

// ---- 負荷の記録 ----

func TestLoadRecorderBatchesWrites(t *testing.T) {
	_, _, _ = newRemoteTestEnv(t)
	l := remoteLoad
	for i := 0; i < 5; i++ {
		l.sample()
	}
	if files, _ := filepath.Glob(filepath.Join(l.dir, "*")); len(files) != 0 {
		t.Fatalf("sampling must not touch the disk: %v", files)
	}
	l.mu.Lock()
	l.lastFlush = time.Now()
	n := len(l.pending)
	l.mu.Unlock()
	if n != 5 {
		t.Fatalf("pending=%d", n)
	}
	if l.flushDue(time.Now().Add(59 * time.Minute)) {
		t.Fatal("default interval is 1 hour")
	}
	if !l.flushDue(time.Now().Add(61 * time.Minute)) {
		t.Fatal("must flush after the interval")
	}
	// 間隔は選択制: 範囲外は保存できない
	if err := remoteAuthState.setLoadSettings(remoteLoadSettings{FlushMinutes: 7, KeepDays: 30, MaxMB: 32}); err == nil {
		t.Fatal("arbitrary intervals must be refused")
	}
	if err := remoteAuthState.setLoadSettings(remoteLoadSettings{FlushMinutes: 15, KeepDays: 30, MaxMB: 32}); err != nil {
		t.Fatal(err)
	}
	if !l.flushDue(time.Now().Add(16 * time.Minute)) {
		t.Fatal("15 minute choice")
	}
	// 差分: ディスクに書く前もメモリから返る。書いたあとは重複しない
	rows, _ := l.feed(0, 100)
	if len(rows) != 1 && len(rows) != 5 { // 同じ秒の点は t が重なって 1 点になりうる
		t.Fatalf("feed before flush: %d", len(rows))
	}
	before := len(rows)
	l.flush()
	rows, _ = l.feed(0, 100)
	if len(rows) != before {
		t.Fatalf("feed after flush %d != %d", len(rows), before)
	}
	if files, _ := filepath.Glob(filepath.Join(l.dir, "load-*.jsonl")); len(files) != 1 {
		t.Fatalf("one day file expected: %v", files)
	}
	if rows[0].MemTotal <= 0 || rows[0].Extra["llama"] == nil {
		t.Fatalf("sample content: %+v", rows[0])
	}
	if rr, _ := l.feed(rows[len(rows)-1].T, 100); len(rr) != 0 {
		t.Fatal("since is exclusive")
	}
}

func TestLoadRecorderFlushesEarlyOnSizeLimit(t *testing.T) {
	_, _, _ = newRemoteTestEnv(t)
	l := remoteLoad
	l.mu.Lock()
	l.lastFlush = time.Now()
	for i := 0; i < pendingFlushBytes/approxRowBytes+1; i++ {
		l.pending = append(l.pending, loadSample{T: int64(1000 + i)})
	}
	l.mu.Unlock()
	if !l.flushDue(time.Now()) {
		t.Fatal("size limit must flush before the interval")
	}
}

func TestLoadRetentionDaysAndSize(t *testing.T) {
	_, _, _ = newRemoteTestEnv(t)
	l := remoteLoad
	now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	for d := 0; d < 40; d++ {
		ts := now.AddDate(0, 0, -d).Unix()
		if err := l.appendRows([]loadSample{{T: ts}}); err != nil {
			t.Fatal(err)
		}
	}
	if n := l.retain(30, 32, now); n < 9 {
		t.Fatalf("old days must be removed (removed %d)", n)
	}
	files, _ := filepath.Glob(filepath.Join(l.dir, "load-*.jsonl"))
	if len(files) > 31 {
		t.Fatalf("kept %d files", len(files))
	}
	// 容量の上限: 1MB の枠に 3 日ぶん 600KB ずつ → 古い日から消え、今日は残る
	dir2 := t.TempDir()
	l2 := &loadRecorder{dir: dir2}
	for i := 0; i < 3; i++ {
		_ = os.WriteFile(filepath.Join(dir2, fmt.Sprintf("load-202611%d.jsonl", 28+i)), bytes.Repeat([]byte("x"), 600*1024), 0644)
	}
	l2.retain(30, 1, now)
	left, _ := filepath.Glob(filepath.Join(dir2, "*"))
	if len(left) != 1 || !strings.HasSuffix(left[0], "20261130.jsonl") {
		t.Fatalf("left: %v", left)
	}
}

func TestExportOmitsSecrets(t *testing.T) {
	_, mux, _ := newRemoteTestEnv(t)
	tok := pairToken(t, mux, `["read"]`)
	rr := do(mux, "GET", "/api/remote/export", tok, "", nil)
	if rr.Code != 200 {
		t.Fatalf("%d %s", rr.Code, rr.Body)
	}
	body := rr.Body.String()
	for _, leak := range []string{"sk-secret", "OPENROUTER_API_KEY", "SOME_TOKEN", tok, hashToken(tok)} {
		if strings.Contains(body, leak) {
			t.Fatalf("export leaks %q", leak)
		}
	}
	if !strings.Contains(body, "MODEL_DIR") {
		t.Fatal("non-secret config should be exported")
	}
}

func TestRemoteCardIsInjectedIntoThePage(t *testing.T) {
	// 目的: 管理画面の更新タブに「リモート操作」カードが出る（ペアリング番号・取り消し・まとめ書きの間隔）。
	m := &manager{}
	rr := httptest.NewRecorder()
	m.handleUpdateUI(rr, httptest.NewRequest("GET", "/", nil))
	body := rr.Body.String()
	if !strings.Contains(body, `id="remoteEnabled"`) || !strings.Contains(body, `id="remoteCard"`) || !strings.Contains(body, "/api/remote/pair/start") {
		t.Fatal("remote card missing from the admin page")
	}
}

func BenchmarkLoadSample(b *testing.B) {
	l := &loadRecorder{dir: b.TempDir(), wakeCh: make(chan struct{}, 1), prevProc: map[int]procPrev{}}
	for i := 0; i < b.N; i++ {
		l.sample()
	}
}

func TestOnlyLANPeersAreAccepted(t *testing.T) {
	// 目的: 新しい口は TCP の相手が LAN の私的アドレス（RFC1918）か loopback のときだけ。Tailscale・公開・IPv6 の公開/ULA は断る。
	// 根拠: 利用者（2026-11-30）「LAN でしか使わない」。X-Forwarded-For などの頭は信じない。
	for addr, want := range map[string]bool{
		"10.1.2.3:1": true, "172.16.0.5:1": true, "172.31.255.1:1": true, "192.168.0.9:1": true, "127.0.0.1:1": true, "[::1]:1": true, "[::ffff:192.168.1.5]:1": true,
		"172.32.0.1:1": false, "100.64.0.1:1": false, "100.101.102.103:1": false, "8.8.8.8:1": false, "169.254.1.1:1": false, "[2001:db8::1]:1": false, "[fd00::1]:1": false, "[fe80::1]:1": false, "garbage": false,
	} {
		if got := lanPeer(addr); got != want {
			t.Errorf("lanPeer(%q)=%v want %v", addr, got, want)
		}
	}
	_, mux, _ := newRemoteTestEnv(t)
	tok := pairToken(t, mux, `["read","update"]`)
	for _, remote := range []string{"100.64.1.2:5000", "203.0.113.9:5000", "[2001:db8::2]:5000"} {
		for _, ep := range [][2]string{{"GET", "/api/remote/load"}, {"GET", "/api/remote/export"}, {"GET", "/api/remote/update"}, {"POST", "/api/remote/update"}, {"POST", "/api/remote/pair"}, {"POST", "/api/remote/pair/start"}, {"GET", "/api/remote/tokens"}} {
			req := httptest.NewRequest(ep[0], ep[1], strings.NewReader("{}"))
			req.RemoteAddr = remote
			req.Header.Set("Authorization", "Bearer "+tok)
			req.Header.Set("X-Forwarded-For", "192.168.1.2") // 偽装の頭は無視される
			req.Header.Set("X-Real-IP", "192.168.1.2")
			req.Header.Set("Origin", "http://example.com")
			rr := httptest.NewRecorder()
			mux.ServeHTTP(rr, req)
			if rr.Code != 403 {
				t.Fatalf("%s %s from %s with a valid token: %d, want 403", ep[0], ep[1], remote, rr.Code)
			}
		}
	}
}

func TestRemoteSwitchClosesEverythingAndRevokesTokens(t *testing.T) {
	// 目的: 無効にすると新しい口はすべて閉じ、発行済みの token も使えない。無効の状態は再起動（再読み込み）しても保つ。既定は有効。
	// 根拠: 利用者（2026-11-30）「後で無効にするボタンもつけて」。
	_, mux, dir := newRemoteTestEnv(t)
	origin := map[string]string{"Origin": "http://example.com"}
	if rr := do(mux, "GET", "/api/remote/enabled", "", "", nil); rr.Code != 200 || !strings.Contains(rr.Body.String(), `"enabled":true`) {
		t.Fatalf("default must be enabled: %d %s", rr.Code, rr.Body)
	}
	tok := pairToken(t, mux, `["read","update"]`)
	if rr := do(mux, "PUT", "/api/remote/enabled", "", `{"enabled":false}`, nil); rr.Code != 403 {
		t.Fatalf("switch needs the web UI origin: %d", rr.Code)
	}
	if rr := do(mux, "PUT", "/api/remote/enabled", "", `{"enabled":false}`, origin); rr.Code != 200 {
		t.Fatalf("disable: %d", rr.Code)
	}
	for _, ep := range [][2]string{{"GET", "/api/remote/load"}, {"GET", "/api/remote/export"}, {"GET", "/api/remote/update"}, {"POST", "/api/remote/update"}, {"POST", "/api/remote/pair"}, {"POST", "/api/remote/pair/start"}, {"GET", "/api/remote/tokens"}} {
		h := map[string]string{"Origin": "http://example.com", "X-Qnap-Update-Confirm": "install"}
		if rr := do(mux, ep[0], ep[1], tok, "{}", h); rr.Code != 403 || !strings.Contains(rr.Body.String(), "disabled") {
			t.Fatalf("%s %s while disabled: %d %s", ep[0], ep[1], rr.Code, rr.Body)
		}
	}
	// 再起動（ファイルから読み直し）しても無効のまま
	path := remoteAuthState.path
	remoteAuthState = &remoteAuth{lastUsed: map[string]int64{}, path: path}
	if remoteAuthState.isEnabled() {
		t.Fatal("disabled state must survive a restart")
	}
	b, _ := os.ReadFile(filepath.Join(dir, "remote.json"))
	if strings.Contains(string(b), hashToken(tok)) {
		t.Fatal("tokens must be removed from disk when disabled")
	}
	// 有効に戻しても古い token は使えない（ペアリングし直し）
	if rr := do(mux, "PUT", "/api/remote/enabled", "", `{"enabled":true}`, origin); rr.Code != 200 {
		t.Fatalf("enable: %d", rr.Code)
	}
	if rr := do(mux, "GET", "/api/remote/load", tok, "", nil); rr.Code != 401 {
		t.Fatalf("old token after re-enable: %d", rr.Code)
	}
	if rr := do(mux, "GET", "/api/remote/load", pairToken(t, mux, `["read"]`), "", nil); rr.Code != 200 {
		t.Fatalf("re-paired token: %d", rr.Code)
	}
}

func TestUpdateScriptWaitsForAsyncInstall(t *testing.T) {
	// 目的: qpkg_cli -m が導入を裏で始めてすぐ戻っても、版が変わるまで待ってから照らす（すぐ照らして「失敗」にしない）。
	// 根拠: 2026-11-30 QNAP 実機で、直後の照らしが 0.5.14 のままで失敗と記録されたが、実際は少し後に 0.7.0 が入っていた。
	work := t.TempDir()
	pkg := filepath.Join(work, "QnapAssistant_1.0.0_x86_64.qpkg")
	_ = os.WriteFile(pkg, []byte("fake qpkg"), 0644)
	sum := sha256.Sum256([]byte("fake qpkg"))
	shaFile := pkg + ".sha256"
	_ = os.WriteFile(shaFile, []byte(hex.EncodeToString(sum[:])+"  x\n"), 0644)
	cli := filepath.Join(work, "qpkg_cli")
	_ = os.WriteFile(cli, []byte("#!/bin/sh\nexit 0\n"), 0755)
	counter := filepath.Join(work, "calls")
	getcfg := filepath.Join(work, "getcfg")
	// 4 回目の問い合わせから新しい版を返す（導入が裏で少し遅れて終わる）
	_ = os.WriteFile(getcfg, []byte("#!/bin/sh\nn=$(cat "+counter+" 2>/dev/null || echo 0); n=$((n+1)); echo $n > "+counter+"\nif [ $n -ge 4 ]; then echo 1.0.0; else echo 0.9.0; fi\n"), 0755)
	run := func(wait string) string {
		_ = os.Remove(counter)
		state := filepath.Join(work, "state-"+wait)
		cmd := exec.Command("/bin/sh", "../shared/update-self.sh", "file://"+pkg, "file://"+shaFile, "1.0.0", filepath.Base(pkg), state)
		cmd.Env = append(os.Environ(), "QNAPASSISTANT_DATA_DIR="+filepath.Join(work, "data"), "QNAPASSISTANT_QPKG_CLI="+cli,
			"QNAPASSISTANT_GETCFG="+getcfg, "QNAPASSISTANT_UPDATE_LOG="+filepath.Join(work, "log"), "UPDATE_WAIT_SECONDS="+wait)
		_ = cmd.Run()
		b, _ := os.ReadFile(state)
		return string(b)
	}
	if st := run("30"); !strings.Contains(st, "status=complete") {
		t.Fatalf("must wait for the async install and complete: %q", st)
	}
	if st := run("0"); !strings.Contains(st, "status=failed") {
		t.Fatalf("with no waiting the stale version must fail: %q", st)
	}
}
