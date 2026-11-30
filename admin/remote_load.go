package main

// 負荷の記録（1 分ごと・メモリに積んでまとめ書き）。推論 PC の Noesis が /api/remote/load で差分を取り込む。
//
// 決まり（memory: noesis-qnap-minimal-io）: QNAP は読み書き最小。
//  - 1 分ごとの測定は /proc と /sys の数行を読むだけ。llama-server のログは読まない（メモリの職の履歴 recentJobs から作る）。
//  - ディスクへは「まとめ書き」だけ。間隔は選択制（15・30・60・180・360 分。既定 60 分）。メモリの量が上限（pendingFlushBytes）に
//    達したら間隔より前倒しで書く。書くのは追記だけ（日ごとのファイル load-YYYYMMDD.jsonl）。
//  - 保持は keep_days（既定 30 日）と max_mb（既定 32MB）。超えた分は古い日のファイルごと消す（書き換えない）。
//  - 計測の自分の重さ（1 点を取るのにかかった時間 self_ms）も点に残す。
// 点の形は Noesis の loadlog と同じ列名（cpu_proc・cpu_mach・rss・mem_*・io_*・disk_*・queue・self_ms・extra）。Noesis は同じ Store に入れる。

import (
	"bufio"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	pendingFlushBytes  = 256 * 1024 // これを超えたら間隔より前倒しで書く
	pendingMaxRows     = 2880       // メモリの点の最大（2 日ぶん）。書けないまま超えたら古い方から捨てる
	approxRowBytes     = 420
	loadSampleInterval = time.Minute
)

var loadDir = "/share/Public/QnapAssistant/load"
var loadSampleEvery = loadSampleInterval

type loadSample struct {
	T        int64          `json:"t"`
	CPUProc  float64        `json:"cpu_proc"`
	CPUMach  float64        `json:"cpu_mach"`
	RSS      int64          `json:"rss"`
	MemTotal int64          `json:"mem_total"`
	MemAvail int64          `json:"mem_avail"`
	Load1    float64        `json:"load1"`
	IORB     int64          `json:"io_rb"`
	IOWB     int64          `json:"io_wb"`
	IORC     int64          `json:"io_rc"`
	IOWC     int64          `json:"io_wc"`
	DiskRB   int64          `json:"disk_rb"`
	DiskWB   int64          `json:"disk_wb"`
	DiskRIO  int64          `json:"disk_rio"`
	DiskWIO  int64          `json:"disk_wio"`
	DBBytes  int64          `json:"db_bytes"`
	ShardB   int64          `json:"shard_bytes"`
	Queue    int64          `json:"queue"`
	SQLN     int64          `json:"sql_n"`
	SQLMs    float64        `json:"sql_ms"`
	SelfMs   float64        `json:"self_ms"`
	HookMs   float64        `json:"hook_ms"`
	Extra    map[string]any `json:"extra,omitempty"`
}

type procPrev struct {
	cpu            float64 // 秒
	rb, wb, rc, wc int64
}

type loadRecorder struct {
	mu          sync.Mutex
	m           *manager
	dir         string
	pending     []loadSample
	lastFlush   time.Time
	prevMono    time.Time
	prevProc    map[int]procPrev
	prevBusy    uint64
	prevTotal   uint64
	prevDisk    [4]int64
	haveDisk    bool
	lastJobMs   int64
	wakeCh      chan struct{}
	flushes     int
	lastFlushAt time.Time
}

var remoteLoad = &loadRecorder{dir: "", wakeCh: make(chan struct{}, 1), prevProc: map[int]procPrev{}}

func (l *loadRecorder) wake() {
	select {
	case l.wakeCh <- struct{}{}:
	default:
	}
}

func (l *loadRecorder) directory() string {
	if l.dir != "" {
		return l.dir
	}
	return loadDir
}

