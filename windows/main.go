//go:build windows

// AMM for Windows — the same tiny tray app as the macOS version.
//
// When the PC has been idle for 60 seconds, AMM nudges the mouse 1px and
// back so the session stays active. It never moves while you are using the
// computer, and it pauses while the session is locked.
//
// Zero dependencies: plain Win32 through the Go standard library.
package main

import (
	_ "embed"
	"encoding/binary"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"syscall"
	"time"
	"unsafe"
)

const (
	appName     = "AMM"
	appVersion  = "2.0.0"
	idleSeconds = 60 // same as the original app
	checkEvery  = 10 * time.Second
	childFlag   = "--child"
	mutexName   = "Local\\AMM-github.com-WhatKS-amm"
	runKeyPath  = `Software\Microsoft\Windows\CurrentVersion\Run`
)

// Tray icon states, same as macOS: green = moving the mouse,
// yellow = paused (session locked), gray = stopped.

//go:embed assets/tray_running.ico
var iconRunningICO []byte

//go:embed assets/tray_attention.ico
var iconAttentionICO []byte

//go:embed assets/tray_stopped.ico
var iconStoppedICO []byte

// ---------------------------------------------------------------- Win32 API

var (
	user32   = syscall.NewLazyDLL("user32.dll")
	shell32  = syscall.NewLazyDLL("shell32.dll")
	kernel32 = syscall.NewLazyDLL("kernel32.dll")
	advapi32 = syscall.NewLazyDLL("advapi32.dll")
	wtsapi32 = syscall.NewLazyDLL("wtsapi32.dll")

	pRegisterClassExW          = user32.NewProc("RegisterClassExW")
	pCreateWindowExW           = user32.NewProc("CreateWindowExW")
	pDefWindowProcW            = user32.NewProc("DefWindowProcW")
	pDestroyWindow             = user32.NewProc("DestroyWindow")
	pGetMessageW               = user32.NewProc("GetMessageW")
	pTranslateMessage          = user32.NewProc("TranslateMessage")
	pDispatchMessageW          = user32.NewProc("DispatchMessageW")
	pPostQuitMessage           = user32.NewProc("PostQuitMessage")
	pPostMessageW              = user32.NewProc("PostMessageW")
	pSetTimer                  = user32.NewProc("SetTimer")
	pRegisterWindowMessageW    = user32.NewProc("RegisterWindowMessageW")
	pCreatePopupMenu           = user32.NewProc("CreatePopupMenu")
	pAppendMenuW               = user32.NewProc("AppendMenuW")
	pTrackPopupMenu            = user32.NewProc("TrackPopupMenu")
	pDestroyMenu               = user32.NewProc("DestroyMenu")
	pGetCursorPos              = user32.NewProc("GetCursorPos")
	pSetForegroundWindow       = user32.NewProc("SetForegroundWindow")
	pMessageBoxW               = user32.NewProc("MessageBoxW")
	pGetLastInputInfo          = user32.NewProc("GetLastInputInfo")
	pSendInput                 = user32.NewProc("SendInput")
	pGetSystemMetrics          = user32.NewProc("GetSystemMetrics")
	pCreateIconFromResourceEx  = user32.NewProc("CreateIconFromResourceEx")
	pSetProcessDpiAwarenessCtx = user32.NewProc("SetProcessDpiAwarenessContext")

	pShellNotifyIconW = shell32.NewProc("Shell_NotifyIconW")

	pGetModuleHandleW        = kernel32.NewProc("GetModuleHandleW")
	pGetTickCount            = kernel32.NewProc("GetTickCount")
	pCreateMutexW            = kernel32.NewProc("CreateMutexW")
	pSetThreadExecutionState = kernel32.NewProc("SetThreadExecutionState")

	pRegOpenKeyExW    = advapi32.NewProc("RegOpenKeyExW")
	pRegSetValueExW   = advapi32.NewProc("RegSetValueExW")
	pRegQueryValueExW = advapi32.NewProc("RegQueryValueExW")
	pRegDeleteValueW  = advapi32.NewProc("RegDeleteValueW")
	pRegCloseKey      = advapi32.NewProc("RegCloseKey")

	pWTSRegisterSessionNotification = wtsapi32.NewProc("WTSRegisterSessionNotification")
)

