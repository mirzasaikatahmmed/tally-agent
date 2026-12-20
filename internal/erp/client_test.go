package erp

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/mirzasaikatahmmed/tally-agent/internal/tally"
)

func TestNextJobSendsTokenAndReadsJob(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer secret" || r.URL.Path != "/api/tally-agent/job" {
			t.Errorf("unexpected request %s %s", r.URL.Path, r.Header.Get("Authorization"))
		}
		_, _ = io.WriteString(w, `{"job":{"id":"r1","host":"127.0.0.1","port":9000,"full":false,"readFrom":"2026-11-04"}}`)
	}))
	defer server.Close()
	job, err := NewClient(server.URL, "secret").NextJob(t.Context())
	if err != nil || job == nil || job.ID != "r1" || job.Port != 9000 || job.ReadFrom == nil || *job.ReadFrom != "2026-11-04" {
		t.Fatalf("job=%+v err=%v", job, err)
	}
}

func TestNoJobIsNil(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, `{"job":null}`) }))
	defer server.Close()
	if job, err := NewClient(server.URL, "t").NextJob(t.Context()); job != nil || err != nil {
		t.Fatalf("job=%+v err=%v", job, err)
	}
}

func TestRejectedTokenIsFatalError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusUnauthorized) }))
	defer server.Close()
	if _, err := NewClient(server.URL, "bad").NextJob(t.Context()); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("got %v", err)
	}
}

func TestSendVouchersPostsXMLAndMasters(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if r.Method != http.MethodPost || r.URL.Path != "/api/tally-agent/runs/r1/vouchers" || len(body) == 0 {
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
		}
		_, _ = io.WriteString(w, `{"vouchers":2,"added":1,"skipped":1}`)
	}))
	defer server.Close()
	chunk, err := NewClient(server.URL, "t").SendVouchers(t.Context(), "r1", "<ENVELOPE/>", tally.Masters{})
	if err != nil || chunk.Vouchers != 2 || chunk.Added != 1 {
		t.Fatalf("chunk=%+v err=%v", chunk, err)
	}
}

func TestServerErrorIncludesStatus(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { http.Error(w, "boom", http.StatusInternalServerError) }))
	defer server.Close()
	if err := NewClient(server.URL, "t").Finish(t.Context(), "r1", true, "ok"); err == nil {
		t.Fatal("a 500 must be an error")
	}
}
