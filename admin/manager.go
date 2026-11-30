package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
)

type downloadState struct {
	Status         string    `json:"status"`
	Path           string    `json:"path,omitempty"`
	StartedAt      time.Time `json:"started_at,omitempty"`
	FinishedAt     time.Time `json:"finished_at,omitempty"`
	BytesPerSecond float64   `json:"bytes_per_second,omitempty"`
	Active         bool      `json:"active"`
	Name           string    `json:"name,omitempty"`
	Written        int64     `json:"written_bytes,omitempty"`
	Total          int64     `json:"total_bytes,omitempty"`
	Error          string    `json:"error,omitempty"`
}

type manager struct {
	mu             sync.Mutex
	startMu        sync.Mutex
	qpkgDir        string
	configPath     string
	cmd            *exec.Cmd
	startedAt      time.Time
	lastUsed       time.Time
	activeRequests int
	jobsMu sync.Mutex
	jobs map[string]*llmJob
	jobQueue chan *llmJob
	download       downloadState

	// Device of the running llama-server ("gpu" or "cpu") and why.
	activeDevice string
	activeNote   string
	// gpuFailed: an automatic GPU start died before becoming ready; use the CPU build until the service restarts.
	gpuFailed bool
	probe     *gpuProbe

	// Benchmark (bench.go): benchMu is write-locked while a benchmark runs; benchOverride is an in-memory
	// config overlay (never written to config.env, so a crash or restart returns to the saved settings).
	benchMu       sync.RWMutex
	benchOverride config
	benchRun      *benchRunState
}

func (m *manager) backendRunningLocked() bool { return m.cmd != nil && m.cmd.Process != nil }

func (m *manager) startBackend(ctx context.Context) error {
	m.startMu.Lock()
	defer m.startMu.Unlock()

	cfg := m.effectiveConfig()
	if normalizedLLMProvider(cfg) != "local" {
		return nil
	}

	m.mu.Lock()
	if m.backendRunningLocked() {
		m.mu.Unlock()
		return nil
	}
	m.mu.Unlock()

	model := cfg["MODEL_PATH"]
	if st, err := os.Stat(model); err != nil || st.Size() < int64(intVal(cfg, "MIN_MODEL_BYTES", 1)) {
		dl := filepath.Join(m.qpkgDir, "download-model.sh")
		if err := exec.CommandContext(ctx, dl, m.configPath).Run(); err != nil {
			return fmt.Errorf("model unavailable and download failed: %w", err)
		}
	}

	if err := ctx.Err(); err != nil { return err }
	args := []string{"--model", model, "--host", "127.0.0.1", "--port", cfg["BACKEND_PORT"], "--threads", cfg["THREADS"], "--threads-batch", cfg["THREADS_BATCH"], "--ctx-size", cfg["CONTEXT"], "--batch-size", cfg["BATCH"], "--ubatch-size", cfg["UBATCH"], "--parallel", cfg["PARALLEL"]}
	speed, err := llamaSpeedArgs(cfg)
	if err != nil {
		return err
	}
	args = append(args, speed...)
	extra, err := splitArgs(cfg["EXTRA_ARGS"])
	if err != nil {
		return err
	}
	args = append(args, extra...)
	logPath := llamaLogPath
	if err := os.MkdirAll(filepath.Dir(logPath), 0755); err != nil {
		return err
	}
	lf, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0644)
	if err != nil {
		return err
	}
	plan, err := planBackend(cfg, m.qpkgDir, args, m.cachedProbe, m.gpuFailed)
	if err != nil {
		lf.Close()
		return err
	}
	fmt.Fprintf(lf, "[qnap-assistant] llama-server device=%s (%s)\n", plan.Device, plan.Note)
	cmd := plan.Cmd
	cmd.Stdout = lf
	cmd.Stderr = lf
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		lf.Close()
		return err
	}
	m.mu.Lock()
	m.cmd = cmd
	m.activeDevice, m.activeNote = plan.Device, plan.Note
	m.startedAt = time.Now()
	m.lastUsed = time.Now()
	m.mu.Unlock()
	go func(c *exec.Cmd, f *os.File) {
		err := c.Wait()
		f.Close()
		m.mu.Lock()
		if m.cmd == c {
			m.cmd = nil
		}
		m.mu.Unlock()
		if err != nil {
			log.Printf("llama-server exited: %v", err)
		}
	}(cmd, lf)
	return nil
}

func (m *manager) stopBackend() error {
	m.startMu.Lock()
	defer m.startMu.Unlock()
	return m.stopBackendLocked()
}

