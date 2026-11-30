package main

// 推論 PC など外部からの操作（/api/remote/*）の鍵。
//
// 決まり（2026-11-30 利用者）: 既存の口（/api/status など）は今のまま。新しく足す口（更新・負荷・データ）は
// token が必須。token は QNAP の画面に出す 6 桁の番号を PC に入れて受け取る（Noesis の link のペアリングと同じ流儀）。
// 保存はハッシュだけ（token の本体は QNAP に残さない）・0600・取り消せる。書き込みは「ペア・取り消し・設定変更」のときだけ。

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

var remoteStatePath = "/share/Public/QnapAssistant/remote.json"

const (
	tokenPrefix     = "qa_"
	pairCodeTTL     = 5 * time.Minute
	pairMaxAttempts = 5
	maxRemoteTokens = 8
	authFailPerMin  = 30
	scopeRead       = "read"
	scopeUpdate     = "update"
)

type remoteToken struct {
	ID        string   `json:"id"`   // ハッシュの先頭 12 桁（画面の識別・取り消し用。token の本体ではない）
	Hash      string   `json:"hash"` // sha256(token) の hex
	Name      string   `json:"name"`
	Scopes    []string `json:"scopes"`
	CreatedAt int64    `json:"created_at"`
}

// remoteLoadSettings は負荷の記録の設定（選択制）。
type remoteLoadSettings struct {
	FlushMinutes int `json:"flush_minutes"` // まとめ書きの間隔（分）。選択制
	KeepDays     int `json:"keep_days"`
	MaxMB        int `json:"max_mb"`
}

type remoteState struct {
	Disabled bool               `json:"disabled,omitempty"` // 遠隔の操作の入り切り（既定は有効。切った状態は再起動しても保つ）
	Tokens   []remoteToken      `json:"tokens"`
	Load     remoteLoadSettings `json:"load"`
}

var loadFlushChoices = []int{15, 30, 60, 180, 360}

func defaultRemoteLoad() remoteLoadSettings {
	return remoteLoadSettings{FlushMinutes: 60, KeepDays: 30, MaxMB: 32}
}

func (s remoteLoadSettings) valid() bool {
	ok := false
	for _, c := range loadFlushChoices {
		if s.FlushMinutes == c {
			ok = true
		}
	}
	return ok && s.KeepDays >= 1 && s.KeepDays <= 90 && s.MaxMB >= 1 && s.MaxMB <= 256
}

type remoteAuth struct {
	mu       sync.Mutex
	path     string
	state    remoteState
	loaded   bool
	lastUsed map[string]int64 // メモリだけ（使うたびにディスクへ書かない）
	pairCode string
	pairExp  time.Time
	pairTry  int
	failWin  time.Time
	failN    int
}

var remoteAuthState = &remoteAuth{lastUsed: map[string]int64{}}

func (a *remoteAuth) file() string {
	if a.path != "" {
		return a.path
	}
	return remoteStatePath
}

func (a *remoteAuth) loadLocked() {
	if a.loaded {
		return
	}
	a.loaded = true
	a.state = remoteState{Load: defaultRemoteLoad()}
	if b, err := os.ReadFile(a.file()); err == nil {
		var s remoteState
		if json.Unmarshal(b, &s) == nil {
			a.state.Tokens = s.Tokens
			a.state.Disabled = s.Disabled
			if s.Load.valid() {
				a.state.Load = s.Load
			}
		}
	}
}

func (a *remoteAuth) saveLocked() error {
	b, err := json.MarshalIndent(a.state, "", " ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(a.file()), 0755); err != nil {
		return err
	}
	tmp := a.file() + ".tmp"
	if err := os.WriteFile(tmp, b, 0600); err != nil {
		return err
	}
	if err := os.Chmod(tmp, 0600); err != nil {
		return err
	}
	return os.Rename(tmp, a.file())
}

func hashToken(t string) string {
	sum := sha256.Sum256([]byte(t))
	return hex.EncodeToString(sum[:])
}

func (a *remoteAuth) loadSettings() remoteLoadSettings {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.loadLocked()
	return a.state.Load
}

