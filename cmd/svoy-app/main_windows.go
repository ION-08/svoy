//go:build windows

package main

import (
	"bytes"
	_ "embed"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"svoy/internal/client"
	"svoy/internal/wintun"
)

const platformName = "windows"

//go:embed wintun.dll
var wintunDLL []byte

var (
	shell32           = syscall.NewLazyDLL("shell32.dll")
	procShellExecuteW = shell32.NewProc("ShellExecuteW")
	procIsUserAnAdmin = shell32.NewProc("IsUserAnAdmin")
	user32            = syscall.NewLazyDLL("user32.dll")
	procMessageBoxW   = user32.NewProc("MessageBoxW")
)

func dataDir() string {
	pd := os.Getenv("ProgramData")
	if pd == "" {
		pd = `C:\ProgramData`
	}
	return filepath.Join(pd, "Svoy")
}

func installDir() string {
	pf := os.Getenv("ProgramFiles")
	if pf == "" {
		pf = `C:\Program Files`
	}
	return filepath.Join(pf, "Svoy")
}

func isAdmin() bool { r, _, _ := procIsUserAnAdmin.Call(); return r != 0 }

func msgBox(text string) {
	t, _ := syscall.UTF16PtrFromString(text)
	c, _ := syscall.UTF16PtrFromString("Свой")
	procMessageBoxW.Call(0, uintptr(unsafe.Pointer(t)), uintptr(unsafe.Pointer(c)), 0x40)
}

func shellExec(verb, file, args string) error {
	v, _ := syscall.UTF16PtrFromString(verb)
	f, _ := syscall.UTF16PtrFromString(file)
	a, _ := syscall.UTF16PtrFromString(args)
	r, _, _ := procShellExecuteW.Call(0, uintptr(unsafe.Pointer(v)), uintptr(unsafe.Pointer(f)), uintptr(unsafe.Pointer(a)), 0, 0)
	if r <= 32 {
		return fmt.Errorf("ShellExecute %d", r)
	}
	return nil
}

// protectDir: only SYSTEM and Administrators may read the device key.
func protectDir(dir string) {
	client.Hidden("icacls", dir, "/inheritance:r", "/grant:r", "*S-1-5-18:(OI)(CI)F", "*S-1-5-32-544:(OI)(CI)F").Run()
}

func engineUp() bool {
	c := http.Client{Timeout: 700 * time.Millisecond}
	r, err := c.Get(fmt.Sprintf("http://127.0.0.1:%d/api/ping", uiPort))
	if err != nil {
		return false
	}
	b, _ := io.ReadAll(r.Body)
	r.Body.Close()
	return string(b) == "svoy"
}

func waitEngine(d time.Duration) bool {
	for t := time.Now(); time.Since(t) < d; time.Sleep(300 * time.Millisecond) {
		if engineUp() {
			return true
		}
	}
	return false
}

func main() {
	self, _ := os.Executable()
	args := strings.Join(os.Args[1:], " ")
	switch {
	case strings.Contains(args, "--engine"):
		runEngine(self, strings.Contains(args, "--install"))
	case strings.Contains(args, "--uninstall"):
		uninstall()
	default:
		launcher(self)
	}
}

func engineVersion() string {
	c := http.Client{Timeout: 700 * time.Millisecond}
	r, err := c.Get(fmt.Sprintf("http://127.0.0.1:%d/api/version", uiPort))
	if err != nil {
		return ""
	}
	b, _ := io.ReadAll(r.Body)
	r.Body.Close()
	return strings.TrimSpace(string(b))
}

// stopEngine asks a running (older) engine to exit so the new version can take over.
func stopEngine() {
	tok, _ := os.ReadFile(filepath.Join(dataDir(), "ui.token"))
	req, _ := http.NewRequest("POST", fmt.Sprintf("http://127.0.0.1:%d/api/quit", uiPort), nil)
	req.Header.Set("X-Svoy-Token", strings.TrimSpace(string(tok)))
	(&http.Client{Timeout: 3 * time.Second}).Do(req)
	for t := time.Now(); time.Since(t) < 15*time.Second && engineUp(); time.Sleep(300 * time.Millisecond) {
	}
}

// launcher runs as the normal user.
func launcher(self string) {
	if engineUp() && engineVersion() != version {
		// A newer Svoy.exe was started: replace the running engine (one admin prompt).
		stopEngine()
		if err := shellExec("runas", self, "--engine --install"); err == nil {
			waitEngine(60 * time.Second)
		}
	}
	if !engineUp() {
		started := false
		if client.Hidden("schtasks", "/query", "/tn", "Svoy").Run() == nil {
			if client.Hidden("schtasks", "/run", "/tn", "Svoy").Run() == nil {
				started = waitEngine(8 * time.Second)
			}
		}
		if !started {
			// First start (or task missing): one administrator prompt, then installed.
			if err := shellExec("runas", self, "--engine --install"); err != nil {
				msgBox("Для работы «Свой» нужно разрешение администратора.\nЗапустите программу ещё раз и нажмите «Да».")
				return
			}
			if !waitEngine(60 * time.Second) {
				msgBox("Не удалось запустить службу «Свой». Подробности в журнале:\n" + filepath.Join(dataDir(), "svoy.log"))
				return
			}
		}
	}
	openWindow()
}