const (
	wmDestroy          = 0x0002
	wmNull             = 0x0000
	wmTimer            = 0x0113
	wmPowerBroadcast   = 0x0218
	wmWTSSessionChange = 0x02B1
	wmLButtonUp        = 0x0202
	wmRButtonUp        = 0x0205
	wmApp              = 0x8000
	wmTrayCallback     = wmApp + 1

	nimAdd     = 0
	nimModify  = 1
	nimDelete  = 2
	nifMessage = 0x1
	nifIcon    = 0x2
	nifTip     = 0x4

	mfString    = 0x0
	mfGrayed    = 0x1
	mfChecked   = 0x8
	mfSeparator = 0x800

	tpmRightButton = 0x2
	tpmBottomAlign = 0x20
	tpmNoNotify    = 0x80
	tpmReturnCmd   = 0x100

	mbOK              = 0x0
	mbIconInformation = 0x40
	mbIconWarning     = 0x30

	pbtAPMSuspend         = 0x4
	pbtAPMResumeSuspend   = 0x7
	pbtAPMResumeAutomatic = 0x12
	wtsSessionLock        = 0x7
	wtsSessionUnlock      = 0x8

	inputMouse      = 0
	mouseEventfMove = 0x0001

	esSystemRequired  = 0x00000001
	esDisplayRequired = 0x00000002

	smCxSmIcon = 49

	hkeyCurrentUser = 0x80000001
	keyQueryValue   = 0x0001
	keySetValue     = 0x0002
	regSZ           = 1

	errorAlreadyExists = 183

	timerID = 1

	cmdAbout = 1
	cmdStart = 2
	cmdStop  = 3
	cmdLogin = 4
	cmdQuit  = 5
)

type point struct{ X, Y int32 }

type msg struct {
	Hwnd     uintptr
	Message  uint32
	WParam   uintptr
	LParam   uintptr
	Time     uint32
	Pt       point
	LPrivate uint32
}

type wndClassEx struct {
	CbSize        uint32
	Style         uint32
	LpfnWndProc   uintptr
	CbClsExtra    int32
	CbWndExtra    int32
	HInstance     uintptr
	HIcon         uintptr
	HCursor       uintptr
	HbrBackground uintptr
	LpszMenuName  *uint16
	LpszClassName *uint16
	HIconSm       uintptr
}

type guid struct {
	Data1 uint32
	Data2 uint16
	Data3 uint16
	Data4 [8]byte
}

type notifyIconData struct {
	CbSize           uint32
	HWnd             uintptr
	UID              uint32
	UFlags           uint32
	UCallbackMessage uint32
	HIcon            uintptr
	SzTip            [128]uint16
	DwState          uint32
	DwStateMask      uint32
	SzInfo           [256]uint16
	UVersion         uint32
	SzInfoTitle      [64]uint16
	DwInfoFlags      uint32
	GuidItem         guid
	HBalloonIcon     uintptr
}

type lastInputInfo struct {
	CbSize uint32
	DwTime uint32
}

type mouseInput struct {
	Dx          int32
	Dy          int32
	MouseData   uint32
	DwFlags     uint32
	Time        uint32
	DwExtraInfo uintptr
}

type input struct {
	Type uint32
	Mi   mouseInput
}

func utf16(s string) *uint16 {
	p, _ := syscall.UTF16PtrFromString(s)
	return p
}

// ---------------------------------------------------------------- App state

type app struct {
	hwnd           uintptr
	taskbarCreated uint32
	iconRunning    uintptr
	iconAttention  uintptr
	iconStopped    uintptr

	running   bool
	locked    bool
	asleep    bool
	lastMoved time.Time
	moveCount int
}

var a app

func init() {
	// The window, tray icon and message loop must all live on one OS thread.
	runtime.LockOSThread()
}

func main() {
	if len(os.Args) > 1 && os.Args[1] == childFlag {
		os.Exit(runApp())
	}
	os.Exit(supervise())
}

// supervise runs the tray app as a child process and restarts it if it ever
// crashes. Quit (exit code 0) is respected. It also enforces a single instance.
func supervise() int {
	_, _, err := pCreateMutexW.Call(0, 0, uintptr(unsafe.Pointer(utf16(mutexName))))
	if errno, ok := err.(syscall.Errno); ok && errno == errorAlreadyExists {
		return 0 // already running
	}

	exe, err := os.Executable()
	if err != nil {
		return runApp()
	}
	quickCrashes := 0
	for {
		started := time.Now()
		cmd := exec.Command(exe, childFlag)
		runErr := cmd.Run()
		if runErr == nil {
			return 0 // normal Quit
		}
		if _, ok := runErr.(*exec.ExitError); !ok {
			// Could not start the child at all: run in-process instead.
			return runApp()
		}
		if time.Since(started) < 30*time.Second {
			quickCrashes++
		} else {
			quickCrashes = 0
		}
		if quickCrashes >= 5 {
			return 1 // crashing on start-up; give up instead of looping
		}
		time.Sleep(2 * time.Second)
	}
}