func (a *remoteAuth) setLoadSettings(s remoteLoadSettings) error {
	if !s.valid() {
		return errors.New("invalid load settings")
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.loadLocked()
	a.state.Load = s
	return a.saveLocked()
}

// startPairing は 6 桁の番号を作る（5 分有効・新しく作れば前のは無効）。
func (a *remoteAuth) startPairing() (string, time.Time, error) {
	n, err := rand.Int(rand.Reader, big.NewInt(1000000))
	if err != nil {
		return "", time.Time{}, err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.pairCode = fmt.Sprintf("%06d", n.Int64())
	a.pairExp = time.Now().Add(pairCodeTTL)
	a.pairTry = 0
	return a.pairCode, a.pairExp, nil
}

var errPair = errors.New("pairing code is invalid or expired")

// claimPairing は番号が合えば token を作って返す（本体はここで 1 度だけ返す）。番号は 1 回で使い切り・5 回違えたら無効。
func (a *remoteAuth) claimPairing(code, name string, scopes []string) (string, remoteToken, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.loadLocked()
	if a.pairCode == "" || time.Now().After(a.pairExp) {
		a.pairCode = ""
		return "", remoteToken{}, errPair
	}
	a.pairTry++
	if subtle.ConstantTimeCompare([]byte(code), []byte(a.pairCode)) != 1 {
		if a.pairTry >= pairMaxAttempts {
			a.pairCode = ""
		}
		return "", remoteToken{}, errPair
	}
	if len(a.state.Tokens) >= maxRemoteTokens {
		return "", remoteToken{}, errors.New("too many paired machines; revoke one first")
	}
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", remoteToken{}, err
	}
	tok := tokenPrefix + base64.RawURLEncoding.EncodeToString(raw)
	h := hashToken(tok)
	name = strings.Join(strings.Fields(name), " ")
	if len(name) > 60 {
		name = name[:60]
	}
	if name == "" {
		name = "remote"
	}
	rt := remoteToken{ID: h[:12], Hash: h, Name: name, Scopes: normalizeScopes(scopes), CreatedAt: time.Now().Unix()}
	a.state.Tokens = append(a.state.Tokens, rt)
	if err := a.saveLocked(); err != nil {
		a.state.Tokens = a.state.Tokens[:len(a.state.Tokens)-1]
		return "", remoteToken{}, err
	}
	a.pairCode = ""
	return tok, rt, nil
}

func normalizeScopes(in []string) []string {
	have := map[string]bool{}
	for _, s := range in {
		if s == scopeRead || s == scopeUpdate {
			have[s] = true
		}
	}
	if len(have) == 0 {
		have[scopeRead] = true
	}
	out := []string{}
	for _, s := range []string{scopeRead, scopeUpdate} {
		if have[s] {
			out = append(out, s)
		}
	}
	return out
}

func (a *remoteAuth) revoke(id string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.loadLocked()
	for i, t := range a.state.Tokens {
		if t.ID == id {
			a.state.Tokens = append(a.state.Tokens[:i:i], a.state.Tokens[i+1:]...)
			delete(a.lastUsed, id)
			_ = a.saveLocked()
			return true
		}
	}
	return false
}

func (a *remoteAuth) throttled() bool {
	now := time.Now()
	if now.Sub(a.failWin) > time.Minute {
		a.failWin, a.failN = now, 0
	}
	return a.failN >= authFailPerMin
}

// authenticate は Bearer token を確かめる。ハッシュで引き、定数時間で比べる。
func (a *remoteAuth) authenticate(r *http.Request, scope string) (remoteToken, int) {
	h := r.Header.Get("Authorization")
	tok := ""
	if len(h) > 7 && strings.EqualFold(h[:7], "bearer ") {
		tok = strings.TrimSpace(h[7:])
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.loadLocked()
	if a.throttled() {
		return remoteToken{}, http.StatusTooManyRequests
	}
	if !strings.HasPrefix(tok, tokenPrefix) {
		a.failN++
		return remoteToken{}, http.StatusUnauthorized
	}
	hh := hashToken(tok)
	for _, t := range a.state.Tokens {
		if subtle.ConstantTimeCompare([]byte(t.Hash), []byte(hh)) == 1 {
			ok := false
			for _, s := range t.Scopes {
				if s == scope {
					ok = true
				}
			}
			if !ok {
				return t, http.StatusForbidden
			}
			a.lastUsed[t.ID] = time.Now().Unix()
			return t, 0
		}
	}
	a.failN++
	return remoteToken{}, http.StatusUnauthorized
}

// requireToken は新しい口を包む。token が無い・違うと 401（総当たりの対策で 1 分 30 回失敗したら 429）。
func requireToken(scope string, next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		_, code := remoteAuthState.authenticate(r, scope)
		switch code {
		case 0:
			w.Header().Set("Cache-Control", "no-store")
			next(w, r)
		case http.StatusUnauthorized:
			w.Header().Set("WWW-Authenticate", `Bearer realm="qnapassistant-remote"`)
			http.Error(w, "valid token required", code)
		case http.StatusForbidden:
			http.Error(w, "token lacks the required scope", code)
		default:
			http.Error(w, "too many failed attempts", code)
		}
	}
}

// ---- ハンドラー ----

// 画面（同じ origin のブラウザ）からの操作だけ受ける。ブラウザは POST に Origin を必ず付けるので、
// Origin の無い要求（curl など）は断る。今の口に認証が無いことへの最小限の補い（偽装は防げない）。
func browserSameOrigin(r *http.Request) bool {
	if r.Header.Get("Origin") == "" {
		return false
	}
	return sameOriginUpdateRequest(r)
}

func (m *manager) handleRemotePairStart(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	if !browserSameOrigin(r) {
		http.Error(w, "pairing must be started from this QnapAssistant web UI", http.StatusForbidden)
		return
	}
	code, exp, err := remoteAuthState.startPairing()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, map[string]any{"code": code, "expires_at": exp.Unix(), "ttl_seconds": int(pairCodeTTL.Seconds())})
}

