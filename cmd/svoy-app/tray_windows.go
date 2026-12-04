//go:build windows

package main

import (
	_ "embed"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"syscall"
	"unsafe"
)

// Tray icon next to the clock (notification area), owned by the engine process.
// Pure Win32 through syscall: no cgo.

//go:embed icon.ico
var iconOn []byte

//go:embed icon-off.ico
var iconOff []byte

var (
	user32t                 = syscall.NewLazyDLL("user32.dll")
	procRegisterClassExW    = user32t.NewProc("RegisterClassExW")
	procCreateWindowExW     = user32t.NewProc("CreateWindowExW")
	procDefWindowProcW      = user32t.NewProc("DefWindowProcW")
	procGetMessageW         = user32t.NewProc("GetMessageW")
	procTranslateMessage    = user32t.NewProc("TranslateMessage")
	procDispatchMessageW    = user32t.NewProc("DispatchMessageW")
	procLoadImageW          = user32t.NewProc("LoadImageW")
	procCreatePopupMenu     = user32t.NewProc("CreatePopupMenu")
	procAppendMenuW         = user32t.NewProc("AppendMenuW")
	procTrackPopupMenu      = user32t.NewProc("TrackPopupMenu")
	procDestroyMenu         = user32t.NewProc("DestroyMenu")
	procGetCursorPos        = user32t.NewProc("GetCursorPos")
	procSetForegroundWindow = user32t.NewProc("SetForegroundWindow")
	procPostMessageW        = user32t.NewProc("PostMessageW")
	procSetTimer            = user32t.NewProc("SetTimer")
	procRegisterWindowMsgW  = user32t.NewProc("RegisterWindowMessageW")
	procGetSystemMetrics    = user32t.NewProc("GetSystemMetrics")
	procShellNotifyIconW    = syscall.NewLazyDLL("shell32.dll").NewProc("Shell_NotifyIconW")
	procGetModuleHandleW    = syscall.NewLazyDLL("kernel32.dll").NewProc("GetModuleHandleW")
)

const (
	wmTimer       = 0x0113
	wmCommand     = 0x0111
	wmLButtonUp   = 0x0202
	wmRButtonUp   = 0x0205
	wmLButtonDbl  = 0x0203
	wmContextMenu = 0x007B
	wmTray        = 0x8000 + 1 // WM_APP+1

	nimAdd     = 0
	nimModify  = 1
	nimDelete  = 2
	nifMessage = 1
	nifIcon    = 2
	nifTip     = 4

	mfString    = 0x0
	mfGrayed    = 0x1
	mfChecked   = 0x8
	mfPopup     = 0x10
	mfSeparator = 0x800

	cmdOpen       = 1
	cmdToggle     = 2
	cmdQuit       = 3
	cmdAuto       = 10
	cmdServerBase = 100
)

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
	GuidItem         [16]byte
	HBalloonIcon     uintptr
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

type winMsg struct {
	HWnd    uintptr
	Message uint32
	WParam  uintptr
	LParam  uintptr
	Time    uint32
	Pt      struct{ X, Y int32 }
	Private uint32
}

type tray struct {
	e          *engine
	hwnd       uintptr
	on, off    uintptr
	shownOn    bool
	tip        string
	msgTaskbar uint32
	servers    []string
}

func loadIcon(data []byte, name string) uintptr {
	p := filepath.Join(installDir(), name)
	if old, err := os.ReadFile(p); err != nil || string(old) != string(data) {
		if err := os.WriteFile(p, data, 0644); err != nil {
			p = filepath.Join(dataDir(), name)
			os.WriteFile(p, data, 0644)
		}
	}
	cx, _, _ := procGetSystemMetrics.Call(49) // SM_CXSMICON
	cy, _, _ := procGetSystemMetrics.Call(50)
	s, _ := syscall.UTF16PtrFromString(p)
	h, _, _ := procLoadImageW.Call(0, uintptr(unsafe.Pointer(s)), 1 /*IMAGE_ICON*/, cx, cy, 0x10 /*LR_LOADFROMFILE*/)
	return h
}

func copyTip(dst []uint16, s string) {
	u, _ := syscall.UTF16FromString(s)
	if len(u) > len(dst) {
		u = u[:len(dst)-1]
		u = append(u, 0)
	}
	copy(dst, u)
}

func (t *tray) notify(op uintptr) {
	nid := notifyIconData{HWnd: t.hwnd, UID: 1, UFlags: nifMessage | nifIcon | nifTip, UCallbackMessage: wmTray}
	nid.CbSize = uint32(unsafe.Sizeof(nid))
	nid.HIcon = t.off
	if t.shownOn {
		nid.HIcon = t.on
	}
	copyTip(nid.SzTip[:], t.tip)
	procShellNotifyIconW.Call(op, uintptr(unsafe.Pointer(&nid)))
}

// update refreshes the icon and tooltip from the engine state.
func (t *tray) update(force bool) {
	s := t.e.snapshot(false)
	on := s.Status.State == "connected"
	tip := "Свой — отключён"
	switch {
	case !s.Activated:
		tip = "Свой — нужен код приглашения"
	case on:
		tip = "Свой — подключён"
		if s.Status.Server != "" {
			tip += ": " + s.Status.Server
		}
	case s.Running:
		tip = "Свой — подключение…"
	}
	if force || on != t.shownOn || tip != t.tip {
		t.shownOn, t.tip = on, tip
		t.notify(nimModify)
	}
}

