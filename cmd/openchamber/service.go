package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"strconv"
	"sync"
	"time"
)

const (
	StatusStopped         = "stopped"
	StatusStarting        = "starting"
	StatusRunning         = "running"
	StatusBuilding        = "building"
	StatusSnapshotting    = "snapshotting"
	serviceStartupTimeout = 5 * time.Minute
)

type ServiceState struct {
	mu            sync.RWMutex
	status        string
	generation    uint64
	targetVersion string
	startTime     time.Time
	lastMessage   string
	changes       events
}

var state = &ServiceState{status: StatusStopped}

func (s *ServiceState) SetStatus(status, msg string) {
	s.mu.Lock()
	oldStatus := s.status
	changed := oldStatus != status || s.lastMessage != msg
	if oldStatus != status {
		s.generation++
	}
	if status == StatusRunning && oldStatus != status {
		s.startTime = time.Now()
	}
	s.status, s.lastMessage = status, msg
	if status != StatusBuilding {
		s.targetVersion = ""
	}
	s.mu.Unlock()
	if changed {
		LogInfo("[状态] %s → %s: %s", oldStatus, status, msg)
		s.Poke()
		if oldStatus != status && workspaceEvents.active() {
			wake(wakeWorkspaceCh)
		}
	}
}

func (s *ServiceState) SetTargetVersion(version string) {
	s.mu.Lock()
	s.targetVersion = version
	s.mu.Unlock()
	s.Poke()
}

func (s *ServiceState) Status() string { s.mu.RLock(); defer s.mu.RUnlock(); return s.status }

func (s *ServiceState) Snapshot() (status, uptime, lastMsg, targetVersion string, startedAt int64) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	status, lastMsg, targetVersion = s.status, s.lastMessage, s.targetVersion
	if status == StatusRunning && !s.startTime.IsZero() {
		startedAt = s.startTime.Unix()
		uptime = formatDuration(time.Since(s.startTime))
	}
	return
}

func (s *ServiceState) Poke() { s.changes.notify() }

func InitService() {
	StartUsageSampler()
	maintenanceMu.Lock()
	deploymentActive.Store(true)
	go func() {
		defer maintenanceMu.Unlock()
		defer func() { deploymentActive.Store(false); state.Poke() }()
		if !recoverDeployment() {
			return
		}
		state.SetStatus(StatusStopped, "")
		launch, err := inspectRuntime(runtimeDir)
		if err != nil {
			refreshVersion()
			LogInfo("[部署] OpenChamber 尚未部署，请选择发布版本在线部署")
			return
		}
		cfg := GetConfig()
		if cfg.Version != launch.WebVersion {
			SetVersion(launch.WebVersion)
		}
		if cfg.LastRunState == StatusRunning {
			if err = checkMaintenanceRecovery(); err == nil {
				err = launch.start()
			}
			if err != nil {
				state.SetStatus(StatusStopped, "启动失败: "+err.Error())
			}
		}
	}()
}

func controlService(action string) error {
	if !maintenanceMu.TryLock() {
		return fmt.Errorf("正在执行服务操作或维护任务，请稍候")
	}
	defer maintenanceMu.Unlock()
	if action == "stop" || action == "restart" {
		stopAndWait()
	}
	if action == "stop" {
		SetLastRunState(StatusStopped)
		return nil
	}
	return startService()
}

func startService() error {
	if appContext.Err() != nil {
		return fmt.Errorf("应用正在停止")
	}
	if err := checkMaintenanceRecovery(); err != nil {
		return err
	}
	return startPreparedService()
}

func startPreparedService() error {
	launch, err := inspectRuntime(runtimeDir)
	if err != nil {
		return fmt.Errorf("运行环境未就绪或核心依赖缺失: %w", err)
	}
	return launch.start()
}

func (launch runtimeLaunch) start() error {
	if err := appContext.Err(); err != nil {
		return err
	}
	procMu.Lock()
	defer procMu.Unlock()
	switch state.Status() {
	case StatusBuilding, StatusSnapshotting:
		return fmt.Errorf("正在执行维护任务，请稍候再试")
	case StatusStarting:
		return fmt.Errorf("服务正在启动中")
	case StatusRunning:
		return fmt.Errorf("服务已在运行中")
	}
	if err := checkRuntimePrerequisites(launch.NodeEngine); err != nil {
		return err
	}
	cleanupServiceLocked()
	cfg := GetConfig()
	cmd := exec.Command(nodeBin(), launch.cliPath, "serve", "--foreground", "--host", "127.0.0.1", "--port", strconv.Itoa(cfg.GetServerPort()))
	cmd.Dir = globalHomeDir
	output := NewLogWriter()
	cmd.Stdout, cmd.Stderr = output, output
	cmd.Env = runtimeEnv()
	// Descendants can outlive the Node process and keep its output pipes open.
	cmd.WaitDelay = 5 * time.Second
	setProcessGroup(cmd)
	if err := cmd.Start(); err != nil {
		output.Flush()
		state.SetStatus(StatusStopped, "启动失败: "+err.Error())
		return err
	}
	mp := &managedProcess{cmd: cmd, done: make(chan struct{})}
	process = mp
	if err := os.WriteFile(pidFilePath(), []byte(strconv.Itoa(mp.Pid())), 0600); err != nil {
		mp.stopRequested = true
		killProcessTree(mp.Pid())
		_ = cmd.Wait()
		output.Flush()
		process = nil
		return fmt.Errorf("写入服务 PID 失败: %w", err)
	}
	state.SetStatus(StatusStarting, fmt.Sprintf("主进程已启动 (PID=%d)，等待 OpenChamber 与 OpenCode 就绪", mp.Pid()))
	go waitAndActivateReverseProxy(mp, cfg.GetServerPort(), launch.WebVersion)
	go waitServiceExit(mp, output)
	return nil
}