func runApp() int {
	if pSetProcessDpiAwarenessCtx.Find() == nil {
		// DPI_AWARENESS_CONTEXT_PER_MONITOR_AWARE_V2 = -4
		pSetProcessDpiAwarenessCtx.Call(^uintptr(3))
	}

	hInstance, _, _ := pGetModuleHandleW.Call(0)
	className := utf16("AMMTrayWindow")
	wc := wndClassEx{
		LpfnWndProc:   syscall.NewCallback(wndProc),
		HInstance:     hInstance,
		LpszClassName: className,
	}
	wc.CbSize = uint32(unsafe.Sizeof(wc))
	if r, _, _ := pRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc))); r == 0 {
		return 1
	}
	// A hidden top-level window (never shown): receives tray, timer,
	// power and session-lock messages.
	hwnd, _, _ := pCreateWindowExW.Call(0,
		uintptr(unsafe.Pointer(className)), uintptr(unsafe.Pointer(utf16(appName))),
		0, 0, 0, 0, 0, 0, 0, hInstance, 0)
	if hwnd == 0 {
		return 1
	}
	a.hwnd = hwnd

	tc, _, _ := pRegisterWindowMessageW.Call(uintptr(unsafe.Pointer(utf16("TaskbarCreated"))))
	a.taskbarCreated = uint32(tc)

	size := int32(16)
	if s, _, _ := pGetSystemMetrics.Call(smCxSmIcon); s > 0 {
		size = int32(s)
	}
	a.iconRunning = loadIcon(iconRunningICO, size)
	a.iconAttention = loadIcon(iconAttentionICO, size)
	a.iconStopped = loadIcon(iconStoppedICO, size)

	// Session lock / unlock notifications (NOTIFY_FOR_THIS_SESSION = 0).
	pWTSRegisterSessionNotification.Call(hwnd, 0)

	// Keep the Run entry pointing at this exe if the file was moved.
	if loginItemEnabled() {
		setLoginItem(true)
	}

	addTrayIcon()
	start() // like the original: start as soon as the app opens

	var m msg
	for {
		r, _, _ := pGetMessageW.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0)
		if int32(r) <= 0 {
			break
		}
		pTranslateMessage.Call(uintptr(unsafe.Pointer(&m)))
		pDispatchMessageW.Call(uintptr(unsafe.Pointer(&m)))
	}
	return 0
}

func wndProc(hwnd, message, wParam, lParam uintptr) uintptr {
	switch uint32(message) {
	case wmTrayCallback:
		switch uint32(lParam) & 0xFFFF {
		case wmLButtonUp, wmRButtonUp:
			showMenu()
		}
		return 0
	case wmTimer:
		if wParam == timerID {
			tick()
		}
		return 0
	case wmPowerBroadcast:
		switch wParam {
		case pbtAPMSuspend:
			a.asleep = true
		case pbtAPMResumeSuspend, pbtAPMResumeAutomatic:
			a.asleep = false
		}
		return 1
	case wmWTSSessionChange:
		switch wParam {
		case wtsSessionLock:
			a.locked = true
		case wtsSessionUnlock:
			a.locked = false
		}
		updateTrayIcon()
		return 0
	case wmDestroy:
		removeTrayIcon()
		pPostQuitMessage.Call(0)
		return 0
	}
	if a.taskbarCreated != 0 && uint32(message) == a.taskbarCreated {
		addTrayIcon() // Explorer restarted: put the icon back
		return 0
	}
	r, _, _ := pDefWindowProcW.Call(hwnd, message, wParam, lParam)
	return r
}

// ---------------------------------------------------------------- Core

func start() {
	if a.running {
		return
	}
	a.running = true
	pSetTimer.Call(a.hwnd, timerID, uintptr(checkEvery/time.Millisecond), 0)
	updateTrayIcon()
}

func stop() {
	if !a.running {
		return
	}
	a.running = false
	updateTrayIcon()
}

