// Package status is what the agent tells its window: whether the ERP answers, what the current Sync is doing, and the recent log.
package status

import (
	"sync"
	"time"
)

// Result is how a Sync ended.
type Result struct {
	At      time.Time `json:"at"`
	OK      bool      `json:"ok"`
	Message string    `json:"message"`
}

// SyncState is the Sync in progress, if any.
type SyncState struct {
	Running   bool      `json:"running"`
	ID        string    `json:"id,omitempty"`
	Phase     string    `json:"phase,omitempty"`
	PhaseAt   time.Time `json:"phaseAt,omitempty"`
	Done      int       `json:"done"`
	Total     int       `json:"total"`
	Read      int       `json:"read"`
	Added     int       `json:"added"`
	StartedAt time.Time `json:"startedAt,omitempty"`
}

// ERPState is the outcome of the agent's latest call to the ERP.
type ERPState struct {
	Known bool      `json:"known"`
	OK    bool      `json:"ok"`
	At    time.Time `json:"at,omitempty"`
	Error string    `json:"error,omitempty"`
}

// UpdateState is what the last look for a new version found.
type UpdateState struct {
	CheckedAt time.Time `json:"checkedAt,omitempty"`
	Latest    string    `json:"latest,omitempty"`
	Newer     bool      `json:"newer"`
	Notes     string    `json:"notes,omitempty"`
	Error     string    `json:"error,omitempty"`
}

// Snapshot is a copy of everything, safe to send as JSON.
type Snapshot struct {
	Version      string      `json:"version"`
	StartedAt    time.Time   `json:"startedAt"`
	Configured   bool        `json:"configured"`
	ERP          ERPState    `json:"erp"`
	Sync         SyncState   `json:"sync"`
	Last         *Result     `json:"last"`
	TallyAddress string      `json:"tallyAddress"`
	Update       UpdateState `json:"update"`
}

// Tracker is safe for use from the agent loop and the window's web handlers at the same time. A nil Tracker ignores every call.
type Tracker struct {
	mu   sync.Mutex
	snap Snapshot
	now  func() time.Time
}

// New makes a Tracker for the given program version.
func New(version string) *Tracker {
	return &Tracker{snap: Snapshot{Version: version, StartedAt: time.Now()}, now: time.Now}
}

func (t *Tracker) do(change func(*Snapshot)) {
	if t == nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	change(&t.snap)
}

// Snapshot returns a copy of the current state.
func (t *Tracker) Snapshot() Snapshot {
	if t == nil {
		return Snapshot{}
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.snap
}

// Running reports whether a Sync is in progress.
func (t *Tracker) Running() bool { return t.Snapshot().Sync.Running }

// SetConfigured records whether the ERP address and secret are set.
func (t *Tracker) SetConfigured(ok bool) { t.do(func(s *Snapshot) { s.Configured = ok }) }

// ERPOK records a successful call to the ERP.
func (t *Tracker) ERPOK() {
	t.do(func(s *Snapshot) { s.ERP = ERPState{Known: true, OK: true, At: t.now()} })
}

// ERPError records a failed call to the ERP.
func (t *Tracker) ERPError(err error) {
	t.do(func(s *Snapshot) { s.ERP = ERPState{Known: true, At: t.now(), Error: err.Error()} })
}

// SyncStart marks a Sync as started against the Tally at address.
func (t *Tracker) SyncStart(id, address string) {
	t.do(func(s *Snapshot) {
		s.Sync = SyncState{Running: true, ID: id, Phase: "Reading groups and ledgers", PhaseAt: t.now(), StartedAt: t.now()}
		s.TallyAddress = address
	})
}

// SyncPhase describes what the Sync is doing now.
func (t *Tracker) SyncPhase(phase string) {
	t.do(func(s *Snapshot) { s.Sync.Phase, s.Sync.PhaseAt = phase, t.now() })
}

// SyncTotal sets how many months the Sync will read.
func (t *Tracker) SyncTotal(total int) { t.do(func(s *Snapshot) { s.Sync.Total = total }) }

// SyncProgress records one finished month.
func (t *Tracker) SyncProgress(read, added int) {
	t.do(func(s *Snapshot) {
		s.Sync.Done++
		s.Sync.Read += read
		s.Sync.Added += added
	})
}

// SyncEnd records how the Sync ended.
func (t *Tracker) SyncEnd(ok bool, message string) {
	t.do(func(s *Snapshot) {
		s.Sync = SyncState{}
		s.Last = &Result{At: t.now(), OK: ok, Message: message}
	})
}

// SetUpdate records what the latest look for a new version found.
func (t *Tracker) SetUpdate(u UpdateState) {
	t.do(func(s *Snapshot) { u.CheckedAt = t.now(); s.Update = u })
}

// LogBook keeps the most recent log lines in memory for the window.
type LogBook struct {
	mu    sync.Mutex
	lines []string
	max   int
}

// NewLogBook keeps up to max lines.
func NewLogBook(max int) *LogBook { return &LogBook{max: max} }

// Add appends one line, dropping the oldest when full.
func (l *LogBook) Add(line string) {
	if l == nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.lines = append(l.lines, line)
	if len(l.lines) > l.max {
		l.lines = append([]string(nil), l.lines[len(l.lines)-l.max:]...)
	}
}

// Tail returns the last n lines (all of them if n is larger).
func (l *LogBook) Tail(n int) []string {
	if l == nil {
		return nil
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if n > len(l.lines) {
		n = len(l.lines)
	}
	return append([]string(nil), l.lines[len(l.lines)-n:]...)
}
