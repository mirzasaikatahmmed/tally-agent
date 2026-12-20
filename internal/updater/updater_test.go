package updater

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func TestNewer(t *testing.T) {
	cases := []struct {
		latest, current string
		want            bool
	}{
		{"v1.2.0", "v1.1.9", true}, {"v1.10.0", "v1.9.0", true}, {"v2.0.0", "v1.99.99", true},
		{"v1.0.0", "v1.0.0", false}, {"v1.0.0", "v1.0.1", false}, {"v1.0.0", "dev", false}, {"nightly", "v1.0.0", false},
	}
	for _, c := range cases {
		if got := Newer(c.latest, c.current); got != c.want {
			t.Errorf("Newer(%q,%q)=%v want %v", c.latest, c.current, got, c.want)
		}
	}
}

// fakeRelease serves a fake GitHub release whose program file has the given content and the given checksum.
func fakeRelease(t *testing.T, tag, content, sum string) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	var server *httptest.Server
	mux.HandleFunc("/repos/o/r/releases/latest", func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprintf(w, `{"tag_name":%q,"assets":[{"name":%q,"browser_download_url":"%s/dl/program"},{"name":"checksums.txt","browser_download_url":"%s/dl/sums"}]}`, tag, AssetName(), server.URL, server.URL)
	})
	mux.HandleFunc("/dl/program", func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, content) })
	mux.HandleFunc("/dl/sums", func(w http.ResponseWriter, _ *http.Request) { fmt.Fprintf(w, "%s  %s\n", sum, AssetName()) })
	server = httptest.NewServer(mux)
	t.Cleanup(server.Close)
	return server
}

func sha(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

func newUpdater(t *testing.T, server *httptest.Server, current string) (*Updater, string) {
	t.Helper()
	exe := filepath.Join(t.TempDir(), "tally-agent")
	if err := os.WriteFile(exe, []byte("old program"), 0o755); err != nil {
		t.Fatal(err)
	}
	u := New("o/r", current, exe)
	u.APIBase, u.HTTP, u.AllowHTTP = server.URL, server.Client(), true
	return u, exe
}

func read(t *testing.T, path string) string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func TestInstallsNewerRelease(t *testing.T) {
	u, exe := newUpdater(t, fakeRelease(t, "v1.1.0", "new program", sha("new program")), "v1.0.0")
	got, err := u.CheckAndApply(t.Context())
	if err != nil || got != "v1.1.0" {
		t.Fatalf("got %q err %v", got, err)
	}
	if read(t, exe) != "new program" || read(t, exe+".old") != "old program" {
		t.Fatal("the program file was not swapped")
	}
	CleanupOld(exe)
	if _, err := os.Stat(exe + ".old"); !os.IsNotExist(err) {
		t.Fatal("the old file should be removed after the restart")
	}
}

func TestSameVersionChangesNothing(t *testing.T) {
	u, exe := newUpdater(t, fakeRelease(t, "v1.0.0", "new program", sha("new program")), "v1.0.0")
	if got, err := u.CheckAndApply(t.Context()); got != "" || err != nil || read(t, exe) != "old program" {
		t.Fatalf("got %q err %v", got, err)
	}
}

func TestWrongChecksumKeepsOldProgram(t *testing.T) {
	u, exe := newUpdater(t, fakeRelease(t, "v1.1.0", "tampered program", sha("the real program")), "v1.0.0")
	if _, err := u.CheckAndApply(t.Context()); err == nil {
		t.Fatal("a checksum mismatch must fail")
	}
	if read(t, exe) != "old program" {
		t.Fatal("the old program must stay")
	}
	if _, err := os.Stat(exe + ".new"); !os.IsNotExist(err) {
		t.Fatal("the bad download must be removed")
	}
}

func TestDevelopmentBuildNeverUpdates(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Error("a dev build must not contact GitHub") }))
	defer server.Close()
	u, _ := newUpdater(t, server, "dev")
	if got, err := u.CheckAndApply(t.Context()); got != "" || err != nil {
		t.Fatalf("got %q err %v", got, err)
	}
}

func TestRefusesPlainHTTPDownloads(t *testing.T) {
	u := New("o/r", "v1.0.0", filepath.Join(t.TempDir(), "x"))
	if _, err := u.get(t.Context(), "http://example.com/file"); err == nil {
		t.Fatal("http downloads must be refused")
	}
}

func TestLatestReportsWithoutInstalling(t *testing.T) {
	u, exe := newUpdater(t, fakeRelease(t, "v1.1.0", "new program", sha("new program")), "v1.0.0")
	info, err := u.Latest(t.Context())
	if err != nil || info.Tag != "v1.1.0" || !info.Newer {
		t.Fatalf("info=%+v err=%v", info, err)
	}
	if read(t, exe) != "old program" {
		t.Fatal("looking must not install")
	}
	u.Current = "v1.1.0"
	if info, _ := u.Latest(t.Context()); info.Newer {
		t.Fatal("the same version is not newer")
	}
	u.Current = "dev"
	if _, err := u.Latest(t.Context()); err == nil {
		t.Fatal("a development build has nothing to compare")
	}
}
