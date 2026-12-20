// Command tally-agent runs on the computer that can reach Tally. When someone presses Sync on a branch in the ERP, it reads Tally
// (read only) and sends the vouchers to the ERP. It has a window (the "gui" command) for settings, updates and status, and it updates
// itself from the newest GitHub release.
package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/mirzasaikatahmmed/tally-agent/internal/config"
	"github.com/mirzasaikatahmmed/tally-agent/internal/erp"
	"github.com/mirzasaikatahmmed/tally-agent/internal/launcher"
	"github.com/mirzasaikatahmmed/tally-agent/internal/status"
	"github.com/mirzasaikatahmmed/tally-agent/internal/supervisor"
	"github.com/mirzasaikatahmmed/tally-agent/internal/syncer"
	"github.com/mirzasaikatahmmed/tally-agent/internal/tally"
	"github.com/mirzasaikatahmmed/tally-agent/internal/ui"
	"github.com/mirzasaikatahmmed/tally-agent/internal/updater"
	"github.com/mirzasaikatahmmed/tally-agent/internal/wintask"
)

// version is set at build time (-ldflags "-X main.version=v1.2.3"). A build without it is "dev" and never updates itself.
var version = "dev"

const (
	updateEvery = 6 * time.Hour
	// exitRestart is the worker's exit code after an update or a restart from the window; the supervisor starts it again at once.
	exitRestart = supervisor.Restart
	maxLogBytes = 5 << 20
	keyFile     = "ui.key"
)

var errUpdated = errors.New("restart after update")

const usage = `Usage: tally-agent <command>

  gui                              open the Tally Agent window (settings, updates, status, log)
  run                              run the agent in this window and keep it running, also after updates (the default; the installed agent runs this in the background)
  check [--from 2026-12-01] [--tally 127.0.0.1:9000]
                                   read one month of Tally and report; sends nothing
  update                           look for a newer version now and install it
  install                          start the agent automatically when Windows starts, and now (run as Administrator)
  uninstall                        stop it and remove that automatic start
  version                          print the version

Settings live in agent.json next to the program; the window edits them for you.`

func main() {
	os.Exit(run(os.Args[1:]))
}

func run(args []string) int {
	command := "run"
	if len(args) > 0 {
		command, args = args[0], args[1:]
	}
	exe, err := os.Executable()
	if err != nil {
		return fail(err)
	}
	if exe, err = filepath.EvalSymlinks(exe); err != nil {
		return fail(err)
	}
	dir := filepath.Dir(exe)
	switch command {
	case "version", "--version", "-v":
		fmt.Println(version)
		return 0
	case "help", "--help", "-h":
		fmt.Println(usage)
		return 0
	case "install":
		return report(wintask.Install(exe), "Installed. The agent is running now, starts whenever Windows starts, and restarts if it stops.")
	case "uninstall":
		return report(wintask.Uninstall(), "Removed.")
	case "gui":
		return guiCommand(exe)
	case "run":
		return superviseCommand(exe)
	case "worker", "check", "update":
	default:
		fmt.Fprintln(os.Stderr, usage)
		return 2
	}

	path := filepath.Join(dir, "agent.json")
	cfg, err := config.Load(path, os.Getenv)
	if err != nil {
		return fail(err)
	}
	book := status.NewLogBook(400)
	logf, closeLog := logger(dir, book)
	defer closeLog()
	updater.CleanupOld(exe)
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	up := updater.New(cfg.UpdateRepo, version, exe)

	switch command {
	case "check":
		return checkCommand(ctx, cfg, logf, args)
	case "update":
		return updateCommand(ctx, up)
	}
	return runCommand(ctx, config.NewStore(path, cfg, wintask.RestrictFile), dir, logf, book, up)
}

// superviseCommand runs the worker and starts it again whenever it exits to restart or update, so the agent comes back at once
// instead of waiting for Windows Task Scheduler.
func superviseCommand(exe string) int {
	logf, closeLog := logger(filepath.Dir(exe), nil)
	defer closeLog()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	start := func(ctx context.Context) (int, error) {
		cmd := exec.CommandContext(ctx, exe, "worker")
		cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
		cmd.Cancel = func() error {
			if err := cmd.Process.Signal(os.Interrupt); err != nil {
				return cmd.Process.Kill()
			}
			return nil
		}
		cmd.WaitDelay = 15 * time.Second
		if err := cmd.Start(); err != nil {
			return 0, err
		}
		err := cmd.Wait()
		var exited *exec.ExitError
		switch {
		case errors.As(err, &exited):
			return exited.ExitCode(), nil
		case err != nil:
			return 0, err
		}
		return 0, nil
	}
	return supervisor.Run(ctx, start, supervisor.Options{CrashWait: 5 * time.Second, Log: logf})
}

