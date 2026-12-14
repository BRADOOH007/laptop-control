package main

// Console window shaping: a compact, centered window with a proper title
// instead of a full-screen console.

import (
	"fmt"
	"os/exec"
	"syscall"
	"unsafe"
)

type consoleCoord struct{ X, Y int16 }

type consoleRect struct{ Left, Top, Right, Bottom int16 }

// consoleSize reads the current console window size in characters.
func consoleSize() (int16, int16) {
	k32 := syscall.NewLazyDLL("kernel32.dll")
	info := k32.NewProc("GetConsoleScreenBufferInfo")
	var csbi struct {
		Size, CursorPosition consoleCoord
		Attributes           uint16
		Window               consoleRect
		MaximumWindowSize    consoleCoord
	}
	handle := syscall.Handle(STD_OUTPUT_HANDLE_CONST)
	r, _, _ := info.Call(uintptr(handle), uintptr(unsafe.Pointer(&csbi)))
	if r == 0 {
		return 0, 0
	}
	return csbi.Window.Right - csbi.Window.Left + 1, csbi.Window.Bottom - csbi.Window.Top + 1
}

func setupConsole(title string, cols, rows int16) {
	k32 := syscall.NewLazyDLL("kernel32.dll")
	user32 := syscall.NewLazyDLL("user32.dll")

	if cols > 0 && rows > 0 {
		// The console host honors "mode con" most reliably for the character grid.
		if cmd := exec.Command("cmd", "/c", fmt.Sprintf("mode con cols=%d lines=%d", cols, rows)); cmd != nil {
			cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
			_ = cmd.Run()
		}
	}

	setTitle := k32.NewProc("SetConsoleTitleW")
	setBuffer := k32.NewProc("SetConsoleScreenBufferSize")
	setWindow := k32.NewProc("SetConsoleWindowInfo")
	getConsole := k32.NewProc("GetConsoleWindow")
	getRect := user32.NewProc("GetWindowRect")
	setPos := user32.NewProc("SetWindowPos")
	getMetrics := user32.NewProc("GetSystemMetrics")

	titlePtr, err := syscall.UTF16PtrFromString(title)
	if err == nil {
		setTitle.Call(uintptr(unsafe.Pointer(titlePtr)))
	}

	handle := syscall.Handle(STD_OUTPUT_HANDLE_CONST)
	if cols > 0 && rows > 0 {
		bufferSize := uintptr(uint32(uint16(cols)) | uint32(uint16(rows))<<16)
		setBuffer.Call(uintptr(handle), bufferSize)
		rect := consoleRect{0, 0, cols - 1, rows - 1}
		setWindow.Call(uintptr(handle), 1, uintptr(unsafe.Pointer(&rect)))
	}

	hwnd, _, _ := getConsole.Call()
	if hwnd == 0 {
		return
	}
	var wr struct{ Left, Top, Right, Bottom int32 }
	getRect.Call(hwnd, uintptr(unsafe.Pointer(&wr)))
	w := wr.Right - wr.Left
	h := wr.Bottom - wr.Top
	screenW, _, _ := getMetrics.Call(0) // SM_CXSCREEN
	screenH, _, _ := getMetrics.Call(1) // SM_CYSCREEN
	x := (int(screenW) - int(w)) / 2
	y := (int(screenH) - int(h)) / 2
	if x < 0 {
		x = 0
	}
	if y < 0 {
		y = 0
	}
	const swpNoSize = 0x0001
	const swpNoZOrder = 0x0004
	setPos.Call(hwnd, 0, uintptr(x), uintptr(y), 0, 0, swpNoSize|swpNoZOrder)
}

// STD_OUTPUT_HANDLE is -11; syscall.Handle is unsigned so use the wrapped form.
const STD_OUTPUT_HANDLE_CONST = ^uintptr(10)