func tick() {
	if !a.running || a.asleep || a.locked {
		return
	}
	if idleTime() >= idleSeconds*time.Second {
		moveMouse()
	}
}

func idleTime() time.Duration {
	lii := lastInputInfo{}
	lii.CbSize = uint32(unsafe.Sizeof(lii))
	if r, _, _ := pGetLastInputInfo.Call(uintptr(unsafe.Pointer(&lii))); r == 0 {
		return 0
	}
	now, _, _ := pGetTickCount.Call()
	return time.Duration(uint32(now)-lii.DwTime) * time.Millisecond
}

func moveMouse() {
	dx := int32(1)
	if a.moveCount%2 == 1 {
		dx = -1
	}
	// 1px and back, so the cursor ends where it was.
	inputs := [2]input{
		{Type: inputMouse, Mi: mouseInput{Dx: dx, DwFlags: mouseEventfMove}},
		{Type: inputMouse, Mi: mouseInput{Dx: -dx, DwFlags: mouseEventfMove}},
	}
	pSendInput.Call(2, uintptr(unsafe.Pointer(&inputs[0])), unsafe.Sizeof(inputs[0]))
	// Also reset the system idle timers (keeps the PC and display awake).
	pSetThreadExecutionState.Call(esSystemRequired | esDisplayRequired)
	a.lastMoved = time.Now()
	a.moveCount++
}

// ---------------------------------------------------------------- Tray UI

func statusText() string {
	s := "Stopped"
	if a.running {
		if a.locked {
			s = "Paused (screen locked)"
		} else {
			s = "Running"
		}
	}
	if !a.lastMoved.IsZero() {
		s += " · last moved " + a.lastMoved.Format("15:04")
	}
	return s
}

func trayData() notifyIconData {
	nid := notifyIconData{}
	nid.CbSize = uint32(unsafe.Sizeof(nid))
	nid.HWnd = a.hwnd
	nid.UID = 1
	nid.UFlags = nifMessage | nifIcon | nifTip
	nid.UCallbackMessage = wmTrayCallback
	switch {
	case !a.running:
		nid.HIcon = a.iconStopped
	case a.locked:
		nid.HIcon = a.iconAttention
	default:
		nid.HIcon = a.iconRunning
	}
	tip, _ := syscall.UTF16FromString(appName + " – " + statusText())
	copy(nid.SzTip[:len(nid.SzTip)-1], tip)
	return nid
}

func addTrayIcon() {
	nid := trayData()
	pShellNotifyIconW.Call(nimAdd, uintptr(unsafe.Pointer(&nid)))
}

func updateTrayIcon() {
	nid := trayData()
	pShellNotifyIconW.Call(nimModify, uintptr(unsafe.Pointer(&nid)))
}

func removeTrayIcon() {
	nid := trayData()
	pShellNotifyIconW.Call(nimDelete, uintptr(unsafe.Pointer(&nid)))
}

func showMenu() {
	menu, _, _ := pCreatePopupMenu.Call()
	if menu == 0 {
		return
	}
	defer pDestroyMenu.Call(menu)

	add := func(flags uintptr, id uintptr, text string) {
		pAppendMenuW.Call(menu, flags, id, uintptr(unsafe.Pointer(utf16(text))))
	}
	grayIf := func(cond bool) uintptr {
		if cond {
			return mfGrayed
		}
		return 0
	}
	sep := func() { pAppendMenuW.Call(menu, mfSeparator, 0, 0) }

	add(mfString, cmdAbout, "About AMM")
	sep()
	add(mfString|mfGrayed, 0, statusText())
	add(mfString|grayIf(a.running), cmdStart, "Start")
	add(mfString|grayIf(!a.running), cmdStop, "Stop")
	sep()
	loginFlags := uintptr(mfString)
	if loginItemEnabled() {
		loginFlags |= mfChecked
	}
	add(loginFlags, cmdLogin, "Launch at Login")
	sep()
	add(mfString, cmdQuit, "Quit")

	var pt point
	pGetCursorPos.Call(uintptr(unsafe.Pointer(&pt)))
	// Required so the menu closes when you click elsewhere.
	pSetForegroundWindow.Call(a.hwnd)
	cmd, _, _ := pTrackPopupMenu.Call(menu,
		tpmReturnCmd|tpmNoNotify|tpmRightButton|tpmBottomAlign,
		uintptr(pt.X), uintptr(pt.Y), 0, a.hwnd, 0)
	pPostMessageW.Call(a.hwnd, wmNull, 0, 0)

	switch cmd {
	case cmdAbout:
		messageBox("AMM v"+appVersion,
			"Automatic Mouse Mover for Windows.\n\n"+
				"Keeps your PC awake and your status active by nudging the mouse "+
				"when the PC has been idle for 60 seconds.\n\n"+
				"github.com/WhatKS/amm\n"+
				"Based on github.com/prashantgupta24/automatic-mouse-mover (MIT).",
			mbIconInformation)
	case cmdStart:
		start()
	case cmdStop:
		stop()
	case cmdLogin:
		if err := setLoginItem(!loginItemEnabled()); err != nil {
			messageBox("Could not change Launch at Login", err.Error(), mbIconWarning)
		}
	case cmdQuit:
		pDestroyWindow.Call(a.hwnd)
	}
}

