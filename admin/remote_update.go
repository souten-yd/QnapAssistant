package main

// 遠隔の更新（token 必須）。GET /api/remote/update で状態、POST /api/remote/update で更新。
//
// 更新の本体は画面の更新と同じ update-self.sh（startUpdateJob）: GitHub の souten-yd/QnapAssistant の Release だけから
// .qpkg と .sha256 を取り、SHA-256 が合わなければ入れない。入れる手順は QTS の qpkg_cli。任意の URL は受けない
// （要求に URL を入れる場所が無い。指定できるのは version だけで、semver に合うものだけを同じリポジトリの tag として引く）。
// 失敗（取得・検証・導入）では今の版のまま（導入が途中で失敗したときは update-self.sh が今のパッケージを起こし直す）。

import (
	"encoding/json"
	"io"
	"net/http"
	"os"
	"strings"
	"time"
)

// releaseAPIForVersion は固定の latest の API 先から、同じリポジトリの tag の API 先を作る。version は semver だけ。
func releaseAPIForVersion(version string) (string, bool) {
	v, ok := normalizeVersion(version)
	if !ok || !strings.HasSuffix(updateReleaseAPI, "/releases/latest") {
		return "", false
	}
	return strings.TrimSuffix(updateReleaseAPI, "/latest") + "/tags/v" + v, true
}

// qpkgCLIPath は QTS の qpkg_cli（試験で差し替える）。
var qpkgCLIPath = "/sbin/qpkg_cli"

// previousVersionPath は更新の前に入っていた版を残す（戻すときの目印）。更新のときだけ書く。
var previousVersionPath = "/share/Public/QnapAssistant/update-previous-version"

func readPreviousVersion() string {
	b, err := os.ReadFile(previousVersionPath)
	if err != nil {
		return ""
	}
	v, _ := normalizeVersion(strings.TrimSpace(string(b)))
	return v
}

func (m *manager) handleRemoteUpdateGet(w http.ResponseWriter, r *http.Request) {
	st := readUpdateState(updateStatePath)
	cur := m.currentQPKGVersion()
	out := map[string]any{
		"current_version": cur, "previous_version": readPreviousVersion(),
		"status": st.Status, "target_version": st.TargetVersion, "message": st.Message, "updated_at": st.UpdatedAt,
		"repository": "souten-yd/QnapAssistant",
	}
	if r.URL.Query().Get("check") == "1" { // 最新の版の確認は GitHub へ出る。確認を頼まれたときだけ
		info, err := fetchLatestUpdateRelease(r.Context(), r.URL.Query().Get("refresh") == "1")
		if err != nil {
			out["latest_error"] = err.Error()
		} else {
			cmp, ok := compareSemver(cur, info.Version)
			out["latest_version"], out["release_url"] = info.Version, info.ReleaseURL
			out["available"] = ok && cmp < 0
		}
	}
	writeJSON(w, out)
}

func (m *manager) handleRemoteUpdatePost(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("X-Qnap-Update-Confirm") != "install" {
		http.Error(w, "missing update confirmation (X-Qnap-Update-Confirm: install)", http.StatusBadRequest)
		return
	}
	var body struct {
		Version string `json:"version"` // 省略 = 最新。指定すると、その版（古い版への戻しも可）
	}
	if r.ContentLength != 0 {
		if err := json.NewDecoder(io.LimitReader(r.Body, 1024)).Decode(&body); err != nil && err != io.EOF {
			http.Error(w, "invalid JSON", http.StatusBadRequest)
			return
		}
	}
	switch readUpdateState(updateStatePath).Status {
	case "downloading", "verifying", "installing", "restarting", "starting":
		http.Error(w, "an update is already in progress", http.StatusConflict)
		return
	}
	if _, err := os.Stat(qpkgCLIPath); err != nil {
		http.Error(w, "QNAP qpkg_cli is unavailable on this system", http.StatusServiceUnavailable)
		return
	}
	cur := m.currentQPKGVersion()
	var info updateReleaseInfo
	var err error
	if strings.TrimSpace(body.Version) != "" {
		api, ok := releaseAPIForVersion(body.Version)
		if !ok {
			http.Error(w, "version must look like 1.2.3", http.StatusBadRequest)
			return
		}
		info, err = fetchReleaseFromAPI(r.Context(), api)
	} else {
		info, err = fetchLatestUpdateRelease(r.Context(), true)
	}
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	cmp, ok := compareSemver(cur, info.Version)
	if !ok {
		http.Error(w, "cannot determine the installed QPKG version", http.StatusConflict)
		return
	}
	if cmp == 0 || (cmp > 0 && strings.TrimSpace(body.Version) == "") {
		http.Error(w, "QnapAssistant is already up to date", http.StatusConflict)
		return
	}
	if code, err := m.startUpdateJob(info); err != nil {
		http.Error(w, err.Error(), code)
		return
	}
	if v, ok := normalizeVersion(cur); ok { // 起動に成功してから、戻し先を 1 回だけ書く
		_ = os.WriteFile(previousVersionPath, []byte(v+"\n"), 0644)
	}
	writeJSON(w, map[string]any{"ok": true, "target_version": info.Version, "previous_version": cur, "status": "starting", "started_at": time.Now().Unix()})
}
