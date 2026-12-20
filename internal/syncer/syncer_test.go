package syncer

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/mirzasaikatahmmed/tally-agent/internal/config"
	"github.com/mirzasaikatahmmed/tally-agent/internal/erp"
	"github.com/mirzasaikatahmmed/tally-agent/internal/status"
	"github.com/mirzasaikatahmmed/tally-agent/internal/tally"
)

type fakeERP struct {
	jobs     []*erp.Job
	sent     []string
	finished []string
	ok       []bool
}

func (f *fakeERP) NextJob(context.Context) (*erp.Job, error) {
	if len(f.jobs) == 0 {
		return nil, nil
	}
	job := f.jobs[0]
	f.jobs = f.jobs[1:]
	return job, nil
}

func (f *fakeERP) SendVouchers(_ context.Context, _ string, xml string, _ tally.Masters) (erp.Chunk, error) {
	f.sent = append(f.sent, xml)
	return erp.Chunk{Vouchers: tally.CountVouchers(xml), Added: 1}, nil
}

func (f *fakeERP) Finish(_ context.Context, _ string, ok bool, message string) error {
	f.ok = append(f.ok, ok)
	f.finished = append(f.finished, message)
	return nil
}

// fakeTally answers like Tally: groups, ledgers, and vouchers only in December 2026.
func fakeTally(t *testing.T) (host string, port int) {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body := new(strings.Builder)
		buf := make([]byte, 4096)
		for {
			n, err := r.Body.Read(buf)
			body.Write(buf[:n])
			if err != nil {
				break
			}
		}
		text := body.String()
		switch {
		case strings.Contains(text, "<ID>Gs</ID>"):
			_, _ = w.Write([]byte(`<ENVELOPE><GROUP NAME="Sundry Debtors"><PARENT>Current Assets</PARENT></GROUP></ENVELOPE>`))
		case strings.Contains(text, "<ID>Ls</ID>"):
			_, _ = w.Write([]byte(`<ENVELOPE><LEDGER NAME="Cash"><PARENT>Cash-in-Hand</PARENT></LEDGER></ENVELOPE>`))
		case strings.Contains(text, "<SVFROMDATE>20261201"):
			_, _ = w.Write([]byte(`<ENVELOPE><VOUCHER REMOTEID="a"><ALLLEDGERENTRIES.LIST/></VOUCHER><VOUCHER REMOTEID="b"><ALLLEDGERENTRIES.LIST/></VOUCHER></ENVELOPE>`))
		default:
			_, _ = w.Write([]byte(`<ENVELOPE></ENVELOPE>`))
		}
	}))
	t.Cleanup(server.Close)
	h, p, err := net.SplitHostPort(strings.TrimPrefix(server.URL, "http://"))
	if err != nil {
		t.Fatal(err)
	}
	port, _ = strconv.Atoi(p)
	return h, port
}

func newAgent(f *fakeERP) *Agent {
	client := tally.NewClient(0, func(string, ...any) {})
	client.Sleep = func(context.Context, time.Duration) {}
	cfg := config.Config{ERPURL: "https://erp.example.com", AgentToken: "t", PollSeconds: 2}
	return &Agent{
		Config: func() config.Config { return cfg },
		NewERP: func(config.Config) ERP { return f },
		Tally:  client, Status: status.New("test"),
		Log: func(string, ...any) {},
		Now: func() time.Time { return time.Date(2026, 12, 20, 0, 0, 0, 0, time.UTC) },
	}
}

func TestRunJobSendsOnlyMonthsThatHaveVouchers(t *testing.T) {
	host, port := fakeTally(t)
	from := "2026-11-04"
	f := &fakeERP{}
	agent := newAgent(f)
	err := agent.RunJob(t.Context(), agent.Config(), &erp.Job{ID: "run-1", Host: host, Port: port, ReadFrom: &from})
	if err != nil {
		t.Fatal(err)
	}
	if len(f.sent) != 1 || len(f.finished) != 1 || !f.ok[0] || !strings.Contains(f.finished[0], "Read 2 vouchers") {
		t.Fatalf("sent=%d finished=%v ok=%v", len(f.sent), f.finished, f.ok)
	}
	s := agent.Status.Snapshot()
	if s.Sync.Running || s.Last == nil || !s.Last.OK || s.TallyAddress == "" {
		t.Fatalf("the app must be told how it went: %+v", s)
	}
}