// run は 1 分ごとに測り、まとめ書きの時刻（または量の上限）で書く。止めるときは ctx 側で flush を呼ぶ。
func (l *loadRecorder) run(m *manager, stop <-chan struct{}) {
	l.mu.Lock()
	l.m = m
	l.lastFlush = time.Now()
	l.mu.Unlock()
	l.sample() // 差分の基準だけ作る
	t := time.NewTicker(loadSampleEvery)
	defer t.Stop()
	for {
		select {
		case <-stop:
			l.flush()
			return
		case <-l.wakeCh:
		case <-t.C:
			l.sample()
		}
		if l.flushDue(time.Now()) {
			l.flush()
		}
	}
}

// flushDue はまとめ書きの時刻（選択した間隔）か、メモリの量の上限に達したか。
func (l *loadRecorder) flushDue(now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.pending) == 0 {
		return false
	}
	return now.Sub(l.lastFlush) >= time.Duration(remoteAuthState.loadSettings().FlushMinutes)*time.Minute || len(l.pending)*approxRowBytes >= pendingFlushBytes
}

func readProcCounters(pid int) (cpu float64, io [4]int64, ok bool) {
	b, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		return
	}
	s := string(b)
	i := strings.LastIndex(s, ")")
	if i < 0 {
		return
	}
	f := strings.Fields(s[i+1:]) // f[0]=state ... utime=f[11] stime=f[12]
	if len(f) < 13 {
		return
	}
	u, _ := strconv.ParseFloat(f[11], 64)
	st, _ := strconv.ParseFloat(f[12], 64)
	cpu = (u + st) / 100 // CLK_TCK は 100
	if ib, err := os.ReadFile(fmt.Sprintf("/proc/%d/io", pid)); err == nil {
		for _, line := range strings.Split(string(ib), "\n") {
			k, v, ok2 := strings.Cut(line, ": ")
			if !ok2 {
				continue
			}
			n, _ := strconv.ParseInt(strings.TrimSpace(v), 10, 64)
			switch k {
			case "read_bytes":
				io[0] = n
			case "write_bytes":
				io[1] = n
			case "syscr":
				io[2] = n
			case "syscw":
				io[3] = n
			}
		}
	}
	return cpu, io, true
}

func procRSS(pid int) int64 {
	b, err := os.ReadFile(fmt.Sprintf("/proc/%d/status", pid))
	if err != nil {
		return 0
	}
	for _, line := range strings.Split(string(b), "\n") {
		if strings.HasPrefix(line, "VmRSS:") {
			f := strings.Fields(line)
			if len(f) >= 2 {
				n, _ := strconv.ParseInt(f[1], 10, 64)
				return n * 1024
			}
		}
	}
	return 0
}

// diskTotals は物理ディスク（sdX・nvmeXnY・mdN のパーティションを除いた全体）の読み書きの量（バイト）と回数。
func diskTotals() (rb, wb, rio, wio int64) {
	f, err := os.Open("/proc/diskstats")
	if err != nil {
		return
	}
	defer f.Close()
	s := bufio.NewScanner(f)
	for s.Scan() {
		x := strings.Fields(s.Text())
		if len(x) < 10 || !wholeDisk(x[2]) {
			continue
		}
		a, _ := strconv.ParseInt(x[3], 10, 64)
		sr, _ := strconv.ParseInt(x[5], 10, 64)
		c, _ := strconv.ParseInt(x[7], 10, 64)
		sw, _ := strconv.ParseInt(x[9], 10, 64)
		rio, rb, wio, wb = rio+a, rb+sr*512, wio+c, wb+sw*512
	}
	return
}

func wholeDisk(n string) bool {
	switch {
	case strings.HasPrefix(n, "sd") || strings.HasPrefix(n, "vd") || strings.HasPrefix(n, "hd"):
		return len(n) == 3
	case strings.HasPrefix(n, "nvme"):
		return !strings.Contains(n[4:], "p")
	}
	return false
}

