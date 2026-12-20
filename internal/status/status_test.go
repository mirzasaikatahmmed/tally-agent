package status

import (
	"errors"
	"testing"
)

func TestSyncLifecycle(t *testing.T) {
	tr := New("v1.0.0")
	tr.SyncStart("run-1", "127.0.0.1:9000")
	tr.SyncTotal(3)
	tr.SyncProgress(40, 5)
	tr.SyncProgress(10, 0)
	s := tr.Snapshot()
	if !tr.Running() || s.Sync.Done != 2 || s.Sync.Total != 3 || s.Sync.Read != 50 || s.Sync.Added != 5 || s.TallyAddress != "127.0.0.1:9000" {
		t.Fatalf("unexpected %+v", s)
	}
	tr.SyncEnd(true, "done")
	s = tr.Snapshot()
	if tr.Running() || s.Last == nil || !s.Last.OK || s.Last.Message != "done" {
		t.Fatalf("unexpected %+v", s)
	}
}

func TestERPState(t *testing.T) {
	tr := New("v1")
	tr.ERPError(errors.New("down"))
	if s := tr.Snapshot(); !s.ERP.Known || s.ERP.OK || s.ERP.Error != "down" {
		t.Fatalf("unexpected %+v", s.ERP)
	}
	tr.ERPOK()
	if s := tr.Snapshot(); !s.ERP.OK || s.ERP.Error != "" {
		t.Fatalf("unexpected %+v", s.ERP)
	}
}

func TestNilTrackerIsSafe(t *testing.T) {
	var tr *Tracker
	tr.ERPOK()
	tr.SyncStart("a", "b")
	if tr.Running() {
		t.Fatal("a nil tracker is never running")
	}
}

func TestLogBookKeepsTheNewestLines(t *testing.T) {
	book := NewLogBook(3)
	for _, line := range []string{"a", "b", "c", "d", "e"} {
		book.Add(line)
	}
	got := book.Tail(10)
	if len(got) != 3 || got[0] != "c" || got[2] != "e" {
		t.Fatalf("got %v", got)
	}
	if tail := book.Tail(2); len(tail) != 2 || tail[0] != "d" {
		t.Fatalf("got %v", tail)
	}
}