func runCommand(ctx context.Context, store *config.Store, dir string, logf func(string, ...any), book *status.LogBook, up *updater.Updater) int {
	tracker := status.New(version)
	loopCtx, stopLoop := context.WithCancel(ctx)
	defer stopLoop()
	var restarting atomic.Bool
	restart := func() {
		restarting.Store(true)
		stopLoop()
	}

	cfg := store.Get()
	var lastCheck time.Time
	agent := &syncer.Agent{
		Config: store.Get,
		NewERP: func(c config.Config) syncer.ERP { return erp.NewClient(c.ERPURL, c.AgentToken) },
		Tally:  tally.NewClient(cfg.Pause(), logf),
		Status: tracker,
		Log:    logf,
		Now:    time.Now,
		Idle: func(ctx context.Context) error {
			if !*store.Get().AutoUpdate || (!lastCheck.IsZero() && time.Since(lastCheck) < updateEvery) {
				return nil
			}
			lastCheck = time.Now()
			installed, err := up.CheckAndApply(ctx)
			switch {
			case err != nil:
				tracker.SetUpdate(status.UpdateState{Error: err.Error()})
				logf("Update check failed, staying on %s: %v", version, err)
			case installed != "":
				logf("Updated from %s to %s. Restarting.", version, installed)
				return errUpdated
			case version != "dev":
				tracker.SetUpdate(status.UpdateState{Latest: version})
			}
			return nil
		},
	}

	listener, listenErr := ui.Listen(cfg.UIPort)
	if listenErr != nil && ui.AgentAnswers(cfg.UIPort) {
		fmt.Fprintln(os.Stderr, "Another Tally Agent is already running on this computer. Open it from the Tally Agent icon.")
		return supervisor.AlreadyRunning
	}
	var windows sync.WaitGroup
	if key, err := ensureKey(dir); err != nil || listenErr != nil {
		logf("The Tally Agent window is not available: %v", errors.Join(err, listenErr))
		if listener != nil {
			listener.Close()
		}
	} else {
		windows.Add(1)
		go func() {
			defer windows.Done()
			deps := ui.Deps{Store: store, Status: tracker, Log: book, Tally: tally.NewClient(cfg.Pause(), logf), Releases: up, Key: key, Port: cfg.UIPort, Restart: restart, StopSync: agent.Stop}
			if err := ui.Serve(loopCtx, deps, listener); err != nil {
				logf("The Tally Agent window stopped: %v", err)
			}
		}()
	}
	logf("Tally agent %s started.", version)
	err := agent.Loop(loopCtx)
	stopLoop()
	windows.Wait()
	switch {
	case errors.Is(err, errUpdated) || restarting.Load():
		return exitRestart
	case err != nil:
		return fail(err)
	}
	return 0
}

func checkCommand(ctx context.Context, cfg config.Config, logf func(string, ...any), args []string) int {
	set := flag.NewFlagSet("check", flag.ContinueOnError)
	address := set.String("tally", "127.0.0.1:9000", "Tally address as host:port")
	from := set.String("from", time.Now().Format("2006-01")+"-01", "a day in the month to read, yyyy-mm-dd")
	if err := set.Parse(args); err != nil {
		return 2
	}
	lines, err := syncer.Check(ctx, tally.NewClient(cfg.Pause(), logf), *address, *from)
	if err != nil {
		return fail(err)
	}
	for _, line := range lines {
		fmt.Println(line)
	}
	return 0
}

func updateCommand(ctx context.Context, up *updater.Updater) int {
	if version == "dev" {
		return fail(errors.New("this is a development build, which does not update itself"))
	}
	installed, err := up.CheckAndApply(ctx)
	switch {
	case err != nil:
		return fail(err)
	case installed == "":
		fmt.Println("Already up to date:", version)
	default:
		fmt.Printf("Updated from %s to %s. Start the agent again.\n", version, installed)
	}
	return 0
}

