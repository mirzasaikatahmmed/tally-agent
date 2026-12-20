package launcher

import (
	"runtime"
	"strings"
	"testing"
)

func TestAppBrowsersListsEdgeBeforeChrome(t *testing.T) {
	env := map[string]string{"ProgramFiles(x86)": `C:\Program Files (x86)`, "ProgramFiles": `C:\Program Files`}
	got := appBrowsers(func(k string) string { return env[k] })
	if runtime.GOOS != "windows" {
		if len(got) != 0 {
			t.Fatalf("only Windows has app-mode browsers to look for, got %v", got)
		}
		return
	}
	if len(got) != 4 || !strings.HasSuffix(got[0], "msedge.exe") || !strings.HasSuffix(got[1], "chrome.exe") {
		t.Fatalf("unexpected %v", got)
	}
}
