package main

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Optional Intel iGPU (Vulkan / Mesa ANV) backend.
//
// The QPKG ships two llama-server builds: the static CPU build (bin/llama-server)
// and a dynamically linked Vulkan build with its own glibc, loader and Mesa
// driver under bin/vulkan/. The Vulkan build is started through the bundled
// ld.so so the (old) QTS glibc is never involved.

const (
	deviceAuto = "auto"
	deviceCPU  = "cpu"
	deviceGPU  = "gpu"
)

func normalizedDevice(c config) string {
	switch strings.ToLower(strings.TrimSpace(c["LLM_DEVICE"])) {
	case deviceCPU:
		return deviceCPU
	case deviceGPU:
		return deviceGPU
	default:
		return deviceAuto
	}
}

// gpuLayersArg converts GPU_LAYERS ("all" or a number) into the value for --n-gpu-layers.
func gpuLayersArg(c config) (string, bool) {
	v := strings.ToLower(strings.TrimSpace(c["GPU_LAYERS"]))
	if v == "" || v == "all" {
		return "all", true
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 0 || n > 999 {
		return "", false
	}
	return strconv.Itoa(n), true
}

type vulkanBundle struct {
	Dir string // <qpkg>/bin/vulkan
}

func (b vulkanBundle) loader() string { return filepath.Join(b.Dir, "lib", "ld-linux-x86-64.so.2") }
func (b vulkanBundle) server() string { return filepath.Join(b.Dir, "llama-server") }
func (b vulkanBundle) libDir() string { return filepath.Join(b.Dir, "lib") }
func (b vulkanBundle) icd() string    { return filepath.Join(b.Dir, "icd", "intel_icd.json") }
func (b vulkanBundle) present() bool {
	for _, p := range []string{b.loader(), b.server(), b.icd()} {
		if st, err := os.Stat(p); err != nil || st.IsDir() {
			return false
		}
	}
	return true
}

// command builds an exec.Cmd that runs the bundled llama-server through the bundled loader.
func (b vulkanBundle) command(ctx context.Context, args ...string) *exec.Cmd {
	full := append([]string{"--library-path", b.libDir(), b.server()}, args...)
	var cmd *exec.Cmd
	if ctx != nil {
		cmd = exec.CommandContext(ctx, b.loader(), full...)
	} else {
		cmd = exec.Command(b.loader(), full...)
	}
	cmd.Env = append(os.Environ(),
		"LD_LIBRARY_PATH="+b.libDir(),
		// Only the bundled Intel driver: never pick up a (possibly incompatible) host ICD.
		"VK_DRIVER_FILES="+b.icd(),
		"VK_ICD_FILENAMES="+b.icd(),
		"VK_LAYER_PATH=",
		"VK_INSTANCE_LAYERS=",
		"XDG_DATA_DIRS=/nonexistent",
		"XDG_DATA_HOME=/nonexistent",
	)
	return cmd
}

func renderNodes() []string {
	nodes, _ := filepath.Glob("/dev/dri/renderD*")
	return nodes
}

type gpuProbe struct {
	OK     bool
	Device string // e.g. "Intel(R) HD Graphics 500 (APL)"
	Detail string // reason when !OK
	At     time.Time
}

var vulkanDeviceLine = regexp.MustCompile(`(?m)^\s*Vulkan\d+:\s*(.+?)\s*\(\d+ MiB`)

// parseVulkanDevices extracts GPU names from `llama-server --list-devices` output,
// ignoring software rasterizers (llvmpipe) that would be slower than the CPU build.
func parseVulkanDevices(out string) (hardware []string, software []string) {
	for _, m := range vulkanDeviceLine.FindAllStringSubmatch(out, -1) {
		name := m[1]
		l := strings.ToLower(name)
		if strings.Contains(l, "llvmpipe") || strings.Contains(l, "swiftshader") || strings.Contains(l, "software") {
			software = append(software, name)
		} else {
			hardware = append(hardware, name)
		}
	}
	return
}

// probeGPU checks that the bundle exists, a DRM render node is present, and the bundled
// Vulkan driver actually enumerates a hardware device.
func probeGPU(ctx context.Context, b vulkanBundle) gpuProbe {
	p := gpuProbe{At: time.Now()}
	if !b.present() {
		p.Detail = "このQPKGにはVulkan版llama.cppが入っていません"
		return p
	}
	if len(renderNodes()) == 0 {
		p.Detail = "/dev/dri/renderD* がありません（内蔵GPUのドライバが読み込まれていません）"
		return p
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	cmd := b.command(ctx, "--list-devices")
	var buf bytes.Buffer
	cmd.Stdout, cmd.Stderr = &buf, &buf
	err := cmd.Run()
	out := buf.String()
	hw, sw := parseVulkanDevices(out)
	switch {
	case len(hw) > 0:
		p.OK, p.Device = true, hw[0]
	case len(sw) > 0:
		p.Detail = "ソフトウェア描画（" + sw[0] + "）しか見つかりません"
	case err != nil:
		p.Detail = "Vulkan初期化に失敗: " + lastLine(out, err)
	default:
		p.Detail = "Vulkanデバイスが見つかりません"
	}
	return p
}

func lastLine(out string, err error) string {
	sc := bufio.NewScanner(strings.NewReader(out))
	last := ""
	for sc.Scan() {
		if s := strings.TrimSpace(sc.Text()); s != "" {
			last = s
		}
	}
	if last == "" && err != nil {
		return err.Error()
	}
	if len(last) > 200 {
		last = last[:200]
	}
	return last
}

// backendPlan is the resolved launch command for one start of llama-server.
type backendPlan struct {
	Device string // "gpu" or "cpu"
	Note   string
	Cmd    *exec.Cmd
}

// planBackend decides between the Vulkan and the CPU build. probe is only called when
// the GPU is a candidate; gpuDisabled marks a GPU start that already failed this session.
func planBackend(cfg config, qpkgDir string, args []string, probe func(vulkanBundle) gpuProbe, gpuDisabled bool) (backendPlan, error) {
	cpuPlan := func(note string) backendPlan {
		return backendPlan{Device: deviceCPU, Note: note, Cmd: exec.Command(filepath.Join(qpkgDir, "bin", "llama-server"), args...)}
	}
	mode := normalizedDevice(cfg)
	if mode == deviceCPU {
		return cpuPlan("設定でCPUを指定"), nil
	}
	layers, ok := gpuLayersArg(cfg)
	if !ok {
		if mode == deviceGPU {
			return backendPlan{}, fmt.Errorf("GPU_LAYERS must be all or a number")
		}
		return cpuPlan("GPU_LAYERS が不正なためCPUで起動"), nil
	}
	bundle := vulkanBundle{Dir: filepath.Join(qpkgDir, "bin", "vulkan")}
	if gpuDisabled && mode == deviceAuto {
		return cpuPlan("GPUでの起動に失敗したためCPUで起動"), nil
	}
	pr := probe(bundle)
	if !pr.OK {
		if mode == deviceGPU {
			return backendPlan{}, fmt.Errorf("GPU unavailable: %s", pr.Detail)
		}
		return cpuPlan("GPUを使えないためCPUで起動: " + pr.Detail), nil
	}
	gargs := append(append([]string{}, args...), "--n-gpu-layers", layers)
	return backendPlan{Device: deviceGPU, Note: pr.Device + "・GPU層 " + layers, Cmd: bundle.command(nil, gargs...)}, nil
}

// cachedProbe memoizes the GPU probe: a success for the life of the service, a failure for 10 minutes.
func (m *manager) cachedProbe(b vulkanBundle) gpuProbe {
	m.mu.Lock()
	p := m.probe
	m.mu.Unlock()
	if p != nil && (p.OK || time.Since(p.At) < 10*time.Minute) {
		return *p
	}
	np := probeGPU(context.Background(), b)
	m.mu.Lock()
	m.probe = &np
	m.mu.Unlock()
	return np
}

// gpuSelfCheck adds the iGPU line of the self-check (read-only; the probe is cached).
func (m *manager) gpuSelfCheck(cfg config, add func(id, name, status, detail, hint string)) {
	mode := normalizedDevice(cfg)
	if mode == deviceCPU {
		add("gpu", "内蔵GPU（Vulkan）", "info", "使用しない（LLM_DEVICE=cpu）", "")
		return
	}
	bundle := vulkanBundle{Dir: filepath.Join(m.qpkgDir, "bin", "vulkan")}
	pr := m.cachedProbe(bundle)
	m.mu.Lock()
	running, dev := m.backendRunningLocked(), m.activeDevice
	failed := m.gpuFailed
	m.mu.Unlock()
	if pr.OK {
		detail := pr.Device + "（GPU層: " + strings.TrimSpace(cfg["GPU_LAYERS"]) + "）"
		if running {
			detail += "・現在 " + strings.ToUpper(dev) + " で稼働中"
		}
		if failed {
			add("gpu", "内蔵GPU（Vulkan）", "warn", detail+"・GPU起動に失敗したためCPUで稼働", "llama-serverのログでGPU起動時のエラーを確認してください。")
			return
		}
		add("gpu", "内蔵GPU（Vulkan）", "ok", detail, "")
		return
	}
	hint := "CPUで動作します。"
	if mode == deviceGPU {
		hint = "LLM_DEVICE=gpu のためLLMは起動できません。autoかcpuにしてください。"
	}
	add("gpu", "内蔵GPU（Vulkan）", "info", pr.Detail, hint)
}
