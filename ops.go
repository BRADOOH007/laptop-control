package main

// Windows operations: process listing (native), kill/start, temp cleanup,
// recycle bin, workstation lock. Everything is Windows-only by nature.

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"
	"unsafe"
)

type ProcInfo struct {
	PID    uint32  `json:"pid"`
	Name   string  `json:"name"`
	CPU    float64 `json:"cpu"`
	Memory int64   `json:"memory"`
}

// processNames is a fast native snapshot (Toolhelp), no shell.
func processNames() []string {
	snap, err := syscall.CreateToolhelp32Snapshot(syscall.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return nil
	}
	defer syscall.CloseHandle(snap)
	var entry syscall.ProcessEntry32
	entry.Size = uint32(unsafe.Sizeof(entry))
	var names []string
	for syscall.Process32Next(snap, &entry) == nil {
		names = append(names, strings.ToLower(syscall.UTF16ToString(entry.ExeFile[:])))
	}
	return names
}

func processRunning(name string) bool {
	want := strings.ToLower(strings.TrimSuffix(strings.TrimSuffix(name, ".exe"), ".EXE"))
	for _, n := range processNames() {
		if strings.TrimSuffix(n, ".exe") == want {
			return true
		}
	}
	return false
}

func psCommand(script string) ([]byte, error) {
	cmd := exec.Command("powershell", "-NoProfile", "-NonInteractive", "-Command", script)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	return cmd.Output()
}

// listProcesses returns processes with CPU seconds and working set, sorted by
// memory. Uses PowerShell CIM for the rich fields (fast enough for a UI list).
func listProcesses() ([]ProcInfo, error) {
	raw, err := psCommand(`Get-Process | Where-Object { $_.Id -gt 4 } | Select-Object Id,ProcessName,CPU,WorkingSet64 | ConvertTo-Json -Compress`)
	if err != nil {
		return nil, err
	}
	var items []struct {
		Id           int     `json:"Id"`
		ProcessName  string  `json:"ProcessName"`
		CPU          float64 `json:"CPU"`
		WorkingSet64 int64   `json:"WorkingSet64"`
	}
	text := strings.TrimSpace(string(raw))
	if strings.HasPrefix(text, "{") {
		text = "[" + text + "]"
	}
	if err := json.Unmarshal([]byte(text), &items); err != nil {
		return nil, err
	}
	out := make([]ProcInfo, 0, len(items))
	for _, it := range items {
		out = append(out, ProcInfo{PID: uint32(it.Id), Name: it.ProcessName, CPU: it.CPU, Memory: it.WorkingSet64})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Memory > out[j].Memory })
	return out, nil
}

func killProcess(pid uint32) error {
	cmd := exec.Command("taskkill", "/F", "/T", "/PID", fmt.Sprint(pid))
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("taskkill: %v (%s)", err, strings.TrimSpace(string(out)))
	}
	return nil
}

func killByName(name string) int {
	cmd := exec.Command("taskkill", "/F", "/T", "/IM", name)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	out, _ := cmd.CombinedOutput()
	text := string(out)
	killed := strings.Count(text, "SUCCESS")
	if killed == 0 && !strings.Contains(text, "SUCCESS") {
		return 0
	}
	return killed
}

func startApp(path string) error {
	if path == "" {
		return fmt.Errorf("empty path")
	}
	if !filepath.IsAbs(path) {
		return fmt.Errorf("needs a full path: %s", path)
	}
	cmd := exec.Command("cmd", "/c", "start", "", path)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	return cmd.Start()
}

func lockWorkstation() error {
	cmd := exec.Command("rundll32.exe", "user32.dll,LockWorkStation")
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	return cmd.Run()
}

// cleanTemp deletes unlocked files under the user temp dirs and reports what
// it freed. Locked files (running apps) are skipped, never forced.
func cleanTemp() (freedMB float64, removed, skipped int, errs []string) {
	dirs := []string{os.Getenv("TEMP"), filepath.Join(os.Getenv("LOCALAPPDATA"), "Temp")}
	seen := map[string]bool{}
	for _, dir := range dirs {
		if dir == "" || seen[strings.ToLower(dir)] {
			continue
		}
		seen[strings.ToLower(dir)] = true
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, e := range entries {
			full := filepath.Join(dir, e.Name())
			if e.IsDir() {
				size, n, s, errList := cleanDir(full)
				freedMB += size
				removed += n
				skipped += s
				errs = append(errs, errList...)
				continue
			}
			fi, err := e.Info()
			if err != nil || fi.ModTime().After(time.Now().Add(-5*time.Minute)) {
				skipped++
				continue
			}
			if os.Remove(full) == nil {
				removed++
				freedMB += float64(fi.Size()) / (1024 * 1024)
			} else {
				skipped++
			}
		}
	}
	return freedMB, removed, skipped, errs
}

func cleanDir(dir string) (freedMB float64, removed, skipped int, errs []string) {
	filepath.Walk(dir, func(path string, info os.FileInfo, err error) error {
		if err != nil || info == nil {
			return nil
		}
		if info.IsDir() {
			return nil
		}
		if info.ModTime().After(time.Now().Add(-5 * time.Minute)) {
			skipped++
			return nil
		}
		if os.Remove(path) == nil {
			removed++
			freedMB += float64(info.Size()) / (1024 * 1024)
		} else {
			skipped++
		}
		return nil
	})
	_ = os.RemoveAll(dir)
	return freedMB, removed, skipped, errs
}

func emptyRecycleBin() error {
	_, err := psCommand(`Clear-RecycleBin -Force -ErrorAction SilentlyContinue; "ok"`)
	return err
}

// systemStats: uptime + memory for /status.
func systemStats() string {
	raw, err := psCommand(`$os = Get-CimInstance Win32_OperatingSystem; $up = (Get-Date) - $os.LastBootUpTime; "uptime=" + [int]$up.TotalMinutes + "min freeMB=" + [int]($os.FreePhysicalMemory/1024) + " totalMB=" + [int]($os.TotalVisibleMemorySize/1024)`)
	if err != nil {
		return "stats unavailable"
	}
	return strings.TrimSpace(string(raw))
}
