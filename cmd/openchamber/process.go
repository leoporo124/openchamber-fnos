package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

type managedProcess struct {
	cmd           *exec.Cmd
	stopRequested bool
	done          chan struct{}
}

func (mp *managedProcess) Pid() int {
	if mp == nil || mp.cmd == nil || mp.cmd.Process == nil {
		return 0
	}
	return mp.cmd.Process.Pid
}

var (
	procMu        sync.Mutex
	process       *managedProcess
	maintenanceMu sync.Mutex
)

func pidFilePath() string { return filepath.Join(globalPkgVar, "service.pid") }

func removePidFileIfMatches(pid int) {
	if data, err := os.ReadFile(pidFilePath()); err == nil && strings.TrimSpace(string(data)) == strconv.Itoa(pid) {
		if err := os.Remove(pidFilePath()); err != nil && !os.IsNotExist(err) {
			LogWarning("[进程] 删除 PID 文件失败: %s", err)
		}
	}
}

func setProcessGroup(cmd *exec.Cmd) { cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true} }
func signalService(pid int) error   { return syscall.Kill(pid, syscall.SIGTERM) }

func isProcessAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	err := syscall.Kill(pid, 0)
	return err == nil || err == syscall.EPERM
}

func killProcessGroup(pgid int) bool {
	if pgid <= 1 || pgid == syscall.Getpgrp() {
		return false
	}
	if err := syscall.Kill(-pgid, syscall.SIGTERM); err == syscall.ESRCH {
		return true
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if syscall.Kill(-pgid, 0) == syscall.ESRCH {
			return true
		}
		time.Sleep(50 * time.Millisecond)
	}
	if err := syscall.Kill(-pgid, syscall.SIGKILL); err != nil && err != syscall.ESRCH {
		LogWarning("[进程] 无法终止进程组 %d: %s", pgid, err)
	}
	return syscall.Kill(-pgid, 0) == syscall.ESRCH
}

func killProcessTree(pid int) {
	if pid <= 1 {
		return
	}
	if pgid, err := syscall.Getpgid(pid); err == nil && pgid == pid {
		killProcessGroup(pgid)
		return
	}
	if err := syscall.Kill(pid, syscall.SIGKILL); err != nil && err != syscall.ESRCH {
		LogWarning("[进程] 无法终止进程 %d: %s", pid, err)
	}
}

func packageRootName(path string) string {
	relative, err := filepath.Rel(globalPkgVar, filepath.Clean(path))
	if err != nil {
		return ""
	}
	root, _, _ := strings.Cut(relative, string(os.PathSeparator))
	return root
}

func isRuntimePath(path string) bool {
	if runtimeDir == "" {
		return false
	}
	if strings.HasPrefix(filepath.Clean(path), filepath.Clean(runtimeDir)+string(os.PathSeparator)) {
		return true
	}
	root := packageRootName(path)
	return isDeploymentDir(root) || isSnapshotDir(root)
}

func matchesProcessPath(pid int, matches func(string) bool) bool {
	if pid <= 1 {
		return false
	}
	if exe, err := os.Readlink(fmt.Sprintf("/proc/%d/exe", pid)); err == nil && matches(exe) {
		return true
	}
	if cwd, err := os.Readlink(fmt.Sprintf("/proc/%d/cwd", pid)); err == nil && matches(cwd) {
		return true
	}
	data, err := os.ReadFile(fmt.Sprintf("/proc/%d/cmdline", pid))
	if err != nil {
		return false
	}
	for _, arg := range strings.Split(string(data), "\x00") {
		if filepath.IsAbs(arg) && matches(arg) {
			return true
		}
	}
	return false
}

func cleanupServiceProcesses() {
	if err := cleanupProcesses(isRuntimePath, false); err != nil {
		LogWarning("[进程] 无法读取进程列表: %s", err)
	}
}

func cleanupProcesses(matches func(string) bool, verifyExit bool) error {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return err
	}
	for _, entry := range entries {
		pid, err := strconv.Atoi(entry.Name())
		if err != nil || pid == os.Getpid() || !matchesProcessPath(pid, matches) {
			continue
		}
		killProcessTree(pid)
		if verifyExit && matchesProcessPath(pid, matches) {
			return fmt.Errorf("安装进程 %d 尚未退出", pid)
		}
	}
	return nil
}

