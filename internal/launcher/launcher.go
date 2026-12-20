// Package launcher opens the agent's window: Edge (or Chrome) in app mode, so it looks like a program rather than a web page.
package launcher

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

// Open shows url in its own window, falling back to the default browser.
func Open(url string) error {
	for _, browser := range appBrowsers(os.Getenv) {
		if _, err := os.Stat(browser); err != nil {
			continue
		}
		if err := exec.Command(browser, "--app="+url, "--window-size=1040,820").Start(); err == nil {
			return nil
		}
	}
	return openDefault(url)
}

func appBrowsers(getenv func(string) string) []string {
	if runtime.GOOS != "windows" {
		return nil
	}
	var paths []string
	for _, root := range []string{getenv("ProgramFiles(x86)"), getenv("ProgramFiles"), getenv("LocalAppData")} {
		if root == "" {
			continue
		}
		paths = append(paths,
			filepath.Join(root, "Microsoft", "Edge", "Application", "msedge.exe"),
			filepath.Join(root, "Google", "Chrome", "Application", "chrome.exe"))
	}
	return paths
}

func openDefault(url string) error {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", url)
	case "darwin":
		cmd = exec.Command("open", url)
	case "linux":
		cmd = exec.Command("xdg-open", url)
	default:
		return errors.New("do not know how to open a window on this system")
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("cannot open a window: %w", err)
	}
	return nil
}

// Elevate starts the program again with Administrator rights (Windows asks the user to allow it).
func Elevate(exe string, args ...string) error {
	if runtime.GOOS != "windows" {
		return errors.New("elevation is only needed on Windows")
	}
	quoted := strings.ReplaceAll(exe, "'", "''")
	list := strings.ReplaceAll(strings.Join(args, " "), "'", "''")
	script := fmt.Sprintf("Start-Process -FilePath '%s' -ArgumentList '%s' -Verb RunAs", quoted, list)
	return exec.Command("powershell.exe", "-NoProfile", "-WindowStyle", "Hidden", "-Command", script).Start()
}

// Alert tells the user something when there is no console to print to (the program was started from a shortcut).
func Alert(message string) {
	if runtime.GOOS != "windows" {
		fmt.Fprintln(os.Stderr, message)
		return
	}
	text := strings.ReplaceAll(message, "'", "''")
	script := "Add-Type -AssemblyName PresentationFramework; [void][System.Windows.MessageBox]::Show('" + text + "', 'Tally Agent')"
	_ = exec.Command("powershell.exe", "-NoProfile", "-WindowStyle", "Hidden", "-Command", script).Run()
}