func messageBox(title, text string, icon uintptr) {
	pMessageBoxW.Call(a.hwnd, uintptr(unsafe.Pointer(utf16(text))),
		uintptr(unsafe.Pointer(utf16(title))), mbOK|icon)
}

// loadIcon creates an HICON of the requested size from an embedded .ico file.
func loadIcon(ico []byte, size int32) uintptr {
	if len(ico) < 6 {
		return 0
	}
	count := int(binary.LittleEndian.Uint16(ico[4:6]))
	bestOff, bestLen, bestW := 0, 0, 0
	for i := 0; i < count; i++ {
		e := 6 + i*16
		if e+16 > len(ico) {
			break
		}
		w := int(ico[e])
		if w == 0 {
			w = 256
		}
		n := int(binary.LittleEndian.Uint32(ico[e+8 : e+12]))
		off := int(binary.LittleEndian.Uint32(ico[e+12 : e+16]))
		if off+n > len(ico) {
			continue
		}
		// Prefer the smallest image that is at least the requested size.
		better := bestLen == 0 ||
			(w >= int(size) && (bestW < int(size) || w < bestW)) ||
			(w < int(size) && bestW < int(size) && w > bestW)
		if better {
			bestOff, bestLen, bestW = off, n, w
		}
	}
	if bestLen == 0 {
		return 0
	}
	h, _, _ := pCreateIconFromResourceEx.Call(
		uintptr(unsafe.Pointer(&ico[bestOff])), uintptr(bestLen),
		1, 0x00030000, uintptr(size), uintptr(size), 0)
	return h
}

// ---------------------------------------------------------------- Launch at login

func exePath() string {
	exe, err := os.Executable()
	if err != nil {
		return ""
	}
	if abs, err := filepath.Abs(exe); err == nil {
		return abs
	}
	return exe
}

func openRunKey(access uintptr) (uintptr, error) {
	var key uintptr
	r, _, _ := pRegOpenKeyExW.Call(hkeyCurrentUser, uintptr(unsafe.Pointer(utf16(runKeyPath))),
		0, access, uintptr(unsafe.Pointer(&key)))
	if r != 0 {
		return 0, syscall.Errno(r)
	}
	return key, nil
}

func loginItemEnabled() bool {
	key, err := openRunKey(keyQueryValue)
	if err != nil {
		return false
	}
	defer pRegCloseKey.Call(key)
	r, _, _ := pRegQueryValueExW.Call(key, uintptr(unsafe.Pointer(utf16(appName))), 0, 0, 0, 0)
	return r == 0
}

func setLoginItem(enable bool) error {
	key, err := openRunKey(keySetValue)
	if err != nil {
		return err
	}
	defer pRegCloseKey.Call(key)
	name := utf16(appName)
	if !enable {
		r, _, _ := pRegDeleteValueW.Call(key, uintptr(unsafe.Pointer(name)))
		if r != 0 && r != 2 { // 2 = ERROR_FILE_NOT_FOUND
			return syscall.Errno(r)
		}
		return nil
	}
	exe := exePath()
	if exe == "" {
		return fmt.Errorf("cannot find the AMM executable path")
	}
	data, _ := syscall.UTF16FromString(`"` + exe + `"`)
	r, _, _ := pRegSetValueExW.Call(key, uintptr(unsafe.Pointer(name)), 0, regSZ,
		uintptr(unsafe.Pointer(&data[0])), uintptr(len(data)*2))
	if r != 0 {
		return syscall.Errno(r)
	}
	return nil
}
