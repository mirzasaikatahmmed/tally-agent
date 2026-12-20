// Command tally-agent runs on the computer that can reach Tally. When someone presses Sync on a branch in the ERP, it reads
// Tally (read only) and sends the vouchers to the ERP. It also updates itself from the newest GitHub release.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/mirzasaikatahmmed/tally-agent/internal/config"
	"github.com/mirzasaikatahmmed/tally-agent/internal/erp"
	"github.com/mirzasaikatahmmed/tally-agent/internal/syncer"
	"github.com/mirzasaikatahmmed/tally-agent/internal/tally"
	"github.com/mirzasaikatahmmed/tally-agent/internal/updater"
	"github.com/mirzasaikatahmmed/tally-agent/internal/wintask"
)

// version is set at build time (-ldflags "-X main.version=v1.2.3"). A build without it is "dev" and never updates itself.
var version = "dev"

const (
	updateEvery = 6 * time.Hour
	// exitUpdated is the exit code after installing a new version. Task Scheduler restarts the agent on a non-zero exit.
	exitUpdated = 3
	maxLogBytes = 5 << 20
)

const usage = `Usage: tally-agent <command>

  run                              wait for Sync requests (the default)
  check [--from 2026-12-01] [--tally 127.0.0.1:9000]
                                   read one month of Tally and report; sends nothing
  update                           look for a newer version now and install it
  install                          start the agent automatically when Windows starts, and now (run as Administrator)
  uninstall                        stop it and remove that automatic start
  version                          print the version

Settings are read from agent.json next to the program (see agent.example.json).`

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
	case "run", "check", "update":
	default:
		fmt.Fprintln(os.Stderr, usage)
		return 2
	}

	cfg, err := config.Load(filepath.Join(filepath.Dir(exe), "agent.json"), os.Getenv)
	if err != nil {
		return fail(err)
	}
	logf, closeLog := logger(filepath.Dir(exe))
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
	return runCommand(ctx, cfg, logf, up)
}

func runCommand(ctx context.Context, cfg config.Config, logf func(string, ...any), up *updater.Updater) int {
	if err := cfg.RequireERP(); err != nil {
		return fail(err)
	}
	var lastCheck time.Time
	restart := errors.New("restart after update")
	agent := &syncer.Agent{
		ERP:       erp.NewClient(cfg.ERPURL, cfg.AgentToken),
		Tally:     tally.NewClient(cfg.Pause(), logf),
		BooksFrom: cfg.BooksFrom,
		Poll:      cfg.Poll(),
		Log:       logf,
		Now:       time.Now,
		Idle: func(ctx context.Context) error {
			if !*cfg.AutoUpdate || (!lastCheck.IsZero() && time.Since(lastCheck) < updateEvery) {
				return nil
			}
			lastCheck = time.Now()
			installed, err := up.CheckAndApply(ctx)
			switch {
			case err != nil:
				logf("Update check failed, staying on %s: %v", version, err)
			case installed != "":
				logf("Updated from %s to %s. Restarting.", version, installed)
				return restart
			}
			return nil
		},
	}
	logf("Tally agent %s started. Asking %s every %ds.", version, cfg.ERPURL, cfg.PollSeconds)
	err := agent.Loop(ctx)
	switch {
	case errors.Is(err, restart):
		return exitUpdated
	case err != nil:
		return fail(err)
	}
	return 0
}

func checkCommand(ctx context.Context, cfg config.Config, logf func(string, ...any), args []string) int {
	set := flag.NewFlagSet("check", flag.ContinueOnError)
	address := set.String("tally", "127.0.0.1:9000", "Tally address as host:port")
	from := set.String("from", time.Now().Format("2006-01")+"-01", "first day to read, yyyy-mm-dd")
	if err := set.Parse(args); err != nil {
		return 2
	}
	agent := &syncer.Agent{Tally: tally.NewClient(cfg.Pause(), logf), Log: logf, Now: time.Now}
	lines, err := agent.Check(ctx, *address, *from)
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

// logger writes each line to the console and to agent.log next to the program (kept to about 5 MB, one old copy).
func logger(dir string) (func(string, ...any), func()) {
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
		fmt.Fprintf(out, "%s %s\n", time.Now().Format("2006-01-02 15:04:05"), fmt.Sprintf(format, args...))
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
