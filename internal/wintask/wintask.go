// Package wintask installs the agent as a Windows scheduled task that starts at boot as SYSTEM (no one has to sign in) and restarts if the agent stops.
package wintask

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"unicode/utf16"
)

// TaskName is the name shown in Windows Task Scheduler.
const TaskName = "TallyAgent"

// TaskXML is the scheduled task definition. After a self-update the agent exits with a non-zero code and Task Scheduler starts it again.
func TaskXML(exePath string) string {
	return fmt.Sprintf(`<?xml version="1.0" encoding="UTF-16"?>
<Task version="1.2" xmlns="http://schemas.microsoft.com/windows/2004/02/mit/task">
  <RegistrationInfo><Description>ERP: reads Tally when someone presses Sync.</Description></RegistrationInfo>
  <Triggers><BootTrigger><Enabled>true</Enabled><Delay>PT30S</Delay></BootTrigger></Triggers>
  <Principals><Principal id="Author"><UserId>S-1-5-18</UserId><RunLevel>HighestAvailable</RunLevel></Principal></Principals>
  <Settings>
    <MultipleInstancesPolicy>IgnoreNew</MultipleInstancesPolicy>
    <DisallowStartIfOnBatteries>false</DisallowStartIfOnBatteries>
    <StopIfGoingOnBatteries>false</StopIfGoingOnBatteries>
    <StartWhenAvailable>true</StartWhenAvailable>
    <ExecutionTimeLimit>PT0S</ExecutionTimeLimit>
    <RestartOnFailure><Interval>PT1M</Interval><Count>999</Count></RestartOnFailure>
  </Settings>
  <Actions Context="Author">
    <Exec><Command>%s</Command><Arguments>run</Arguments><WorkingDirectory>%s</WorkingDirectory></Exec>
  </Actions>
</Task>
`, escape(exePath), escape(filepath.Dir(exePath)))
}

func escape(s string) string {
	var out bytes.Buffer
	for _, r := range s {
		switch r {
		case '&':
			out.WriteString("&amp;")
		case '<':
			out.WriteString("&lt;")
		case '>':
			out.WriteString("&gt;")
		default:
			out.WriteRune(r)
		}
	}
	return out.String()
}

// encodeUTF16 is how Task Scheduler wants its XML files: UTF-16 little endian with a byte order mark.
func encodeUTF16(text string) []byte {
	units := utf16.Encode([]rune(text))
	out := make([]byte, 2, 2+len(units)*2)
	out[0], out[1] = 0xFF, 0xFE
	for _, unit := range units {
		out = binary.LittleEndian.AppendUint16(out, unit)
	}
	return out
}

func requireWindows() error {
	if runtime.GOOS != "windows" {
		return errors.New("install and uninstall only work on Windows: start the agent with a service manager of your system instead")
	}
	return nil
}

// Install creates (or replaces) the scheduled task that runs exePath at boot, and starts it now. It needs an administrator.
func Install(exePath string) error {
	if err := requireWindows(); err != nil {
		return err
	}
	file, err := os.CreateTemp("", "tally-agent-*.xml")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	if _, err := file.Write(encodeUTF16(TaskXML(exePath))); err != nil {
		file.Close()
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	if err := run("schtasks", "/Create", "/TN", TaskName, "/XML", file.Name(), "/F"); err != nil {
		return err
	}
	return run("schtasks", "/Run", "/TN", TaskName)
}

// Uninstall stops and removes the scheduled task.
func Uninstall() error {
	if err := requireWindows(); err != nil {
		return err
	}
	_ = run("schtasks", "/End", "/TN", TaskName)
	return run("schtasks", "/Delete", "/TN", TaskName, "/F")
}

func run(name string, args ...string) error {
	out, err := exec.Command(name, args...).CombinedOutput()
	if err != nil {
		hint := ""
		if bytes.Contains(bytes.ToLower(out), []byte("denied")) {
			hint = " (open Command Prompt as Administrator and try again)"
		}
		return fmt.Errorf("%s failed: %w: %s%s", name, err, bytes.TrimSpace(out), hint)
	}
	return nil
}

// RestrictFile lets only SYSTEM and Administrators read path, for files that hold the agent secret. It does nothing outside Windows.
func RestrictFile(path string) error {
	if runtime.GOOS != "windows" {
		return os.Chmod(path, 0o600)
	}
	return run("icacls", path, "/inheritance:r", "/grant:r", "*S-1-5-18:F", "*S-1-5-32-544:F")
}

// Start asks Task Scheduler to start the agent task now.
func Start() error {
	if err := requireWindows(); err != nil {
		return err
	}
	return run("schtasks", "/Run", "/TN", TaskName)
}