func (t *tray) menu() {
	s := t.e.snapshot(false)
	m, _, _ := procCreatePopupMenu.Call()
	defer procDestroyMenu.Call(m)
	add := func(menu uintptr, flags uintptr, id uintptr, text string) {
		p, _ := syscall.UTF16PtrFromString(text)
		procAppendMenuW.Call(menu, flags, id, uintptr(unsafe.Pointer(p)))
	}
	add(m, mfString, cmdOpen, "Открыть «Свой»")
	if s.Activated {
		if s.Running {
			add(m, mfString, cmdToggle, "Отключить VPN")
		} else {
			add(m, mfString, cmdToggle, "Подключить VPN")
		}
		sub, _, _ := procCreatePopupMenu.Call()
		auto := s.Mode != "manual"
		f := uintptr(mfString)
		if auto {
			f |= mfChecked
		}
		add(sub, f, cmdAuto, "Самый быстрый")
		add(sub, mfSeparator, 0, "")
		t.servers = t.servers[:0]
		for i, sv := range s.Servers {
			f := uintptr(mfString)
			if !auto && sv.Name == s.Server {
				f |= mfChecked
			}
			t.servers = append(t.servers, sv.Name)
			add(sub, f, uintptr(cmdServerBase+i), sv.Name)
		}
		add(m, mfPopup, sub, "Сервер")
	}
	add(m, mfSeparator, 0, "")
	add(m, mfString, cmdQuit, "Выход (отключить VPN)")

	var pt struct{ X, Y int32 }
	procGetCursorPos.Call(uintptr(unsafe.Pointer(&pt)))
	procSetForegroundWindow.Call(t.hwnd)
	cmd, _, _ := procTrackPopupMenu.Call(m, 0x0100|0x0002 /*TPM_RETURNCMD|TPM_RIGHTBUTTON*/, uintptr(pt.X), uintptr(pt.Y), 0, t.hwnd, 0)
	procPostMessageW.Call(t.hwnd, 0, 0, 0)
	t.do(int(cmd))
}

func (t *tray) do(cmd int) {
	switch {
	case cmd == cmdOpen:
		openUnelevated()
	case cmd == cmdToggle:
		go func() {
			if t.e.snapshot(false).Running {
				t.e.disconnect()
				t.e.setAuto(false)
			} else {
				t.e.connect()
				t.e.setAuto(true)
			}
		}()
	case cmd == cmdAuto:
		go t.e.chooseServer("")
	case cmd >= cmdServerBase && cmd-cmdServerBase < len(t.servers):
		name := t.servers[cmd-cmdServerBase]
		go t.e.chooseServer(name)
	case cmd == cmdQuit:
		t.notify(nimDelete)
		t.e.disconnect()
		os.Exit(0)
	}
}

// openUnelevated starts Svoy.exe as the normal user (through Explorer), which opens the window.
func openUnelevated() {
	exe := filepath.Join(installDir(), "Svoy.exe")
	if _, err := os.Stat(exe); err != nil {
		exe, _ = os.Executable()
	}
	if err := exec.Command("explorer.exe", exe).Start(); err != nil {
		log.Printf("tray open: %v", err)
	}
}

var currentTray *tray

func removeTrayIcon() {
	if currentTray != nil {
		currentTray.notify(nimDelete)
	}
}

// runTray blocks forever running the Win32 message loop on its own OS thread.
func runTray(e *engine) {
	runtime.LockOSThread()
	t := &tray{e: e}
	t.on = loadIcon(iconOn, "tray-on.ico")
	t.off = loadIcon(iconOff, "tray-off.ico")
	tb, _ := syscall.UTF16PtrFromString("TaskbarCreated")
	m, _, _ := procRegisterWindowMsgW.Call(uintptr(unsafe.Pointer(tb)))
	t.msgTaskbar = uint32(m)

	hinst, _, _ := procGetModuleHandleW.Call(0)
	cls, _ := syscall.UTF16PtrFromString("SvoyTray")
	wc := wndClassEx{LpszClassName: cls, HInstance: hinst}
	wc.CbSize = uint32(unsafe.Sizeof(wc))
	wc.LpfnWndProc = syscall.NewCallback(func(hwnd, msg, wp, lp uintptr) uintptr {
		switch uint32(msg) {
		case wmTray:
			switch uint32(lp & 0xffff) {
			case wmLButtonUp, wmLButtonDbl:
				openUnelevated()
			case wmRButtonUp, wmContextMenu:
				t.menu()
			}
			return 0
		case wmTimer:
			t.update(false)
			return 0
		case wmCommand:
			t.do(int(wp & 0xffff))
			return 0
		}
		if t.msgTaskbar != 0 && uint32(msg) == t.msgTaskbar { // Explorer restarted
			t.notify(nimAdd)
			return 0
		}
		r, _, _ := procDefWindowProcW.Call(hwnd, msg, wp, lp)
		return r
	})
	if r, _, err := procRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc))); r == 0 {
		log.Printf("tray: RegisterClassEx: %v", err)
		return
	}
	title, _ := syscall.UTF16PtrFromString("Svoy")
	hwnd, _, err := procCreateWindowExW.Call(0, uintptr(unsafe.Pointer(cls)), uintptr(unsafe.Pointer(title)),
		0, 0, 0, 0, 0, 0, 0, hinst, 0)
	if hwnd == 0 {
		log.Printf("tray: CreateWindowEx: %v", err)
		return
	}
	t.hwnd = hwnd
	currentTray = t
	t.tip = "Свой"
	t.notify(nimAdd)
	t.update(true)
	procSetTimer.Call(hwnd, 1, 2000, 0)

	var msg winMsg
	for {
		r, _, _ := procGetMessageW.Call(uintptr(unsafe.Pointer(&msg)), 0, 0, 0)
		if int32(r) <= 0 {
			return
		}
		procTranslateMessage.Call(uintptr(unsafe.Pointer(&msg)))
		procDispatchMessageW.Call(uintptr(unsafe.Pointer(&msg)))
	}
}
