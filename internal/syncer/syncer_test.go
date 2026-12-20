package syncer

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/mirzasaikatahmmed/tally-agent/internal/erp"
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
	return &Agent{ERP: f, Tally: client, Poll: time.Millisecond, Log: func(string, ...any) {}, Now: func() time.Time { return time.Date(2026, 12, 20, 0, 0, 0, 0, time.UTC) }}
}

func TestRunJobSendsOnlyMonthsThatHaveVouchers(t *testing.T) {
	host, port := fakeTally(t)
	from := "2026-11-04"
	f := &fakeERP{}
	err := newAgent(f).RunJob(t.Context(), &erp.Job{ID: "run-1", Host: host, Port: port, ReadFrom: &from})
	if err != nil {
		t.Fatal(err)
	}
	if len(f.sent) != 1 || len(f.finished) != 1 || !f.ok[0] || !strings.Contains(f.finished[0], "Read 2 vouchers") {
		t.Fatalf("sent=%d finished=%v ok=%v", len(f.sent), f.finished, f.ok)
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
	if len(f.ok) != 1 || f.ok[0] || !strings.Contains(f.finished[0], "books_from") {
		t.Fatalf("a job with no start date must be reported as failed: ok=%v %v", f.ok, f.finished)
	}
}

func TestCheckLooksRight(t *testing.T) {
	host, port := fakeTally(t)
	lines, err := newAgent(&fakeERP{}).Check(t.Context(), host+":"+strconv.Itoa(port), "2026-12-01")
	if err != nil {
		t.Fatal(err)
	}
	if len(lines) != 3 || !strings.Contains(lines[1], "2026-12-01 to 2026-12-31: 2 vouchers") || lines[2] != "Looks right." {
		t.Fatalf("unexpected %v", lines)
	}
}