var (
	tempMu      sync.Mutex
	tempPath    string
	tempScanned bool
)

func readTempFile(p string) float64 {
	b, err := os.ReadFile(p)
	if err != nil {
		return 0
	}
	n, err := strconv.ParseFloat(strings.TrimSpace(string(b)), 64)
	if err != nil || n < 1000 || n > 150000 {
		return 0
	}
	return n / 1000
}

// readTempC は取れれば温度（℃）。取れなければ 0。thermal_zone（CPU）を優先し、無いときだけ hwmon の temp1 を使う。
// 使える 1 つのファイルを最初の 1 回だけ探して覚える（sysfs の温度は機種によって読みが遅いので、毎分いくつも読まない）。
func readTempC() float64 {
	tempMu.Lock()
	defer tempMu.Unlock()
	if !tempScanned {
		tempScanned = true
		for _, pat := range []string{"/sys/class/thermal/thermal_zone*/temp", "/sys/class/hwmon/hwmon*/temp1_input"} {
			files, _ := filepath.Glob(pat)
			for _, p := range files {
				if readTempFile(p) > 0 {
					tempPath = p
					break
				}
			}
			if tempPath != "" {
				break
			}
		}
	}
	if tempPath == "" {
		return 0
	}
	return readTempFile(tempPath)
}

func rounded(v float64, p float64) float64 { return float64(int64(v*p+0.5)) / p }

// sample は 1 点を測ってメモリに積む。ディスクには書かない。
func (l *loadRecorder) sample() {
	start := time.Now()
	l.mu.Lock()
	defer l.mu.Unlock()
	mono := time.Now()
	pids := []int{os.Getpid()}
	alive, model, active, queued := false, "", 0, 0
	if l.m != nil {
		l.m.mu.Lock()
		if l.m.backendRunningLocked() {
			alive = true
			pids = append(pids, l.m.cmd.Process.Pid)
		}
		active = l.m.activeRequests
		l.m.mu.Unlock()
		cfg, _ := loadConfig(l.m.configPath)
		model = baseName(defaults(cfg)["MODEL_PATH"])
		if a, ok := l.m.activeJobSummary()["queued"].(int); ok {
			queued = a
		}
	}
	row := loadSample{T: time.Now().Unix()}
	dt := mono.Sub(l.prevMono).Seconds()
	var cpuSum float64
	var ioSum [4]int64
	next := map[int]procPrev{}
	for _, pid := range pids {
		cpu, io, ok := readProcCounters(pid)
		if !ok {
			continue
		}
		row.RSS += procRSS(pid)
		p := procPrev{cpu, io[0], io[1], io[2], io[3]}
		next[pid] = p
		if pv, had := l.prevProc[pid]; had && dt > 0 { // 前の点にいなかったプロセス（起動直後）は差が取れないので次から
			cpuSum += p.cpu - pv.cpu
			ioSum[0] += p.rb - pv.rb
			ioSum[1] += p.wb - pv.wb
			ioSum[2] += p.rc - pv.rc
			ioSum[3] += p.wc - pv.wc
		}
	}
	l.prevProc = next
	idle, all, ok := readCPUTimes()
	if ok {
		if l.prevTotal != 0 && all > l.prevTotal {
			row.CPUMach = rounded((1-float64(idle-l.prevBusy)/float64(all-l.prevTotal))*100, 100)
		}
		l.prevBusy, l.prevTotal = idle, all // prevBusy は idle の累計として使う
	}
	if dt > 0 && !l.prevMono.IsZero() {
		row.CPUProc = rounded(cpuSum/dt*100, 100)
		row.IORB, row.IOWB, row.IORC, row.IOWC = max64(ioSum[0]), max64(ioSum[1]), max64(ioSum[2]), max64(ioSum[3])
	}
	l.prevMono = mono
	rb, wb, rio, wio := diskTotals()
	if l.haveDisk {
		row.DiskRB, row.DiskWB, row.DiskRIO, row.DiskWIO = max64(rb-l.prevDisk[0]), max64(wb-l.prevDisk[1]), max64(rio-l.prevDisk[2]), max64(wio-l.prevDisk[3])
	}
	l.prevDisk, l.haveDisk = [4]int64{rb, wb, rio, wio}, true
	row.MemTotal, row.MemAvail, _ = systemStats()
	if la := loadAverages(); len(la) > 0 {
		row.Load1 = la[0]
	}
	row.Queue = int64(queued)
	llama := map[string]any{"alive": alive, "model": model, "active": active, "queued": queued}
	done, ppSum, genSum, waitSum, ppN, genN := 0, 0.0, 0.0, 0.0, 0, 0
	newest := l.lastJobMs
	if l.m != nil {
		for _, e := range recentJobs.list() {
			if e.FinishedUnixMs <= l.lastJobMs {
				continue
			}
			if e.FinishedUnixMs > newest {
				newest = e.FinishedUnixMs
			}
			done++
			waitSum += e.QueueSeconds
			if e.FirstTokenSeconds > 0 && e.PromptTokens > 0 {
				ppSum += float64(e.PromptTokens) / e.FirstTokenSeconds
				ppN++
			}
			if e.TokensPerSecond > 0 {
				genSum += e.TokensPerSecond
				genN++
			}
		}
	}
	l.lastJobMs = newest
	llama["done"] = done
	if ppN > 0 {
		llama["pp_tps"] = rounded(ppSum/float64(ppN), 10)
	}
	if genN > 0 {
		llama["gen_tps"] = rounded(genSum/float64(genN), 10)
	}
	if done > 0 {
		llama["wait_s"] = rounded(waitSum/float64(done), 100)
	}
	row.Extra = map[string]any{"llama": llama}
	if t := readTempC(); t > 0 {
		row.Extra["temp_c"] = rounded(t, 10)
	}
	row.SelfMs = rounded(float64(time.Since(start).Microseconds())/1000, 1000)
	l.pending = append(l.pending, row)
	if len(l.pending) > pendingMaxRows {
		l.pending = append([]loadSample(nil), l.pending[len(l.pending)-pendingMaxRows:]...)
	}
}

