package main

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestParseVulkanDevices(t *testing.T) {
	out := "Available devices:\n  Vulkan0: Intel(R) HD Graphics 500 (APL) (6144 MiB, 6000 MiB free)\n  Vulkan1: llvmpipe (LLVM 19.1.1, 256 bits) (30000 MiB, 30000 MiB free)\n"
	hw, sw := parseVulkanDevices(out)
	if len(hw) != 1 || !strings.Contains(hw[0], "HD Graphics 500") || len(sw) != 1 {
		t.Fatalf("hw=%v sw=%v", hw, sw)
	}
}

func TestGPULayersArg(t *testing.T) {
	for in, want := range map[string]string{"": "all", "all": "all", "ALL": "all", "12": "12", "0": "0"} {
		if got, ok := gpuLayersArg(config{"GPU_LAYERS": in}); !ok || got != want {
			t.Errorf("%q: got %q ok=%v", in, got, ok)
		}
	}
	for _, bad := range []string{"x", "-1", "1000"} {
		if _, ok := gpuLayersArg(config{"GPU_LAYERS": bad}); ok {
			t.Errorf("%q should be invalid", bad)
		}
	}
}

func TestPlanBackend(t *testing.T) {
	dir := t.TempDir()
	args := []string{"--model", "m.gguf"}
	good := func(vulkanBundle) gpuProbe { return gpuProbe{OK: true, Device: "Intel HD 500"} }
	bad := func(vulkanBundle) gpuProbe { return gpuProbe{Detail: "no device"} }

	p, err := planBackend(config{"LLM_DEVICE": "cpu"}, dir, args, good, false)
	if err != nil || p.Device != "cpu" || p.Cmd.Path != filepath.Join(dir, "bin", "llama-server") {
		t.Fatalf("cpu: %+v %v", p, err)
	}
	p, err = planBackend(config{"LLM_DEVICE": "auto", "GPU_LAYERS": "all"}, dir, args, good, false)
	if err != nil || p.Device != "gpu" {
		t.Fatalf("auto/good: %+v %v", p, err)
	}
	joined := strings.Join(p.Cmd.Args, " ")
	if !strings.Contains(joined, "ld-linux-x86-64.so.2 --library-path") || !strings.Contains(joined, "--n-gpu-layers all") {
		t.Fatalf("gpu cmd: %s", joined)
	}
	env := strings.Join(p.Cmd.Env, "\n")
	if !strings.Contains(env, "VK_DRIVER_FILES="+filepath.Join(dir, "bin", "vulkan", "icd", "intel_icd.json")) {
		t.Fatalf("env missing ICD: %s", env)
	}
	p, err = planBackend(config{"LLM_DEVICE": "auto"}, dir, args, bad, false)
	if err != nil || p.Device != "cpu" {
		t.Fatalf("auto/bad should fall back: %+v %v", p, err)
	}
	p, err = planBackend(config{"LLM_DEVICE": "auto"}, dir, args, good, true)
	if err != nil || p.Device != "cpu" {
		t.Fatalf("auto/gpuFailed should use cpu: %+v %v", p, err)
	}
	if _, err = planBackend(config{"LLM_DEVICE": "gpu"}, dir, args, bad, false); err == nil {
		t.Fatal("gpu mode without GPU must fail")
	}
	p, _ = planBackend(config{"LLM_DEVICE": "gpu", "GPU_LAYERS": "20"}, dir, args, good, true)
	if p.Device != "gpu" || !strings.Contains(strings.Join(p.Cmd.Args, " "), "--n-gpu-layers 20") {
		t.Fatalf("gpu mode ignores gpuFailed and honors layers: %+v", p)
	}
}

func TestValidateDeviceConfig(t *testing.T) {
	c := defaults(config{})
	if msg := validateProviderConfig(c); msg != "" {
		t.Fatal(msg)
	}
	c["LLM_DEVICE"] = "tpu"
	if validateProviderConfig(c) == "" {
		t.Fatal("bad device accepted")
	}
	c["LLM_DEVICE"] = "gpu"
	c["GPU_LAYERS"] = "-3"
	if validateProviderConfig(c) == "" {
		t.Fatal("bad layers accepted")
	}
}
