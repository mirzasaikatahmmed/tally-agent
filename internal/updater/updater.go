// Package updater lets the agent replace its own program file with the newest release published on GitHub.
package updater

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"runtime"
	"strconv"
	"strings"
	"time"
)

const (
	maxProgram   = 200 << 20
	checksumFile = "checksums.txt"
)

// Updater checks a GitHub repository's latest release and swaps in the new program file when it is newer.
type Updater struct {
	Repo      string
	Current   string
	ExePath   string
	APIBase   string
	HTTP      *http.Client
	AllowHTTP bool
}

// New makes an Updater for the running program.
func New(repo, current, exePath string) *Updater {
	return &Updater{Repo: repo, Current: current, ExePath: exePath, APIBase: "https://api.github.com", HTTP: &http.Client{Timeout: 10 * time.Minute}}
}

// AssetName is the release file for this operating system, such as tally-agent-windows-amd64.exe.
func AssetName() string {
	name := "tally-agent-" + runtime.GOOS + "-" + runtime.GOARCH
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	return name
}

type release struct {
	Tag    string `json:"tag_name"`
	Body   string `json:"body"`
	Assets []struct {
		Name string `json:"name"`
		URL  string `json:"browser_download_url"`
	} `json:"assets"`
}

// Newer reports whether version latest is higher than current. Versions look like v1.2.3; anything else is never newer.
func Newer(latest, current string) bool {
	l, okLatest := parseVersion(latest)
	c, okCurrent := parseVersion(current)
	if !okLatest || !okCurrent {
		return false
	}
	for i := range l {
		if l[i] != c[i] {
			return l[i] > c[i]
		}
	}
	return false
}

func parseVersion(v string) ([3]int, bool) {
	var out [3]int
	parts := strings.Split(strings.TrimPrefix(v, "v"), ".")
	if len(parts) != 3 {
		return out, false
	}
	for i, part := range parts {
		n, err := strconv.Atoi(part)
		if err != nil || n < 0 {
			return out, false
		}
		out[i] = n
	}
	return out, true
}

// CleanupOld removes the previous program file left behind by an update.
func CleanupOld(exePath string) { _ = os.Remove(exePath + ".old") }

// Info is what the newest release looks like compared with the running program.
type Info struct {
	Tag   string `json:"tag"`
	Notes string `json:"notes"`
	Newer bool   `json:"newer"`
}

// Latest looks at the newest release without installing it.
func (u *Updater) Latest(ctx context.Context) (Info, error) {
	if _, ok := parseVersion(u.Current); !ok {
		return Info{}, errors.New("this is a development build, which does not update itself")
	}
	rel, err := u.latestRelease(ctx)
	if err != nil {
		return Info{}, err
	}
	notes := rel.Body
	if len(notes) > 2000 {
		notes = notes[:2000]
	}
	return Info{Tag: rel.Tag, Notes: notes, Newer: Newer(rel.Tag, u.Current)}, nil
}

func (u *Updater) latestRelease(ctx context.Context) (release, error) {
	var rel release
	if err := u.getJSON(ctx, u.APIBase+"/repos/"+u.Repo+"/releases/latest", &rel); err != nil {
		return release{}, fmt.Errorf("checking for a new version: %w", err)
	}
	return rel, nil
}

// CheckAndApply installs the newest release if it is newer than the running version. It returns the new version, or "" if nothing changed.
// The program file is only replaced after the download matches the release's checksum; on any failure the old file is kept.
func (u *Updater) CheckAndApply(ctx context.Context) (string, error) {
	if _, ok := parseVersion(u.Current); !ok {
		return "", nil
	}
	rel, err := u.latestRelease(ctx)
	if err != nil {
		return "", err
	}
	if !Newer(rel.Tag, u.Current) {
		return "", nil
	}
	program, sums := "", ""
	for _, asset := range rel.Assets {
		switch asset.Name {
		case AssetName():
			program = asset.URL
		case checksumFile:
			sums = asset.URL
		}
	}
	if program == "" || sums == "" {
		return "", fmt.Errorf("release %s has no %s or %s", rel.Tag, AssetName(), checksumFile)
	}
	want, err := u.expectedChecksum(ctx, sums)
	if err != nil {
		return "", err
	}
	next := u.ExePath + ".new"
	if err := u.download(ctx, program, next, want); err != nil {
		_ = os.Remove(next)
		return "", err
	}
	if err := swap(u.ExePath, next); err != nil {
		_ = os.Remove(next)
		return "", err
	}
	return rel.Tag, nil
}

func (u *Updater) expectedChecksum(ctx context.Context, sumsURL string) (string, error) {
	body, err := u.get(ctx, sumsURL)
	if err != nil {
		return "", fmt.Errorf("downloading %s: %w", checksumFile, err)
	}
	defer body.Close()
	scanner := bufio.NewScanner(io.LimitReader(body, 1<<20))
	for scanner.Scan() {
		fields := strings.Fields(scanner.Text())
		if len(fields) == 2 && strings.TrimPrefix(fields[1], "*") == AssetName() {
			return strings.ToLower(fields[0]), nil
		}
	}
	return "", fmt.Errorf("%s does not list %s", checksumFile, AssetName())
}

func (u *Updater) download(ctx context.Context, from, to, want string) error {
	body, err := u.get(ctx, from)
	if err != nil {
		return fmt.Errorf("downloading the new version: %w", err)
	}
	defer body.Close()
	file, err := os.OpenFile(to, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o755)
	if err != nil {
		return err
	}
	hash := sha256.New()
	written, copyErr := io.Copy(io.MultiWriter(file, hash), io.LimitReader(body, maxProgram+1))
	if closeErr := file.Close(); copyErr == nil {
		copyErr = closeErr
	}
	switch {
	case copyErr != nil:
		return fmt.Errorf("saving the new version: %w", copyErr)
	case written > maxProgram:
		return errors.New("the new version is larger than expected")
	case hex.EncodeToString(hash.Sum(nil)) != want:
		return errors.New("the downloaded file does not match its checksum, so it was not installed")
	}
	return nil
}

// swap replaces exe with next. A running Windows program cannot be overwritten but can be renamed, so the old file is renamed aside first.
func swap(exe, next string) error {
	old := exe + ".old"
	_ = os.Remove(old)
	if err := os.Rename(exe, old); err != nil {
		return fmt.Errorf("moving the old version aside: %w", err)
	}
	if err := os.Rename(next, exe); err != nil {
		if restoreErr := os.Rename(old, exe); restoreErr != nil {
			return fmt.Errorf("installing the new version failed (%v) and the old one could not be restored: %w", err, restoreErr)
		}
		return fmt.Errorf("installing the new version: %w", err)
	}
	return nil
}

func (u *Updater) get(ctx context.Context, rawURL string) (io.ReadCloser, error) {
	parsed, err := url.Parse(rawURL)
	if err != nil || (parsed.Scheme != "https" && !u.AllowHTTP) {
		return nil, fmt.Errorf("refusing to download from %q", rawURL)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "tally-agent")
	res, err := u.HTTP.Do(req)
	if err != nil {
		return nil, err
	}
	if res.StatusCode != http.StatusOK {
		res.Body.Close()
		return nil, fmt.Errorf("GitHub answered %d", res.StatusCode)
	}
	return res.Body, nil
}

func (u *Updater) getJSON(ctx context.Context, rawURL string, out any) error {
	body, err := u.get(ctx, rawURL)
	if err != nil {
		return err
	}
	defer body.Close()
	return json.NewDecoder(io.LimitReader(body, 4<<20)).Decode(out)
}
