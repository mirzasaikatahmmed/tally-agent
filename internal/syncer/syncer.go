// Package syncer runs the agent's work: wait for Sync requests, read Tally month by month and hand the vouchers to the ERP.
package syncer

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/mirzasaikatahmmed/tally-agent/internal/erp"
	"github.com/mirzasaikatahmmed/tally-agent/internal/tally"
)

// ERP is the part of the ERP client the agent uses.
type ERP interface {
	NextJob(ctx context.Context) (*erp.Job, error)
	SendVouchers(ctx context.Context, runID, xml string, masters tally.Masters) (erp.Chunk, error)
	Finish(ctx context.Context, runID string, ok bool, message string) error
}

// Agent reads Tally for the ERP.
type Agent struct {
	ERP       ERP
	Tally     *tally.Client
	BooksFrom string
	Poll      time.Duration
	Log       func(format string, args ...any)
	Now       func() time.Time
	// Idle runs between polls when there is no work. A non-nil error stops the loop (used for self-update).
	Idle func(ctx context.Context) error
}

// Loop waits for Sync requests until ctx ends, the ERP rejects the token, or Idle asks to stop.
func (a *Agent) Loop(ctx context.Context) error {
	for ctx.Err() == nil {
		job, err := a.ERP.NextJob(ctx)
		switch {
		case errors.Is(err, erp.ErrUnauthorized):
			return err
		case err != nil:
			if ctx.Err() != nil {
				return nil
			}
			a.Log("Cannot reach the ERP: %v", err)
		case job != nil:
			a.runAndReport(ctx, job)
			continue
		}
		if a.Idle != nil {
			if err := a.Idle(ctx); err != nil {
				return err
			}
		}
		select {
		case <-ctx.Done():
		case <-time.After(a.Poll):
		}
	}
	return nil
}

func (a *Agent) runAndReport(ctx context.Context, job *erp.Job) {
	if err := a.RunJob(ctx, job); err != nil {
		a.Log("Sync failed: %v", err)
		// The run may be abandoned by a shutdown, so the report gets its own short deadline.
		report, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		defer cancel()
		if finishErr := a.ERP.Finish(report, job.ID, false, err.Error()); finishErr != nil {
			a.Log("Could not tell the ERP the Sync failed: %v", finishErr)
		}
	}
}

// RunJob reads Tally from the date the ERP asked for and sends each month to the ERP.
func (a *Agent) RunJob(ctx context.Context, job *erp.Job) error {
	address := job.Host + ":" + strconv.Itoa(job.Port)
	from := a.BooksFrom
	if job.ReadFrom != nil && *job.ReadFrom != "" {
		from = *job.ReadFrom
	}
	if from == "" {
		return errors.New("everything was asked for, but the first day of the books is not known: set books_from in agent.json and press Sync again")
	}
	to := a.Now().AddDate(0, 0, 31).Format("2006-01-02")
	periods, err := tally.Months(from, to)
	if err != nil {
		return err
	}
	a.Log("Sync %s: reading Tally at %s from %s", job.ID, address, from)
	masters, err := a.readMasters(ctx, address)
	if err != nil {
		return err
	}
	a.Log("Masters: %d groups, %d ledgers", len(masters.Groups), len(masters.Ledgers))
	read, added := 0, 0
	for _, period := range periods {
		xml, err := a.Tally.Do(ctx, address, tally.Collection("Vs", "Voucher", tally.VoucherFields, period[0], period[1]), "vouchers "+period[0])
		if err != nil {
			return err
		}
		if tally.CountVouchers(xml) == 0 {
			continue
		}
		chunk, err := a.ERP.SendVouchers(ctx, job.ID, xml, masters)
		if err != nil {
			return fmt.Errorf("sending %s to the ERP: %w", period[0][:7], err)
		}
		read += chunk.Vouchers
		added += chunk.Added
		a.Log("%s: %d vouchers read, %d new", period[0][:7], chunk.Vouchers, chunk.Added)
	}
	if err := a.ERP.Finish(ctx, job.ID, true, fmt.Sprintf("Read %d vouchers from Tally, %d were new.", read, added)); err != nil {
		return fmt.Errorf("telling the ERP the Sync is done: %w", err)
	}
	a.Log("Done: %d read, %d new", read, added)
	return nil
}

func (a *Agent) readMasters(ctx context.Context, address string) (tally.Masters, error) {
	groups, err := a.Tally.Do(ctx, address, tally.Collection("Gs", "Group", "Name,Parent", "", ""), "groups")
	if err != nil {
		return tally.Masters{}, err
	}
	ledgers, err := a.Tally.Do(ctx, address, tally.Collection("Ls", "Ledger", "Name,Parent", "", ""), "ledgers")
	if err != nil {
		return tally.Masters{}, err
	}
	return tally.Masters{Groups: tally.ParseMasters(groups, "GROUP"), Ledgers: tally.ParseMasters(ledgers, "LEDGER")}, nil
}

// Check reads one stretch of Tally and reports what it found without sending anything to the ERP. It returns the lines to print.
func (a *Agent) Check(ctx context.Context, address, from string) ([]string, error) {
	start, err := time.Parse("2006-01-02", from)
	if err != nil {
		return nil, fmt.Errorf("bad --from date %q (use yyyy-mm-dd)", from)
	}
	to := time.Date(start.Year(), start.Month()+1, 0, 0, 0, 0, 0, time.UTC)
	masters, err := a.readMasters(ctx, address)
	if err != nil {
		return nil, err
	}
	end := to.Format("2006-01-02")
	xml, err := a.Tally.Do(ctx, address, tally.Collection("Vs", "Voucher", tally.VoucherFields, from, end), "vouchers")
	if err != nil {
		return nil, err
	}
	s := tally.Summarize(xml)
	verdict := "Something is missing: send this output to the developer."
	if s.Vouchers > 0 && s.WithLedgers == s.Vouchers && s.WithIDs == s.Vouchers {
		verdict = "Looks right."
	}
	return []string{
		fmt.Sprintf("Masters: %d groups, %d ledgers", len(masters.Groups), len(masters.Ledgers)),
		fmt.Sprintf("%s to %s: %d vouchers; %d with ledger entries, %d with stock lines, %d with Tally ids", from, end, s.Vouchers, s.WithLedgers, s.WithStock, s.WithIDs),
		verdict,
	}, nil
}
