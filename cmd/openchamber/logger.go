package main

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	maxLogSize     = 3 * 1024 * 1024 // 3MB
	maxBackups     = 3               // 保留 3 份历史轮转文件
	maxLogLineSize = 128 * 1024
)

var (
	logMu          sync.Mutex
	logFile        *os.File
	logFilePathVal string
	currentLogSize int64
	nextRotation   time.Time
	logSubs        = map[chan LogChunk]struct{}{}
	logSequence    uint64
)

type LogChunk struct {
	Sequence uint64
	Text     string
	Reset    bool
}

func InitLogger() {
	_ = os.MkdirAll(globalPkgVar, 0755)
	logFilePathVal = filepath.Join(globalPkgVar, "openchamber.log")

	logMu.Lock()
	defer logMu.Unlock()

	_ = openLogLocked(os.O_APPEND)
}

func openLogLocked(flags int) error {
	var err error
	logFile, err = os.OpenFile(logFilePathVal, os.O_CREATE|os.O_WRONLY|flags, 0600)
	if err != nil {
		return err
	}
	currentLogSize = 0
	if info, err := logFile.Stat(); err == nil {
		currentLogSize = info.Size()
	}
	nextRotation = time.Time{}
	return nil
}

func resetLogLocked(flags int) error {
	if logFile != nil {
		_ = logFile.Close()
	}
	if err := openLogLocked(flags); err != nil {
		return err
	}
	broadcastLogLocked(LogChunk{Reset: true})
	return nil
}

// cleanOldBackups 清理超出数量的最旧历史归档，保持最新 maxBackups 份
func cleanOldBackups(dir string) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	var backups []string
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		if (strings.HasPrefix(name, "openchamber-") && strings.HasSuffix(name, ".log")) || strings.HasPrefix(name, "openchamber.log.") {
			backups = append(backups, name)
		}
	}
	sort.Strings(backups)
	for len(backups) > maxBackups {
		_ = os.Remove(filepath.Join(dir, backups[0]))
		backups = backups[1:]
	}
}

// rotateLocked 在持有 logMu 时执行日志轮转（以创建日期时间命名历史归档）
func rotateLocked() {
	dir := filepath.Dir(logFilePathVal)
	nowStr := time.Now().Format("2006-01-02_15-04-05")
	backupPath := filepath.Join(dir, fmt.Sprintf("openchamber-%s.log", nowStr))
	if _, err := os.Stat(backupPath); err == nil {
		backupPath = filepath.Join(dir, fmt.Sprintf("openchamber-%s_%d.log", nowStr, time.Now().Nanosecond()/1000))
	}

	if err := os.Rename(logFilePathVal, backupPath); err != nil {
		// Keep writing to the existing file. Truncating it here would discard
		// the entire history if the rotation rename failed.
		fmt.Fprintf(os.Stderr, "[日志] 轮转失败: %s\n", err)
		nextRotation = time.Now().Add(time.Minute)
		return
	}
	cleanOldBackups(dir)
	_ = resetLogLocked(os.O_APPEND)
}

// ClearLogs 仅清空当前活跃日志文件
func ClearLogs() error {
	logMu.Lock()
	defer logMu.Unlock()
	return resetLogLocked(os.O_TRUNC)
}

// 文件写入、序号与订阅快照共用 logMu，慢客户端丢包后重新取快照。
func broadcastLogLocked(chunk LogChunk) {
	logSequence++
	chunk.Sequence = logSequence
	for ch := range logSubs {
		select {
		case ch <- chunk:
		default:
			select {
			case <-ch:
			default:
			}
			select {
			case ch <- LogChunk{Sequence: chunk.Sequence, Reset: true}:
			default:
			}
		}
	}
}

// SubscribeLog 订阅日志增量，返回的函数用于取消订阅
func SubscribeLog(buf int) (<-chan LogChunk, func()) {
	ch := make(chan LogChunk, buf)
	logMu.Lock()
	logSubs[ch] = struct{}{}
	logMu.Unlock()
	return ch, func() {
		logMu.Lock()
		delete(logSubs, ch)
		logMu.Unlock()
	}
}

func readLogSnapshot(limit int) (LogSnapshot, error) {
	logMu.Lock()
	defer logMu.Unlock()
	lines, err := readLastNLines(logFilePathVal, limit)
	if os.IsNotExist(err) {
		lines, err = []string{}, nil
	}
	return LogSnapshot{Lines: lines, Sequence: logSequence}, err
}

func writeLogEntry(level, format string, args ...any) {
	writeLogOutput(level, fmt.Sprintf(format, args...))
}

var logLevelPrefixRe = regexp.MustCompile(`^\[\s*(?:INFO|WARN|WARNING|ERROR|FATAL)\s*\]\s*`)

func writeRawLogLine(msg string) {
	level := "None"
	content := msg
	if match := logLevelPrefixRe.FindString(msg); match != "" {
		level = strings.Trim(strings.TrimSpace(match), "[]")
		content = strings.TrimSpace(strings.TrimPrefix(msg, match))
	}
	writeLogOutput(level, content)
}

func writeLogOutput(level, content string) {
	entry := time.Now().Format(time.DateTime) + " [" + level + "] " + content + "\n"
	logMu.Lock()
	defer logMu.Unlock()

	if logFile != nil && currentLogSize+int64(len(entry)) >= maxLogSize && !time.Now().Before(nextRotation) {
		rotateLocked()
	}
	if logFile != nil {
		n, err := logFile.WriteString(entry)
		currentLogSize += int64(n)
		if err != nil {
			return
		}
	} else {
		_, _ = os.Stdout.WriteString(entry)
	}
	broadcastLogLocked(LogChunk{Text: entry})
}

func LogInfo(format string, args ...any) {
	writeLogEntry("INFO", format, args...)
}

func LogWarning(format string, args ...any) {
	writeLogEntry("WARN", format, args...)
}

func LogError(format string, args ...any) {
	writeLogEntry("ERROR", format, args...)
}

func LogFatal(format string, args ...any) {
	writeLogEntry("FATAL", format, args...)
	os.Exit(1)
}

var ansiRegex = regexp.MustCompile(`\x1b\[[0-9;?]*[a-zA-Z]|\x1b\([a-zA-Z]`)

func cleanLogLine(b []byte) string {
	s := string(b)
	s = ansiRegex.ReplaceAllString(s, "")
	s = strings.TrimRight(s, "\r\n ")
	s = strings.TrimLeft(s, "\r\n")
	return s
}

// LineLogWriter 行缓冲写入器，保留外部子进程原生输出
type LineLogWriter struct {
	mu        sync.Mutex
	buf       bytes.Buffer
	truncated bool
}

// NewLogWriter 创建保留外部输出格式的行缓冲写入器
func NewLogWriter() *LineLogWriter {
	return &LineLogWriter{}
}

func (w *LineLogWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	n := len(p)
	for len(p) > 0 {
		line, rest, complete := bytes.Cut(p, []byte{'\n'})
		remaining := maxLogLineSize - w.buf.Len()
		if len(line) > remaining {
			line = line[:remaining]
			w.truncated = true
		}
		w.buf.Write(line)
		if complete {
			w.flushLocked()
		}
		p = rest
	}
	return n, nil
}

// Flush 刷出缓冲区残留内容
func (w *LineLogWriter) Flush() {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.flushLocked()
}

func (w *LineLogWriter) flushLocked() {
	line := cleanLogLine(w.buf.Bytes())
	if w.truncated {
		line += " [日志行已截断]"
	}
	w.buf.Reset()
	w.truncated = false
	if line != "" {
		writeRawLogLine(line)
	}
}
