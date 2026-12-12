// Command fnpack builds the x86_64 fnOS package from the repository root.
package main

import (
	"bytes"
	"crypto/sha256"
	"embed"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"time"
)

//go:embed manifest ICON.PNG ICON_256.PNG app/ui/config cmd config wizard
var template embed.FS

const toolVersion = "1.2.3"

var toolHashes = map[string]string{
	"linux":   "54b97fa7b70968c4d05c79840f5daeff508957d0bb2062fdb0376d00d9615c93",
	"windows": "d7af4bd716b009c58f5bcd931615f39db121e7d4b75dc759e575c4fb2879b6ee",
}

// toolPath rechecks the pinned hash on every use, including offline builds.
func toolPath() (string, error) {
	digest, ok := toolHashes[runtime.GOOS]
	if !ok || runtime.GOARCH != "amd64" {
		return "", fmt.Errorf("fnpack requires a Linux or Windows x86_64 build host")
	}
	name := "fnpack-" + toolVersion + "-" + runtime.GOOS + "-amd64"
	local := os.Getenv("FNPACK_BIN")
	path := local
	if path == "" {
		cache, err := os.UserCacheDir()
		if err != nil {
			return "", err
		}
		path = filepath.Join(cache, "openchamber", name)
		if runtime.GOOS == "windows" {
			path += ".exe"
		}
	}
	data, err := os.ReadFile(path)
	if err == nil && fmt.Sprintf("%x", sha256.Sum256(data)) == digest {
		return filepath.Abs(path)
	}
	if err != nil && (!os.IsNotExist(err) || local != "") {
		return "", err
	}
	if local != "" {
		return "", fmt.Errorf("FNPACK_BIN: SHA-256 mismatch for %s", path)
	}
	fmt.Println("Downloading", name)
	client := http.Client{Timeout: 90 * time.Second}
	resp, err := client.Get("https://static2.fnnas.com/fnpack/" + name)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("download %s: %s", name, resp.Status)
	}
	// Both pinned tools are smaller than 4 MiB. Only publish a verified download.
	data, err = io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return "", err
	}
	if fmt.Sprintf("%x", sha256.Sum256(data)) != digest {
		return "", fmt.Errorf("download %s: SHA-256 mismatch", name)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return "", err
	}
	if err := writeOutput(path, data, 0700); err != nil {
		return "", err
	}
	return filepath.Abs(path)
}

// Build and download use a sibling temp file so failed writes leave the last good file intact.
func writeOutput(path string, data []byte, mode os.FileMode) error {
	f, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+"-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(data); err == nil {
		err = f.Chmod(mode)
	}
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(f.Name(), path)
}

func run(cmd *exec.Cmd) error {
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	return cmd.Run()
}

func build() error {
	tool, err := toolPath()
	if err != nil {
		return err
	}
	for _, args := range [][]string{{"ci", "--ignore-scripts", "--no-audit", "--no-fund"}, {"test"}, {"run", "build"}} {
		cmd := exec.Command("npm", args...)
		if runtime.GOOS == "windows" {
			cmd = exec.Command("cmd.exe", append([]string{"/d", "/c", "npm.cmd"}, args...)...)
		}
		cmd.Dir = "frontend"
		if err := run(cmd); err != nil {
			return err
		}
	}
	stage, err := os.MkdirTemp("", "openchamber-fpk-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)
	if err := os.CopyFS(stage, template); err != nil {
		return err
	}
	images := filepath.Join(stage, "app", "ui", "images")
	if err := os.MkdirAll(images, 0755); err != nil {
		return err
	}
	for from, to := range map[string]string{"ICON.PNG": "icon_64.png", "ICON_256.PNG": "icon_256.png"} {
		icon, err := template.ReadFile(from)
		if err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(images, to), icon, 0644); err != nil {
			return err
		}
	}
	if err := buildAppBinary(stage); err != nil {
		return err
	}
	pack := exec.Command(tool, "build")
	pack.Dir = stage
	if err := run(pack); err != nil {
		return err
	}
	raw, err := os.ReadFile(filepath.Join(stage, "openchamber.fpk"))
	if err != nil {
		return err
	}
	archive, err := normalizeArchive(bytes.NewReader(raw), true)
	if err != nil {
		return err
	}
	output := filepath.Join("fnpack", "openchamber.fpk")
	if err := writeOutput(output, archive, 0644); err != nil {
		return err
	}
	fmt.Println(output)
	return nil
}

// Map the Vite output into go:embed without deleting or replacing checkout files.
func buildAppBinary(stage string) error {
	dist := filepath.Join("frontend", "dist")
	webDir := filepath.Join("cmd", "openchamber", "web", "dist")
	entries, err := os.ReadDir(webDir)
	if err != nil || len(entries) != 1 || entries[0].Name() != "index.html" {
		return fmt.Errorf("expected only the tracked placeholder under %s", webDir)
	}
	replace := make(map[string]string)
	err = fs.WalkDir(os.DirFS(dist), ".", func(name string, entry fs.DirEntry, err error) error {
		if err == nil && !entry.IsDir() {
			replace[filepath.Join(webDir, name)] = filepath.Join(dist, name)
		}
		return err
	})
	if err != nil {
		return err
	}
	for _, required := range []string{"index.html", "assets/fnos-bridge.js"} {
		if replace[filepath.Join(webDir, required)] == "" {
			return fmt.Errorf("missing frontend output: %s", required)
		}
	}
	data, err := json.Marshal(map[string]any{"Replace": replace})
	if err != nil {
		return err
	}
	overlay := filepath.Join(stage, "embed.json")
	if err := os.WriteFile(overlay, data, 0600); err != nil {
		return err
	}
	defer os.Remove(overlay)
	output := filepath.Join(stage, "app", "bin", "openchamber")
	cmd := exec.Command("go", "build", "-overlay", overlay, "-mod=readonly", "-tags=nomsgpack", "-trimpath", "-buildvcs=false", "-ldflags=-s -w", "-o", output, "./cmd/openchamber")
	cmd.Env = append(os.Environ(), "GOOS=linux", "GOARCH=amd64", "CGO_ENABLED=0")
	return run(cmd)
}

func main() {
	if err := build(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