// POST /api/remote/pair {code, name, scopes}: 番号で token を受け取る（番号が鍵なので token は不要）。
func (m *manager) handleRemotePair(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	var body struct {
		Code   string   `json:"code"`
		Name   string   `json:"name"`
		Scopes []string `json:"scopes"`
	}
	if json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&body) != nil || len(body.Code) != 6 {
		http.Error(w, "code (6 digits) required", http.StatusBadRequest)
		return
	}
	tok, rt, err := remoteAuthState.claimPairing(body.Code, body.Name, body.Scopes)
	if err != nil {
		if errors.Is(err, errPair) {
			http.Error(w, err.Error(), http.StatusForbidden)
		} else {
			http.Error(w, err.Error(), http.StatusConflict)
		}
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, map[string]any{"token": tok, "id": rt.ID, "scopes": rt.Scopes, "version": m.cachedVersion()})
}

// GET /api/remote/tokens（画面用・本体は出さない）／ POST /api/remote/tokens/revoke {id}
func (m *manager) handleRemoteTokens(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	remoteAuthState.mu.Lock()
	remoteAuthState.loadLocked()
	type row struct {
		ID        string   `json:"id"`
		Name      string   `json:"name"`
		Scopes    []string `json:"scopes"`
		CreatedAt int64    `json:"created_at"`
		LastUsed  int64    `json:"last_used,omitempty"`
	}
	out := []row{}
	for _, t := range remoteAuthState.state.Tokens {
		out = append(out, row{t.ID, t.Name, t.Scopes, t.CreatedAt, remoteAuthState.lastUsed[t.ID]})
	}
	ls := remoteAuthState.state.Load
	remoteAuthState.mu.Unlock()
	writeJSON(w, map[string]any{"tokens": out, "load_settings": ls, "flush_choices": loadFlushChoices})
}

