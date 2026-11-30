package main

// llama-server の速さの設定（PROMPT_CACHE・CACHE_REUSE・CACHE_RAM・SPEC_DRAFT_MODEL・SPEC_DRAFT_N_MAX）を起動の引数にする。
// 使う引数は同梱の llama.cpp b12852（bb5aacd61）の common/arg.cpp で確認したもの:
//   --no-cache-prompt / --cache-reuse N / --cache-ram N（MiB・0 で無効）/ --spec-draft-model FNAME / --spec-type draft-mtp / --spec-draft-n-max N。
// Gemma 4 の MTP（mtp-….gguf）は「本体のモデルに加えて --spec-draft-model で MTP の gguf を渡し、--spec-type draft-mtp」で先読みする
// （gemma4 は本体の KV を共有する経路が b12852 にある）。効くかどうか（CPU・内蔵 GPU での速さ）は実機で測る。

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

func offValue(v string) bool {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "0", "false", "off", "no":
		return true
	}
	return false
}

// draftModelPath は SPEC_DRAFT_MODEL（MODEL_DIR 直下のファイル名）の絶対パス。空なら ""。
func draftModelPath(c config) (string, error) {
	name := strings.TrimSpace(c["SPEC_DRAFT_MODEL"])
	if name == "" {
		return "", nil
	}
	if filepath.Base(name) != name || !strings.HasSuffix(strings.ToLower(name), ".gguf") {
		return "", fmt.Errorf("SPEC_DRAFT_MODEL must be a .gguf file name directly under MODEL_DIR")
	}
	return filepath.Join(get(c, "MODEL_DIR", "/share/Public"), name), nil
}

func validateSpeedConfig(c config) string {
	if !validBoolSetting(c["PROMPT_CACHE"]) {
		return "PROMPT_CACHE must be a boolean value"
	}
	if v := strings.TrimSpace(c["CACHE_REUSE"]); v != "" {
		if n, err := strconv.Atoi(v); err != nil || n < 0 || n > 65536 {
			return "CACHE_REUSE must be between 0 and 65536"
		}
	}
	if v := strings.TrimSpace(c["CACHE_RAM"]); v != "" {
		if n, err := strconv.Atoi(v); err != nil || n < -1 || n > 1048576 {
			return "CACHE_RAM must be blank or a MiB value between -1 and 1048576"
		}
	}
	if v := strings.TrimSpace(c["SPEC_DRAFT_N_MAX"]); v != "" {
		if n, err := strconv.Atoi(v); err != nil || n < 0 || n > 16 {
			return "SPEC_DRAFT_N_MAX must be between 0 and 16"
		}
	}
	if _, err := draftModelPath(c); err != nil {
		return err.Error()
	}
	return ""
}

// llamaSpeedArgs は速さの設定を llama-server の引数にする。既定（キャッシュ有効・再利用 0・RAM 既定・先読みなし）は引数を足さない。
func llamaSpeedArgs(c config) ([]string, error) {
	if msg := validateSpeedConfig(c); msg != "" {
		return nil, fmt.Errorf("%s", msg)
	}
	var a []string
	cacheOn := !offValue(get(c, "PROMPT_CACHE", "1"))
	if !cacheOn {
		a = append(a, "--no-cache-prompt")
	}
	if n, _ := strconv.Atoi(strings.TrimSpace(c["CACHE_REUSE"])); n > 0 && cacheOn {
		a = append(a, "--cache-reuse", strconv.Itoa(n))
	}
	if v := strings.TrimSpace(c["CACHE_RAM"]); v != "" {
		a = append(a, "--cache-ram", v)
	}
	if p, _ := draftModelPath(c); p != "" {
		if _, err := os.Stat(p); err != nil {
			return nil, fmt.Errorf("SPEC_DRAFT_MODEL not found: %s", filepath.Base(p))
		}
		a = append(a, "--spec-draft-model", p, "--spec-type", "draft-mtp")
		if n, _ := strconv.Atoi(strings.TrimSpace(c["SPEC_DRAFT_N_MAX"])); n > 0 {
			a = append(a, "--spec-draft-n-max", strconv.Itoa(n))
		}
	}
	return a, nil
}

// effectiveConfig は保存した設定（既定を補ったもの）に、ベンチマーク中だけの一時の上書きを重ねる。
func (m *manager) effectiveConfig() config {
	cfg, _ := loadConfig(m.configPath)
	cfg = defaults(cfg)
	m.mu.Lock()
	for k, v := range m.benchOverride {
		cfg[k] = v
	}
	m.mu.Unlock()
	return cfg
}