// guiCommand opens the window. It needs Administrator rights because the window's key is readable only by Administrators and SYSTEM.
func guiCommand(exe string) int {
	dir := filepath.Dir(exe)
	key, err := waitForKey(dir)
	if errors.Is(err, fs.ErrPermission) && runtime.GOOS == "windows" {
		if elevateErr := launcher.Elevate(exe, "gui"); elevateErr != nil {
			launcher.Alert("Tally Agent needs Administrator rights to open: " + elevateErr.Error())
			return 1
		}
		return 0
	}
	if err != nil {
		launcher.Alert(err.Error())
		return 1
	}
	port := config.DefaultUIPort
	if cfg, err := config.Load(filepath.Join(dir, "agent.json"), os.Getenv); err == nil {
		port = cfg.UIPort
	}
	if err := waitForWindow(port); err != nil {
		launcher.Alert(err.Error())
		return 1
	}
	if err := launcher.Open(fmt.Sprintf("http://127.0.0.1:%d/?key=%s", port, key)); err != nil {
		launcher.Alert(err.Error())
		return 1
	}
	return 0
}

// waitForKey reads the window's key, asking Windows to start the agent if it has not made it yet.
func waitForKey(dir string) (string, error) {
	path := filepath.Join(dir, keyFile)
	started := false
	for deadline := time.Now().Add(30 * time.Second); time.Now().Before(deadline); time.Sleep(time.Second) {
		raw, err := os.ReadFile(path)
		if err == nil {
			return strings.TrimSpace(string(raw)), nil
		}
		if !errors.Is(err, fs.ErrNotExist) {
			return "", err
		}
		if !started {
			started = true
			_ = wintask.Start()
		}
	}
	return "", errors.New("the Tally Agent is not running. Run \"tally-agent install\" as Administrator, or start it with \"tally-agent run\"")
}

func waitForWindow(port int) error {
	client := &http.Client{Timeout: 2 * time.Second}
	for deadline := time.Now().Add(30 * time.Second); time.Now().Before(deadline); time.Sleep(time.Second) {
		res, err := client.Get(fmt.Sprintf("http://127.0.0.1:%d/healthz", port))
		if err == nil {
			res.Body.Close()
			if res.StatusCode == http.StatusOK {
				return nil
			}
		}
	}
	return fmt.Errorf("the Tally Agent does not answer on port %d. If it was just installed, wait a minute and open it again", port)
}

// ensureKey returns the key that opens the window, making it the first time. Only Administrators and SYSTEM can read the file.
func ensureKey(dir string) (string, error) {
	path := filepath.Join(dir, keyFile)
	raw, err := os.ReadFile(path)
	if err == nil && len(strings.TrimSpace(string(raw))) >= 32 {
		return strings.TrimSpace(string(raw)), nil
	}
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return "", err
	}
	buf := make([]byte, 24)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	key := hex.EncodeToString(buf)
	if err := os.WriteFile(path, []byte(key+"\n"), 0o600); err != nil {
		return "", err
	}
	if err := wintask.RestrictFile(path); err != nil {
		return "", err
	}
	return key, nil
}

// logger writes each line to the console, to agent.log next to the program (kept to about 5 MB, one old copy) and to the window's log.
func logger(dir string, book *status.LogBook) (func(string, ...any), func()) {
	path := filepath.Join(dir, "agent.log")
	if info, err := os.Stat(path); err == nil && info.Size() > maxLogBytes {
		_ = os.Rename(path, path+".old")
	}
	var out io.Writer = os.Stdout
	closer := func() {}
	if file, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600); err == nil {
		out = io.MultiWriter(os.Stdout, file)
		closer = func() { _ = file.Close() }
	}
	return func(format string, args ...any) {
		line := fmt.Sprintf("%s %s", time.Now().Format("2006-01-02 15:04:05"), fmt.Sprintf(format, args...))
		fmt.Fprintln(out, line)
		book.Add(line)
	}, closer
}

func report(err error, done string) int {
	if err != nil {
		return fail(err)
	}
	fmt.Println(done)
	return 0
}

func fail(err error) int {
	fmt.Fprintln(os.Stderr, "Error:", err)
	return 1
}