func TestLoopReportsFailureAndStopsWhenIdleSaysSo(t *testing.T) {
	f := &fakeERP{jobs: []*erp.Job{{ID: "run-2", Host: "127.0.0.1", Port: 1}}}
	agent := newAgent(f)
	stop := errors.New("stop")
	agent.Idle = func(context.Context) error { return stop }
	if err := agent.Loop(t.Context()); !errors.Is(err, stop) {
		t.Fatalf("want stop, got %v", err)
	}
	if len(f.ok) != 1 || f.ok[0] || !strings.Contains(f.finished[0], "first day of the books") {
		t.Fatalf("a job with no start date must be reported as failed: ok=%v %v", f.ok, f.finished)
	}
	if s := agent.Status.Snapshot(); s.Last == nil || s.Last.OK {
		t.Fatalf("the app must show the failure: %+v", s.Last)
	}
}

func TestLoopWaitsQuietlyUntilConfigured(t *testing.T) {
	f := &fakeERP{}
	agent := newAgent(f)
	agent.Config = func() config.Config { return config.Config{PollSeconds: 2} }
	stop := errors.New("stop")
	agent.Idle = func(context.Context) error { return stop }
	if err := agent.Loop(t.Context()); !errors.Is(err, stop) {
		t.Fatalf("want stop, got %v", err)
	}
	if agent.Status.Snapshot().Configured || agent.Status.Snapshot().ERP.Known {
		t.Fatal("without settings the agent must not call the ERP")
	}
}

func TestRejectedTokenIsShownNotFatal(t *testing.T) {
	agent := newAgent(&fakeERP{})
	agent.NewERP = func(config.Config) ERP { return &rejecting{} }
	stop := errors.New("stop")
	agent.Idle = func(context.Context) error { return stop }
	if err := agent.Loop(t.Context()); !errors.Is(err, stop) {
		t.Fatalf("a rejected token must not end the agent: %v", err)
	}
	if s := agent.Status.Snapshot(); !s.ERP.Known || s.ERP.OK || !strings.Contains(s.ERP.Error, "agent token") {
		t.Fatalf("the app must show why: %+v", s.ERP)
	}
}

type rejecting struct{ fakeERP }

func (*rejecting) NextJob(context.Context) (*erp.Job, error) { return nil, erp.ErrUnauthorized }

func TestCheckLooksRight(t *testing.T) {
	host, port := fakeTally(t)
	client := tally.NewClient(0, func(string, ...any) {})
	client.Sleep = func(context.Context, time.Duration) {}
	lines, err := Check(t.Context(), client, host+":"+strconv.Itoa(port), "2026-12-01")
	if err != nil {
		t.Fatal(err)
	}
	if len(lines) != 4 || !strings.Contains(lines[1], "2026-12-01 to 2026-12-31: 2 vouchers") || !strings.Contains(lines[2], "Tally took") || lines[3] != "Looks right." {
		t.Fatalf("unexpected %v", lines)
	}
}

func TestStopEndsTheSyncAndTellsTheERP(t *testing.T) {
	hanging := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body) // the server only notices a hung-up client after the body was read
		<-r.Context().Done()
	}))
	defer hanging.Close()
	host, portText, _ := net.SplitHostPort(strings.TrimPrefix(hanging.URL, "http://"))
	port, _ := strconv.Atoi(portText)
	from := "2026-12-01"
	f := &fakeERP{jobs: []*erp.Job{{ID: "run-3", Host: host, Port: port, ReadFrom: &from}}}
	agent := newAgent(f)
	done := errors.New("done")
	agent.Idle = func(context.Context) error { return done }
	result := make(chan error, 1)
	go func() { result <- agent.Loop(t.Context()) }()
	deadline := time.Now().Add(5 * time.Second)
	for !agent.Status.Running() {
		if time.Now().After(deadline) {
			t.Fatal("the Sync never started")
		}
		time.Sleep(5 * time.Millisecond)
	}
	if !agent.Stop() {
		t.Fatal("Stop must report that a Sync was running")
	}
	select {
	case err := <-result:
		if !errors.Is(err, done) {
			t.Fatalf("got %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the Sync did not end after Stop")
	}
	if len(f.ok) != 1 || f.ok[0] || !strings.Contains(f.finished[0], "Stopped by the user") {
		t.Fatalf("the ERP must be told the run was stopped: ok=%v %v", f.ok, f.finished)
	}
	if agent.Stop() {
		t.Fatal("nothing is running any more")
	}
	if s := agent.Status.Snapshot(); s.Sync.Running || s.Last == nil || s.Last.OK {
		t.Fatalf("the window must show it stopped: %+v", s)
	}
}