func (m *manager) stopBackendLocked() error {
	m.mu.Lock()
	cmd := m.cmd
	if cmd == nil || cmd.Process == nil {
		m.mu.Unlock()
		return nil
	}
	pid := cmd.Process.Pid
	m.cmd = nil
	m.mu.Unlock()
	_ = syscall.Kill(-pid, syscall.SIGTERM)
	for i := 0; i < 20; i++ {
		if err := syscall.Kill(pid, 0); err != nil {
			return nil
		}
		time.Sleep(250 * time.Millisecond)
	}
	_ = syscall.Kill(-pid, syscall.SIGKILL)
	return nil
}

// ensureReady waits while a benchmark owns the LLM (bench.go), then makes the local model ready.
func (m *manager) ensureReady(ctx context.Context) error {
	m.waitBenchIdle()
	return m.ensureReadyNoGate(ctx)
}

func (m *manager) ensureReadyNoGate(ctx context.Context) error {
	cfg := m.effectiveConfig()
	if normalizedLLMProvider(cfg) == "openrouter" {
		return m.openRouterReady()
	}
	ctx, cancel := context.WithTimeout(ctx, time.Duration(llmLoadTimeout(cfg))*time.Second)
	defer cancel()
	err := m.readyOnce(ctx, cfg)
	if err != nil && errors.Is(err, errBackendExited) && normalizedDevice(cfg) == deviceAuto {
		m.mu.Lock()
		wasGPU := m.activeDevice == deviceGPU
		if wasGPU {
			m.gpuFailed = true
		}
		m.mu.Unlock()
		if wasGPU {
			log.Printf("llama-server (GPU) exited before becoming ready; retrying on the CPU build")
			return m.readyOnce(ctx, cfg)
		}
	}
	return err
}

var errBackendExited = errors.New("llama-server exited before becoming ready")

func (m *manager) readyOnce(ctx context.Context, cfg config) error {
	if err := m.startBackend(ctx); err != nil {
		return err
	}
	healthURL := "http://127.0.0.1:" + cfg["BACKEND_PORT"] + "/health"
	client := &http.Client{Timeout: 2 * time.Second}
	ticker := time.NewTicker(500 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
			resp, err := client.Get(healthURL)
			if err == nil {
				_, _ = io.Copy(io.Discard, resp.Body)
				resp.Body.Close()
				if resp.StatusCode == http.StatusOK {
					return nil
				}
			}
			m.mu.Lock()
			running := m.backendRunningLocked()
			m.mu.Unlock()
			if !running {
				return errBackendExited
			}
		}
	}
}

// beginLLMUse protects a local llama.cpp instance from being auto-unloaded in
// the middle of a voice request. It is harmless for OpenRouter and also gives
// status consumers a consistent active request count.
func (m *manager) beginLLMUse() func() {
	m.benchMu.RLock() // a running benchmark holds the write lock: other LLM requests wait here
	m.startMu.Lock()
	m.mu.Lock()
	m.activeRequests++
	m.lastUsed = time.Now()
	m.mu.Unlock()
	m.startMu.Unlock()
	m.benchMu.RUnlock()
	return func() {
		m.mu.Lock()
		if m.activeRequests > 0 {
			m.activeRequests--
		}
		m.lastUsed = time.Now()
		m.mu.Unlock()
	}
}

func keepModelsLoaded(c config) bool {
	v := strings.ToLower(strings.TrimSpace(get(c, "KEEP_MODELS_LOADED", "1")))
	return v != "0" && v != "false" && v != "off" && v != "no"
}

func (m *manager) idleLoop() {
	t := time.NewTicker(15 * time.Second)
	defer t.Stop()
	for range t.C {
		cfg, _ := loadConfig(m.configPath)
		cfg = defaults(cfg)
		if normalizedLLMProvider(cfg) != "local" || !llmAutoUnload(cfg) {
			continue
		}
		idle := llmIdleTimeout(cfg)
		if idle <= 0 {
			continue
		}
		m.startMu.Lock()
		m.mu.Lock()
		should := m.backendRunningLocked() && m.activeRequests == 0 && time.Since(m.lastUsed) > time.Duration(idle)*time.Second
		m.mu.Unlock()
		if should {
			// Hold startMu through the stop, preventing a new request lease
			// or model start between the idle check and termination.
			log.Printf("LLM idle timeout reached; unloading local model")
			m.stopBackendLocked()
		}
		m.startMu.Unlock()
	}
}
