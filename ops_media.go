package main

// Media capture: one camera frame (OpenCV through Python) and microphone
// recording (winmm via PowerShell C#), both saved to a file for the bot.

import (
	"fmt"
	"os"
	"os/exec"
	"strings"
	"syscall"
)

// photoCapture grabs one frame from the default camera.
func photoCapture(path string) error {
	script := fmt.Sprintf(`import sys
try:
    import cv2
except Exception:
    sys.exit("opencv_not_installed")
cap = cv2.VideoCapture(0, cv2.CAP_DSHOW)
if not cap.isOpened():
    sys.exit("camera_busy_or_missing")
ok, frame = cap.read()
cap.release()
if not ok:
    sys.exit("camera_read_failed")
if not cv2.imwrite(r"%s", frame):
    sys.exit("camera_write_failed")
print("ok")`, strings.ReplaceAll(path, `\`, `\\`))
	cmd := exec.Command("python", "-c", script)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	out, err := cmd.CombinedOutput()
	text := strings.TrimSpace(string(out))
	if err != nil {
		return fmt.Errorf("photo failed: %s", text)
	}
	if _, statErr := os.Stat(path); statErr != nil {
		return fmt.Errorf("photo produced no file")
	}
	return nil
}

const micRecorderCS = `using System;
using System.IO;
using System.Runtime.InteropServices;
using System.Threading;
public static class MicRec {
    [StructLayout(LayoutKind.Sequential)]
    struct WAVEFORMATEX { public ushort wFormatTag; public ushort nChannels; public uint nSamplesPerSec; public uint nAvgBytesPerSec; public ushort nBlockAlign; public ushort wBitsPerSample; public ushort cbSize; }
    [StructLayout(LayoutKind.Sequential)]
    struct WAVEHDR { public IntPtr lpData; public uint dwBufferLength; public uint dwBytesRecorded; public IntPtr dwUser; public uint dwFlags; public uint dwLoops; public IntPtr lpNext; public IntPtr reserved; }
    [DllImport("winmm.dll")] static extern int waveInOpen(out IntPtr h, uint dev, ref WAVEFORMATEX f, IntPtr cb, IntPtr inst, uint flags);
    [DllImport("winmm.dll")] static extern int waveInPrepareHeader(IntPtr h, IntPtr hdr, uint size);
    [DllImport("winmm.dll")] static extern int waveInAddBuffer(IntPtr h, IntPtr hdr, uint size);
    [DllImport("winmm.dll")] static extern int waveInStart(IntPtr h);
    [DllImport("winmm.dll")] static extern int waveInStop(IntPtr h);
    [DllImport("winmm.dll")] static extern int waveInReset(IntPtr h);
    [DllImport("winmm.dll")] static extern int waveInUnprepareHeader(IntPtr h, IntPtr hdr, uint size);
    [DllImport("winmm.dll")] static extern int waveInClose(IntPtr h);
    public static string Record(string path, int seconds) {
        var fmt = new WAVEFORMATEX { wFormatTag = 1, nChannels = 1, nSamplesPerSec = 16000, wBitsPerSample = 16 };
        fmt.nBlockAlign = (ushort)(fmt.nChannels * fmt.wBitsPerSample / 8);
        fmt.nAvgBytesPerSec = fmt.nSamplesPerSec * fmt.nBlockAlign;
        IntPtr h;
        int rc = waveInOpen(out h, 0xFFFFFFFF, ref fmt, IntPtr.Zero, IntPtr.Zero, 0);
        if (rc != 0) return "waveInOpen_" + rc;
        int size = (int)fmt.nAvgBytesPerSec * seconds;
        IntPtr data = Marshal.AllocHGlobal(size);
        var hdr = new WAVEHDR { lpData = data, dwBufferLength = (uint)size };
        int hs = Marshal.SizeOf(hdr);
        IntPtr hp = Marshal.AllocHGlobal(hs);
        Marshal.StructureToPtr(hdr, hp, false);
        waveInPrepareHeader(h, hp, (uint)hs);
        waveInAddBuffer(h, hp, (uint)hs);
        waveInStart(h);
        Thread.Sleep(seconds * 1000 + 400);
        waveInStop(h);
        waveInReset(h);
        waveInUnprepareHeader(h, hp, (uint)hs);
        waveInClose(h);
        var rec = (WAVEHDR)Marshal.PtrToStructure(hp, typeof(WAVEHDR));
        uint bytes = rec.dwBytesRecorded;
        byte[] pcm = new byte[bytes];
        Marshal.Copy(data, pcm, 0, (int)bytes);
        Marshal.FreeHGlobal(hp);
        Marshal.FreeHGlobal(data);
        using (var fs = new FileStream(path, FileMode.Create))
        using (var w = new BinaryWriter(fs)) {
            int riff = 36 + pcm.Length;
            w.Write(new[] { 'R', 'I', 'F', 'F' }); w.Write(riff); w.Write(new[] { 'W', 'A', 'V', 'E' });
            w.Write(new[] { 'f', 'm', 't', ' ' }); w.Write(16); w.Write((ushort)1); w.Write(fmt.nChannels);
            w.Write(fmt.nSamplesPerSec); w.Write(fmt.nAvgBytesPerSec); w.Write(fmt.nBlockAlign); w.Write(fmt.wBitsPerSample);
            w.Write(new[] { 'd', 'a', 't', 'a' }); w.Write(pcm.Length); w.Write(pcm);
        }
        return "ok:" + pcm.Length;
    }
}`

// recordWav records from the default microphone into a WAV file.
func recordWav(seconds int, path string) error {
	if seconds < 1 {
		seconds = 1
	}
	if seconds > 30 {
		seconds = 30
	}
	script := fmt.Sprintf(`Add-Type -TypeDefinition @'
%s
'@
$r = [MicRec]::Record("%s", %d)
Write-Output $r`, micRecorderCS, strings.ReplaceAll(path, `\`, `\\`), seconds)
	cmd := exec.Command("powershell", "-NoProfile", "-NonInteractive", "-Command", script)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	out, err := cmd.CombinedOutput()
	text := strings.TrimSpace(string(out))
	if err != nil {
		return fmt.Errorf("mic failed: %s", text)
	}
	if !strings.HasPrefix(text, "ok:") {
		return fmt.Errorf("mic recorder: %s", text)
	}
	return nil
}
