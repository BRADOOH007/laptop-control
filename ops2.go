package main

// Phase-2 Windows operations: screen capture, Wi-Fi based location, boot
// auto-start and Telegram file downloads.

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// screenshot captures the primary display to a PNG.
func screenshot(path string) error {
	script := `Add-Type -AssemblyName System.Windows.Forms,System.Drawing
$b = [System.Windows.Forms.Screen]::PrimaryScreen.Bounds
$bmp = New-Object System.Drawing.Bitmap $b.Width, $b.Height
$g = [System.Drawing.Graphics]::FromImage($bmp)
$g.CopyFromScreen($b.Location, [System.Drawing.Point]::Empty, $b.Size)
$bmp.Save("` + strings.ReplaceAll(path, `\`, `\\`) + `", [System.Drawing.Imaging.ImageFormat]::Png)
"ok"`
	cmd := exec.Command("powershell", "-NoProfile", "-NonInteractive", "-Command", script)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("screenshot: %v (%s)", err, strings.TrimSpace(string(out))[:120])
	}
	if _, statErr := os.Stat(path); statErr != nil {
		return fmt.Errorf("screenshot produced no file")
	}
	return nil
}

// wifiScan lists nearby Wi-Fi BSSIDs via netsh.
func wifiScan() ([]string, []string) {
	cmd := exec.Command("netsh", "wlan", "show", "networks", "mode=bssid")
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	out, err := cmd.Output()
	if err != nil {
		return nil, nil
	}
	bssidRe := regexp.MustCompile(`(?i)BSSID\s+\d+\s*:\s*([0-9a-f]{2}(:[0-9a-f]{2}){5})`)
	ssidRe := regexp.MustCompile(`(?m)^SSID\s+\d+\s*:\s*(.+)$`)
	var bssids, ssids []string
	for _, m := range bssidRe.FindAllStringSubmatch(string(out), -1) {
		bssids = append(bssids, strings.ToUpper(m[1]))
	}
	for _, m := range ssidRe.FindAllStringSubmatch(string(out), -1) {
		if s := strings.TrimSpace(m[1]); s != "" {
			ssids = append(ssids, s)
		}
	}
	return bssids, ssids
}

// wifiLocation resolves the laptop's rough position from nearby Wi-Fi via
// BeaconDB (free community geolocation). Returns lat, lon, accuracy, err.
func wifiLocation() (float64, float64, float64, error) {
	bssids, _ := wifiScan()
	if len(bssids) == 0 {
		return 0, 0, 0, fmt.Errorf("no Wi-Fi networks visible (adapter off or wired only)")
	}
	type ap struct {
		MACAddress     string `json:"macAddress"`
		SignalStrength int    `json:"signalStrength"`
	}
	aps := make([]ap, 0, len(bssids))
	for _, m := range bssids {
		aps = append(aps, ap{MACAddress: m, SignalStrength: -60})
	}
	payload, _ := json.Marshal(map[string]any{"wifiAccessPoints": aps})
	client := &http.Client{Timeout: 15 * time.Second}
	resp, err := client.Post("https://api.beacondb.net/v1/geolocate", "application/json", strings.NewReader(string(payload)))
	if err != nil {
		return 0, 0, 0, err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != 200 {
		return 0, 0, 0, fmt.Errorf("location service http %d", resp.StatusCode)
	}
	var out struct {
		Location struct {
			Lat float64 `json:"lat"`
			Lng float64 `json:"lng"`
		} `json:"location"`
		Accuracy float64 `json:"accuracy"`
	}
	if err := json.Unmarshal(raw, &out); err != nil || out.Location.Lat == 0 {
		return 0, 0, 0, fmt.Errorf("location not resolved")
	}
	return out.Location.Lat, out.Location.Lng, out.Accuracy, nil
}

func mapsLink(lat, lon float64) string {
	return fmt.Sprintf("https://maps.google.com/?q=%.5f,%.5f", lat, lon)
}

// ipLocation is the coarse fallback when Wi-Fi scanning is blocked: the public
// IP resolves to a city-level position with no permissions needed.
func ipLocation() (float64, float64, string, error) {
	client := &http.Client{Timeout: 10 * time.Second}
	resp, err := client.Get("https://ipinfo.io/json")
	if err != nil {
		return 0, 0, "", err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	var out struct {
		Loc     string `json:"loc"`
		City    string `json:"city"`
		Region  string `json:"region"`
		Country string `json:"country"`
	}
	if err := json.Unmarshal(raw, &out); err != nil || out.Loc == "" {
		return 0, 0, "", fmt.Errorf("ip location not resolved")
	}
	parts := strings.Split(out.Loc, ",")
	if len(parts) != 2 {
		return 0, 0, "", fmt.Errorf("bad ip location")
	}
	lat, err1 := strconv.ParseFloat(parts[0], 64)
	lon, err2 := strconv.ParseFloat(parts[1], 64)
	if err1 != nil || err2 != nil {
		return 0, 0, "", fmt.Errorf("bad ip location")
	}
	label := strings.Trim(strings.Join([]string{out.City, out.Region, out.Country}, ", "), ", ")
	return lat, lon, label, nil
}

// setAutoStart registers (or removes) the bot at user login via the Run key.
func setAutoStart(enable bool) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	key := `HKCU\Software\Microsoft\Windows\CurrentVersion\Run`
	if enable {
		value := "\"" + exe + "\" --bot"
		cmd := exec.Command("reg", "add", key, "/v", "LaptopControl", "/t", "REG_SZ", "/d", value, "/f")
		cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
		out, err := cmd.CombinedOutput()
		if err != nil {
			return fmt.Errorf("reg add: %v (%s)", err, strings.TrimSpace(string(out)))
		}
		return nil
	}
	cmd := exec.Command("reg", "delete", key, "/v", "LaptopControl", "/f")
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	_ = cmd.Run()
	return nil
}

func autoStartInstalled() bool {
	cmd := exec.Command("reg", "query", `HKCU\Software\Microsoft\Windows\CurrentVersion\Run`, "/v", "LaptopControl")
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	return cmd.Run() == nil
}

// downloadTelegramFile fetches a file the bot received into dir.
func downloadTelegramFile(token, fileID, dir string) (string, error) {
	client := &http.Client{Timeout: 120 * time.Second}
	resp, err := client.Get("https://api.telegram.org/bot" + token + "/getFile?file_id=" + fileID)
	if err != nil {
		return "", err
	}
	raw, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	var out struct {
		Ok     bool `json:"ok"`
		Result struct {
			FilePath string `json:"file_path"`
		} `json:"result"`
	}
	if err := json.Unmarshal(raw, &out); err != nil || !out.Ok || out.Result.FilePath == "" {
		return "", fmt.Errorf("getFile rejected")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	target := filepath.Join(dir, filepath.Base(out.Result.FilePath))
	fileResp, err := client.Get("https://api.telegram.org/file/bot" + token + "/" + out.Result.FilePath)
	if err != nil {
		return "", err
	}
	defer fileResp.Body.Close()
	if fileResp.StatusCode != 200 {
		return "", fmt.Errorf("file download http %d", fileResp.StatusCode)
	}
	f, err := os.Create(target)
	if err != nil {
		return "", err
	}
	defer f.Close()
	n, err := io.Copy(f, fileResp.Body)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%s (%d bytes)", target, n), nil
}

// runShell executes a command line with cmd /c and returns combined output.
func runShell(command string) (string, error) {
	cmd := exec.Command("cmd", "/c", command)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	out, err := cmd.CombinedOutput()
	text := string(out)
	if len(text) > 3500 {
		text = text[:3500] + "…(truncated)"
	}
	return text, err
}

func uptimeLine(start time.Time) string {
	d := time.Since(start)
	h := int(d.Hours())
	return fmt.Sprintf("uptime %dh%02dm", h, int(d.Minutes())%60)
}

var _ = strconv.Itoa
