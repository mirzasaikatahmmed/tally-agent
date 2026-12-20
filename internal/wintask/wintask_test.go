package wintask

import (
	"runtime"
	"strings"
	"testing"
)

func TestTaskXMLEscapesAndRestartsOnFailure(t *testing.T) {
	xml := TaskXML(`C:\Tally & Co\tally-agent.exe`)
	for _, want := range []string{`<Command>C:\Tally &amp; Co\tally-agent.exe</Command>`, `<Arguments>run</Arguments>`, `<RestartOnFailure>`, `<BootTrigger>`, `<UserId>S-1-5-18</UserId>`} {
		if !strings.Contains(xml, want) {
			t.Errorf("missing %s", want)
		}
	}
}

func TestTaskXMLHasNoLogonTypeForSystem(t *testing.T) {
	if strings.Contains(TaskXML(`C:\a\b.exe`), "LogonType") {
		t.Fatal("Windows rejects LogonType for the SYSTEM account (seen on Windows Server 2022); the SYSTEM id alone is enough")
	}
}

func TestEncodeUTF16HasByteOrderMark(t *testing.T) {
	got := encodeUTF16("A")
	if len(got) != 4 || got[0] != 0xFF || got[1] != 0xFE || got[2] != 'A' || got[3] != 0 {
		t.Fatalf("got % x", got)
	}
}

func TestInstallRefusesOutsideWindows(t *testing.T) {
	if runtime.GOOS != "windows" && (Install("/x") == nil || Uninstall() == nil) {
		t.Fatal("install and uninstall must refuse on this system")
	}
}