func (m *manager) handleRemoteTokenRevoke(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	if !browserSameOrigin(r) {
		http.Error(w, "must be done from this QnapAssistant web UI", http.StatusForbidden)
		return
	}
	var body struct {
		ID string `json:"id"`
	}
	if json.NewDecoder(io.LimitReader(r.Body, 1024)).Decode(&body) != nil || !remoteAuthState.revoke(body.ID) {
		http.Error(w, "unknown token id", http.StatusNotFound)
		return
	}
	writeJSON(w, map[string]any{"ok": true})
}

// PUT /api/remote/load/settings（画面用）: まとめ書きの間隔は選択制。
func (m *manager) handleRemoteLoadSettings(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPut {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	if !browserSameOrigin(r) {
		http.Error(w, "must be done from this QnapAssistant web UI", http.StatusForbidden)
		return
	}
	s := remoteAuthState.loadSettings()
	if json.NewDecoder(io.LimitReader(r.Body, 1024)).Decode(&s) != nil {
		http.Error(w, "invalid JSON", http.StatusBadRequest)
		return
	}
	if err := remoteAuthState.setLoadSettings(s); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	remoteLoad.wake()
	writeJSON(w, map[string]any{"ok": true, "load_settings": s})
}

func (a *remoteAuth) isEnabled() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.loadLocked()
	return !a.state.Disabled
}

// setEnabled は遠隔の操作の入り切り。切ると発行済みの token を全部消し、ペアリング番号も無効にする（入れ直したらペアリングし直し）。
func (a *remoteAuth) setEnabled(on bool) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.loadLocked()
	prev := a.state
	a.state.Disabled = !on
	if !on {
		a.state.Tokens = nil
		a.lastUsed = map[string]int64{}
		a.pairCode = ""
	}
	if err := a.saveLocked(); err != nil {
		a.state = prev
		return err
	}
	return nil
}

// lanPeer は TCP の相手のアドレスが LAN の私的アドレス（10/8・172.16/12・192.168/16）か、この機械自身の loopback か。
// X-Forwarded-For などの頭は見ない。Tailscale（100.64/10）・リンクローカル・IPv6 の公開/ULA・インターネット側は断る。
func lanPeer(remoteAddr string) bool {
	host, _, err := net.SplitHostPort(remoteAddr)
	if err != nil {
		host = remoteAddr
	}
	ip := net.ParseIP(host)
	if ip == nil {
		return false
	}
	if v4 := ip.To4(); v4 != nil {
		ip = v4
	}
	if ip.IsLoopback() {
		return true
	}
	for _, c := range lanNets {
		if c.Contains(ip) {
			return true
		}
	}
	return false
}

var lanNets = func() []*net.IPNet {
	var out []*net.IPNet
	for _, c := range []string{"10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16"} {
		_, n, _ := net.ParseCIDR(c)
		out = append(out, n)
	}
	return out
}()

// remoteGate は /api/remote/* の全部の入口: LAN の外は 403（token があっても）。無効のときも閉じる（alwaysOpen は入り切りの口だけ）。
func remoteGate(alwaysOpen bool, next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !lanPeer(r.RemoteAddr) {
			http.Error(w, "remote operations are accepted from the LAN only", http.StatusForbidden)
			return
		}
		if !alwaysOpen && !remoteAuthState.isEnabled() {
			http.Error(w, "remote operations are disabled on this QNAP", http.StatusForbidden)
			return
		}
		next(w, r)
	}
}

// GET /api/remote/enabled（LAN のみ・認証なし・状態だけ）／ PUT（画面から。同じ origin のブラウザだけ）
func (m *manager) handleRemoteEnabled(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		writeJSON(w, map[string]any{"enabled": remoteAuthState.isEnabled()})
	case http.MethodPut:
		if !browserSameOrigin(r) {
			http.Error(w, "must be done from this QnapAssistant web UI", http.StatusForbidden)
			return
		}
		var body struct {
			Enabled bool `json:"enabled"`
		}
		if json.NewDecoder(io.LimitReader(r.Body, 256)).Decode(&body) != nil {
			http.Error(w, "invalid JSON", http.StatusBadRequest)
			return
		}
		if err := remoteAuthState.setEnabled(body.Enabled); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		writeJSON(w, map[string]any{"ok": true, "enabled": body.Enabled})
	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
	}
}