func openWindow() {
	tok, _ := os.ReadFile(filepath.Join(dataDir(), "ui.token"))
	url := fmt.Sprintf("http://127.0.0.1:%d/#%s", uiPort, strings.TrimSpace(string(tok)))
	prof := filepath.Join(os.Getenv("LOCALAPPDATA"), "Svoy", "window")
	for _, base := range []string{os.Getenv("ProgramFiles(x86)"), os.Getenv("ProgramFiles"), os.Getenv("LOCALAPPDATA")} {
		edge := filepath.Join(base, "Microsoft", "Edge", "Application", "msedge.exe")
		if _, err := os.Stat(edge); err == nil {
			cmd := exec.Command(edge, "--app="+url, "--window-size=1180,760", "--user-data-dir="+prof,
				"--no-first-run", "--no-default-browser-check", "--disable-features=Translate")
			if cmd.Start() == nil {
				return
			}
		}
	}
	shellExec("open", url, "")
}

func setupLog() {
	dir := dataDir()
	os.MkdirAll(dir, 0755)
	p := filepath.Join(dir, "svoy.log")
	if fi, err := os.Stat(p); err == nil && fi.Size() > 5<<20 {
		os.Rename(p, p+".1")
	}
	f, err := os.OpenFile(p, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0644)
	if err == nil {
		log.SetOutput(f)
	}
	log.SetFlags(log.LstdFlags | log.Lmicroseconds)
}

func runEngine(self string, install bool) {
	setupLog()
	if !isAdmin() {
		log.Print("engine needs administrator rights")
		return
	}
	ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", uiPort))
	if err != nil {
		log.Printf("engine already running: %v", err)
		return
	}
	dir := installDir()
	if err := installFiles(self, dir, install); err != nil {
		log.Printf("install: %v", err)
	}
	wintun.Init(filepath.Join(dir, "wintun.dll"))
	boundControl = client.BoundControl(func() uint32 { return client.PhysicalIfIndex(0) })
	client.CleanupFirewall() // leftovers after a crash or power loss
	serveEngine(dataDir(), ln)
}

func installFiles(self, dir string, full bool) error {
	if err := os.MkdirAll(dir, 0755); err != nil {
		return err
	}
	dll := filepath.Join(dir, "wintun.dll")
	if old, err := os.ReadFile(dll); err != nil || !bytes.Equal(old, wintunDLL) {
		if err := os.WriteFile(dll, wintunDLL, 0644); err != nil {
			return err
		}
	}
	exe := filepath.Join(dir, "Svoy.exe")
	if !strings.EqualFold(filepath.Clean(self), filepath.Clean(exe)) {
		if b, err := os.ReadFile(self); err == nil {
			if old, err := os.ReadFile(exe); err != nil || !bytes.Equal(old, b) {
				os.WriteFile(exe, b, 0755)
			}
		}
	}
	if !full {
		return nil
	}
	// Start the engine at every logon with admin rights, hidden: no prompts afterwards.
	if err := client.Hidden("schtasks", "/create", "/f", "/tn", "Svoy", "/sc", "onlogon", "/rl", "highest",
		"/tr", `"`+exe+`" --engine`).Run(); err != nil {
		log.Printf("schtasks: %v", err)
	}
	// The task must also run on battery and never be stopped after 72 h.
	ps := `$s=New-ScheduledTaskSettingsSet -AllowStartIfOnBatteries -DontStopIfGoingOnBatteries -ExecutionTimeLimit 0 -RestartCount 999 -RestartInterval (New-TimeSpan -Minutes 1); Set-ScheduledTask -TaskName Svoy -Settings $s | Out-Null;` +
		`$w=New-Object -ComObject WScript.Shell;` +
		`foreach($p in @([Environment]::GetFolderPath('CommonDesktopDirectory'),[Environment]::GetFolderPath('CommonPrograms'))){$l=$w.CreateShortcut((Join-Path $p 'Свой.lnk'));$l.TargetPath='` + exe + `';$l.WorkingDirectory='` + dir + `';$l.Save()}`
	if err := client.Hidden("powershell", "-NoProfile", "-ExecutionPolicy", "Bypass", "-Command", ps).Run(); err != nil {
		log.Printf("shortcuts: %v", err)
	}
	return nil
}

func uninstall() {
	if !isAdmin() {
		self, _ := os.Executable()
		shellExec("runas", self, "--uninstall")
		return
	}
	c := http.Client{Timeout: 3 * time.Second}
	tok, _ := os.ReadFile(filepath.Join(dataDir(), "ui.token"))
	req, _ := http.NewRequest("POST", fmt.Sprintf("http://127.0.0.1:%d/api/quit", uiPort), nil)
	req.Header.Set("X-Svoy-Token", strings.TrimSpace(string(tok)))
	c.Do(req)
	time.Sleep(2 * time.Second)
	client.CleanupFirewall()
	client.Hidden("schtasks", "/delete", "/f", "/tn", "Svoy").Run()
	client.Hidden("powershell", "-NoProfile", "-Command",
		`Remove-Item -Force -ErrorAction SilentlyContinue (Join-Path ([Environment]::GetFolderPath('CommonDesktopDirectory')) 'Свой.lnk'),(Join-Path ([Environment]::GetFolderPath('CommonPrograms')) 'Свой.lnk')`).Run()
	os.RemoveAll(dataDir())
	msgBox("«Свой» удалён. Папку " + installDir() + " можно удалить вручную.")
}
