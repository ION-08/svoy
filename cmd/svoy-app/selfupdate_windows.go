//go:build windows

package main

import (
	"log"
	"os"
	"path/filepath"
	"time"

	"svoy/internal/client"
)

func platformExtras(e *engine) {
	os.Remove(filepath.Join(installDir(), "Svoy.old.exe"))
	go runTray(e)
	go e.updateLoop()
}

// updateLoop checks for a new Svoy.exe shortly after start and then every hour.
func (e *engine) updateLoop() {
	time.Sleep(90 * time.Second)
	for {
		f, b, err := fetchUpdate("windows")
		switch {
		case err != nil:
			log.Printf("update check: %v", err)
		case f != nil:
			e.addEvent("найдено обновление " + f.Version + ", устанавливаю")
			if err := e.applyUpdate(b); err != nil {
				log.Printf("update apply: %v", err)
				e.addEvent("обновление не установлено: " + err.Error())
			}
		}
		time.Sleep(time.Hour)
	}
}

// applyUpdate swaps Svoy.exe in Program Files and restarts the engine through its scheduled task.
func (e *engine) applyUpdate(b []byte) error {
	dir := installDir()
	exe := filepath.Join(dir, "Svoy.exe")
	nw := filepath.Join(dir, "Svoy.new.exe")
	old := filepath.Join(dir, "Svoy.old.exe")
	if err := os.WriteFile(nw, b, 0755); err != nil {
		return err
	}
	os.Remove(old)
	if _, err := os.Stat(exe); err == nil {
		if err := os.Rename(exe, old); err != nil { // a running exe can be renamed, not overwritten
			os.Remove(nw)
			return err
		}
	}
	if err := os.Rename(nw, exe); err != nil {
		os.Rename(old, exe)
		return err
	}
	log.Printf("updated Svoy.exe, restarting")
	// Start the new engine a few seconds after this one exits (the task keeps admin rights).
	client.Hidden("cmd", "/c", "ping -n 4 127.0.0.1 >nul & schtasks /run /tn Svoy").Start()
	e.disconnect()
	removeTrayIcon()
	os.Exit(0)
	return nil
}