func waitServiceExit(mp *managedProcess, output *LineLogWriter) {
	err := mp.cmd.Wait()
	output.Flush()
	procMu.Lock()
	defer procMu.Unlock()
	close(mp.done)
	if process != mp {
		return
	}
	process = nil
	removePidFileIfMatches(mp.Pid())
	stopReverseProxy()
	if mp.stopRequested {
		return
	}
	cleanupServiceProcesses()
	if err != nil {
		LogWarning("[进程] OpenChamber 退出: %s", err)
	}
	if status := state.Status(); status != StatusBuilding && status != StatusSnapshotting {
		state.SetStatus(StatusStopped, "OpenChamber 服务进程已退出，请查看运行日志")
	}
}

func stopAndWait() {
	procMu.Lock()
	mp := process
	if mp != nil {
		mp.stopRequested = true
	}
	procMu.Unlock()
	stopReverseProxy()
	if mp == nil {
		cleanupServiceProcesses()
		if status := state.Status(); status != StatusBuilding && status != StatusSnapshotting {
			state.SetStatus(StatusStopped, "")
		}
		return
	}
	// 先让官方服务关闭 OpenCode 及其独立进程组，再清理宿主进程组。
	_ = signalService(mp.Pid())
	select {
	case <-mp.done:
	case <-time.After(15 * time.Second):
		killProcessTree(mp.Pid())
	}
	_ = killProcessGroup(mp.Pid())
	cleanupServiceProcesses()
	procMu.Lock()
	if process == mp {
		process = nil
	}
	removePidFileIfMatches(mp.Pid())
	procMu.Unlock()
	if status := state.Status(); status != StatusBuilding && status != StatusSnapshotting {
		state.SetStatus(StatusStopped, "")
	}
}

func formatDuration(d time.Duration) string {
	total := int(d.Round(time.Second).Seconds())
	h, m, s := total/3600, total/60%60, total%60
	if h > 0 {
		return fmt.Sprintf("%d小时%d分%d秒", h, m, s)
	}
	if m > 0 {
		return fmt.Sprintf("%d分%d秒", m, s)
	}
	return fmt.Sprintf("%d秒", s)
}

func waitAndActivateReverseProxy(mp *managedProcess, port int, version string) {
	// 在原有每秒一次的就绪检查前加两次早期探测，避免后续检查整体推迟。
	ticker := time.NewTicker(250 * time.Millisecond)
	probes := 0
	defer ticker.Stop()
	timeout := time.NewTimer(serviceStartupTimeout)
	defer timeout.Stop()
	for {
		select {
		case <-mp.done:
			return
		case <-appContext.Done():
			return
		case <-timeout.C:
			if deploymentActive.Load() {
				return
			}
			maintenanceMu.Lock()
			procMu.Lock()
			isCurrent := process == mp && !mp.stopRequested
			procMu.Unlock()
			if isCurrent {
				stopAndWait()
				state.SetStatus(StatusStopped, "服务就绪探测超时，请查看 OpenChamber 与 OpenCode 运行日志")
			}
			maintenanceMu.Unlock()
			return
		case <-ticker.C:
			if !isServiceHealthy(port, version) {
				probes++
				if probes == 2 {
					ticker.Reset(500 * time.Millisecond)
				} else if probes == 3 {
					ticker.Reset(time.Second)
				}
				continue
			}
			procMu.Lock()
			if process == mp && !mp.stopRequested {
				if err := startReverseProxy(); err != nil {
					LogWarning("[代理] 独立端口启动失败: %s", err)
					state.SetStatus(StatusRunning, "独立代理端口不可用: "+err.Error())
				} else {
					state.SetStatus(StatusRunning, "")
				}
				SetLastRunState(StatusRunning)
			}
			procMu.Unlock()
			return
		}
	}
}

func isServiceHealthy(port int, version string) bool {
	client := &http.Client{Transport: localTransport, Timeout: 2 * time.Second}
	resp, err := client.Get(fmt.Sprintf("http://127.0.0.1:%d/health", port))
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	var health struct {
		Status          string `json:"status"`
		Version         string `json:"openchamberVersion"`
		OpenCodeRunning bool   `json:"openCodeRunning"`
		IsOpenCodeReady bool   `json:"isOpenCodeReady"`
	}
	return resp.StatusCode == http.StatusOK && json.NewDecoder(resp.Body).Decode(&health) == nil &&
		health.Status == "ok" && health.Version == version && health.OpenCodeRunning && health.IsOpenCodeReady
}