func cleanupServiceLocked() {
	cleanupServiceProcesses()
	if err := os.Remove(pidFilePath()); err != nil && !os.IsNotExist(err) {
		LogWarning("[进程] 清理 PID 文件失败: %s", err)
	}
}

func GetActiveServicePID() int {
	procMu.Lock()
	defer procMu.Unlock()
	if process != nil && isProcessAlive(process.Pid()) {
		return process.Pid()
	}
	return 0
}

type procSample struct{ ticks, total uint64 }
type UsageStats struct {
	Cpu    string `json:"cpu"`
	Memory string `json:"memory"`
}

var (
	usageCacheMu            sync.RWMutex
	cachedCPU, cachedMemory = "-", "-"
	usageEvents             events
	wakeUsageCh             = make(chan struct{}, 1)
	lastSample              procSample
	lastSamplePID           int
)

func GetCachedServiceUsage() (string, string) {
	usageCacheMu.RLock()
	defer usageCacheMu.RUnlock()
	return cachedCPU, cachedMemory
}

func StartUsageSampler() {
	go func() {
		ticker := time.NewTicker(time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-appContext.Done():
				return
			case <-ticker.C:
			case <-wakeUsageCh:
			}
			if !usageEvents.active() {
				continue
			}
			cpu, memory := calculateServiceUsage(GetActiveServicePID())
			usageCacheMu.Lock()
			cachedCPU, cachedMemory = cpu, memory
			usageCacheMu.Unlock()
			usageEvents.notify()
		}
	}()
}

func readSystemTotalJiffies() uint64 {
	file, err := os.Open("/proc/stat")
	if err != nil {
		return 0
	}
	defer file.Close()
	// The first line is the aggregate; guest time is included in user/nice.
	var buf [512]byte
	n, _ := file.Read(buf[:])
	line, _, ok := strings.Cut(string(buf[:n]), "\n")
	if !ok || !strings.HasPrefix(line, "cpu ") {
		return 0
	}
	var total uint64
	fields := strings.Fields(line)
	for _, field := range fields[1:min(9, len(fields))] {
		value, _ := strconv.ParseUint(field, 10, 64)
		total += value
	}
	return total
}

func readProcessUsage(pid int) (ticks, rssKB uint64) {
	data, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		return 0, 0
	}
	// comm may contain spaces and ')'. After it, stat fields 14, 15 and 24
	// give user time, system time and resident pages in the same sample.
	line := string(data)
	end := strings.LastIndexByte(line, ')')
	fields := strings.Fields(line[end+1:])
	if end < 0 || len(fields) < 22 {
		return 0, 0
	}
	user, _ := strconv.ParseUint(fields[11], 10, 64)
	system, _ := strconv.ParseUint(fields[12], 10, 64)
	pages, _ := strconv.ParseUint(fields[21], 10, 64)
	return user + system, pages * uint64(os.Getpagesize()/1024)
}

func getFamilyPids(rootPID int) []int {
	if rootPID <= 0 {
		return nil
	}
	pids := []int{rootPID}
	data, err := os.ReadFile(fmt.Sprintf("/proc/%d/task/%d/children", rootPID, rootPID))
	if err != nil {
		return pids
	}
	for _, field := range strings.Fields(string(data)) {
		if child, err := strconv.Atoi(field); err == nil && child > 0 {
			pids = append(pids, getFamilyPids(child)...)
		}
	}
	return pids
}

func calculateServiceUsage(pid int) (string, string) {
	if pid <= 0 {
		lastSamplePID = 0
		return "-", "-"
	}
	var ticks, rss uint64
	for _, child := range getFamilyPids(pid) {
		childTicks, childRSS := readProcessUsage(child)
		ticks += childTicks
		rss += childRSS
	}
	total := readSystemTotalJiffies()
	memory := fmt.Sprintf("%.1f MB", float64(rss)/1024)
	if rss >= 1024*1024 {
		memory = fmt.Sprintf("%.1f GB", float64(rss)/(1024*1024))
	}
	cpu := 0.0
	if pid == lastSamplePID && total > lastSample.total && ticks >= lastSample.ticks {
		cpu = float64(ticks-lastSample.ticks) * 100 / float64(total-lastSample.total)
	}
	if cpu > 100 {
		cpu = 100
	}
	lastSamplePID, lastSample = pid, procSample{ticks: ticks, total: total}
	return fmt.Sprintf("%.1f%%", cpu), memory
}