func max64(v int64) int64 {
	if v < 0 {
		return 0
	}
	return v
}

func dayFile(dir string, t int64) string {
	return filepath.Join(dir, "load-"+time.Unix(t, 0).UTC().Format("20060102")+".jsonl")
}

// flush は積んだ点を日ごとのファイルへ追記する（1 回のまとめ書き）。書けなければメモリに残す。そのあと保持の上限を適用する。
func (l *loadRecorder) flush() {
	l.mu.Lock()
	rows := l.pending
	l.pending = nil
	l.lastFlush = time.Now()
	l.mu.Unlock()
	if len(rows) == 0 {
		return
	}
	if err := l.appendRows(rows); err != nil {
		log.Printf("load log flush failed (kept in memory): %v", err)
		l.mu.Lock()
		l.pending = append(rows, l.pending...)
		l.mu.Unlock()
		return
	}
	l.mu.Lock()
	l.flushes++
	l.lastFlushAt = time.Now()
	l.mu.Unlock()
	s := remoteAuthState.loadSettings()
	l.retain(s.KeepDays, s.MaxMB, time.Now())
}

func (l *loadRecorder) appendRows(rows []loadSample) error {
	dir := l.directory()
	if err := os.MkdirAll(dir, 0755); err != nil {
		return err
	}
	byFile := map[string]*strings.Builder{}
	var order []string
	for _, r := range rows {
		p := dayFile(dir, r.T)
		b, ok := byFile[p]
		if !ok {
			b = &strings.Builder{}
			byFile[p] = b
			order = append(order, p)
		}
		j, _ := json.Marshal(r)
		b.Write(j)
		b.WriteByte('\n')
	}
	for _, p := range order { // 1 日 1 ファイルへ 1 回の追記
		f, err := os.OpenFile(p, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0644)
		if err != nil {
			return err
		}
		_, err = f.WriteString(byFile[p].String())
		if cerr := f.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// retain は keep_days より古い日のファイルと、合計が max_mb を超える分（古い日から）を消す。
func (l *loadRecorder) retain(keepDays, maxMB int, now time.Time) (removed int) {
	files, _ := filepath.Glob(filepath.Join(l.directory(), "load-*.jsonl"))
	sort.Strings(files)
	cut := "load-" + now.UTC().AddDate(0, 0, -keepDays).Format("20060102") + ".jsonl"
	var keep []string
	for _, p := range files {
		if filepath.Base(p) < cut {
			if os.Remove(p) == nil {
				removed++
			}
			continue
		}
		keep = append(keep, p)
	}
	var total int64
	sizes := map[string]int64{}
	for _, p := range keep {
		if st, err := os.Stat(p); err == nil {
			sizes[p] = st.Size()
			total += st.Size()
		}
	}
	for i := 0; i < len(keep)-1 && total > int64(maxMB)*1024*1024; i++ { // 今日のファイルは残す
		if os.Remove(keep[i]) == nil {
			removed++
		}
		total -= sizes[keep[i]]
	}
	return removed
}

// feed は t が since より大きい点を古い順に limit 件まで（ファイルの分＋まだ書いていないメモリの分）。
func (l *loadRecorder) feed(since int64, limit int) (rows []loadSample, hasMore bool) {
	if limit < 1 || limit > 5000 {
		limit = 5000
	}
	seen := map[int64]loadSample{}
	files, _ := filepath.Glob(filepath.Join(l.directory(), "load-*.jsonl"))
	sort.Strings(files)
	firstDay := "load-" + time.Unix(since, 0).UTC().Format("20060102") + ".jsonl"
	for _, p := range files {
		if filepath.Base(p) < firstDay {
			continue
		}
		f, err := os.Open(p)
		if err != nil {
			continue
		}
		sc := bufio.NewScanner(f)
		sc.Buffer(make([]byte, 64*1024), 1<<20)
		for sc.Scan() {
			var r loadSample
			if json.Unmarshal(sc.Bytes(), &r) == nil && r.T > since {
				seen[r.T] = r
			}
		}
		f.Close()
	}
	l.mu.Lock()
	for _, r := range l.pending {
		if r.T > since {
			seen[r.T] = r
		}
	}
	l.mu.Unlock()
	ts := make([]int64, 0, len(seen))
	for t := range seen {
		ts = append(ts, t)
	}
	sort.Slice(ts, func(i, j int) bool { return ts[i] < ts[j] })
	if len(ts) > limit {
		ts, hasMore = ts[:limit], true
	}
	for _, t := range ts {
		rows = append(rows, seen[t])
	}
	return rows, hasMore
}

func (l *loadRecorder) status() map[string]any {
	l.mu.Lock()
	defer l.mu.Unlock()
	var disk int64
	files, _ := filepath.Glob(filepath.Join(l.directory(), "load-*.jsonl"))
	for _, p := range files {
		if st, err := os.Stat(p); err == nil {
			disk += st.Size()
		}
	}
	s := remoteAuthState.loadSettings()
	var selfAvg float64
	for _, r := range l.pending {
		selfAvg += r.SelfMs
	}
	if n := len(l.pending); n > 0 {
		selfAvg /= float64(n)
	}
	return map[string]any{
		"pending_samples": len(l.pending), "files": len(files), "disk_bytes": disk, "flush_minutes": s.FlushMinutes,
		"keep_days": s.KeepDays, "max_mb": s.MaxMB, "flushes": l.flushes, "last_flush_at": l.lastFlushAt.Unix(), "self_ms_avg_pending": rounded(selfAvg, 1000),
	}
}
