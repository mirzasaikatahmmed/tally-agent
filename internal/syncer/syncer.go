// Package syncer runs the agent's work: wait for Sync requests, read Tally month by month and hand the vouchers to the ERP.
package syncer

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"sync"
	"time"

	"github.com/mirzasaikatahmmed/tally-agent/internal/config"
	"github.com/mirzasaikatahmmed/tally-agent/internal/erp"
	"github.com/mirzasaikatahmmed/tally-agent/internal/status"
	"github.com/mirzasaikatahmmed/tally-agent/internal/tally"
)

// ERP is the part of the ERP client the agent uses.
type ERP interface {
	NextJob(ctx context.Context) (*erp.Job, error)
	SendVouchers(ctx context.Context, runID, xml string, masters tally.Masters) (erp.Chunk, error)
	Finish(ctx context.Context, runID string, ok bool, message string) error
}

// rejectedWait is how long the agent waits between asks while the ERP refuses its secret.
const rejectedWait = 30 * time.Second

// Agent reads Tally for the ERP.
type Agent struct {
	// Config returns the current settings. It is read every round, so changes made in the app apply at once.
	Config func() config.Config
	NewERP func(config.Config) ERP
	Tally  *tally.Client
	Status *status.Tracker
	Log    func(format string, args ...any)
	Now    func() time.Time
	// Idle runs between polls when there is no work. A non-nil error stops the loop (used for self-update).
	Idle func(ctx context.Context) error

	erpKey    string
	erpClient ERP

	stopMu  sync.Mutex
	stopJob context.CancelFunc
}

// Stop ends the Sync in progress, if there is one: the request to Tally is dropped and the ERP is told the run was stopped.
func (a *Agent) Stop() bool {
	a.stopMu.Lock()
	defer a.stopMu.Unlock()
	if a.stopJob == nil {
		return false
	}
	a.stopJob()
	return true
}

func (a *Agent) setStop(cancel context.CancelFunc) {
	a.stopMu.Lock()
	a.stopJob = cancel
	a.stopMu.Unlock()
}

func (a *Agent) erp(cfg config.Config) ERP {
	if key := cfg.ERPURL + "\n" + cfg.AgentToken; a.erpClient == nil || key != a.erpKey {
		a.erpKey, a.erpClient = key, a.NewERP(cfg)
	}
	return a.erpClient
}

// Loop waits for Sync requests until ctx ends or Idle asks to stop. Problems with the ERP are shown in the app and retried.
func (a *Agent) Loop(ctx context.Context) error {
	var lastProblem string
	for ctx.Err() == nil {
		cfg := a.Config()
		a.Status.SetConfigured(cfg.Configured())
		wait := cfg.Poll()
		if cfg.Configured() {
			job, err := a.erp(cfg).NextJob(ctx)
			switch {
			case err == nil:
				a.Status.ERPOK()
				lastProblem = ""
				if job != nil {
					a.runAndReport(ctx, cfg, job)
					continue
				}
			case ctx.Err() != nil:
				return nil
			default:
				a.Status.ERPError(err)
				if problem := err.Error(); problem != lastProblem {
					a.Log("Cannot work with the ERP: %v", err)
					lastProblem = problem
				}
				if errors.Is(err, erp.ErrUnauthorized) {
					wait = rejectedWait
				}
			}
		}
		if a.Idle != nil {
			if err := a.Idle(ctx); err != nil {
				return err
			}
		}
		select {
		case <-ctx.Done():
		case <-time.After(wait):
		}
	}
	return nil
}

func (a *Agent) runAndReport(ctx context.Context, cfg config.Config, job *erp.Job) {
	jobCtx, cancel := context.WithCancel(ctx)
	a.setStop(cancel)
	defer func() {
		a.setStop(nil)
		cancel()
	}()
	err := a.RunJob(jobCtx, cfg, job)
	if err == nil {
		return
	}
	if jobCtx.Err() != nil && ctx.Err() == nil {
		err = errors.New("Stopped by the user in the Tally Agent window.")
	}
	a.Log("Sync failed: %v", err)
	a.Status.SyncEnd(false, err.Error())
	// The run may be abandoned by a shutdown, so the report gets its own short deadline.
	report, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()
	if finishErr := a.erp(cfg).Finish(report, job.ID, false, err.Error()); finishErr != nil {
		a.Log("Could not tell the ERP the Sync failed: %v", finishErr)
	}
}

// RunJob reads Tally from the date the ERP asked for and sends each month to the ERP.
func (a *Agent) RunJob(ctx context.Context, cfg config.Config, job *erp.Job) error {
	address := job.Host + ":" + strconv.Itoa(job.Port)
	from := cfg.BooksFrom
	if job.ReadFrom != nil && *job.ReadFrom != "" {
		from = *job.ReadFrom
	}
	a.Status.SyncStart(job.ID, address)
	if from == "" {
		return errors.New("everything was asked for, but the first day of the books is not known: set it under Settings in the Tally Agent app and press Sync again")
	}
	periods, err := tally.Months(from, a.Now().AddDate(0, 0, 31).Format("2006-01-02"))
	if err != nil {
		return err
	}
	a.Tally.Pause = cfg.Pause()
	a.Log("Sync %s: reading Tally at %s from %s", job.ID, address, from)
	masters, err := ReadMasters(ctx, a.Tally, address)
	if err != nil {
		return err
	}
	a.Log("Masters: %d groups, %d ledgers", len(masters.Groups), len(masters.Ledgers))
	a.Status.SyncTotal(len(periods))
	client := a.erp(cfg)
	read, added := 0, 0
	for _, period := range periods {
		a.Status.SyncPhase("Reading " + period[0][:7])
		xml, err := a.Tally.Do(ctx, address, tally.Collection("Vs", "Voucher", tally.VoucherFields, period[0], period[1]), "vouchers "+period[0])
		if err != nil {
			return err
		}
		if tally.CountVouchers(xml) == 0 {
			a.Status.SyncProgress(0, 0)
			continue
		}
		a.Status.SyncPhase("Sending " + period[0][:7] + " to the ERP")
		chunk, err := client.SendVouchers(ctx, job.ID, xml, masters)
		if err != nil {
			return fmt.Errorf("sending %s to the ERP: %w", period[0][:7], err)
		}
		read += chunk.Vouchers
		added += chunk.Added
		a.Status.SyncProgress(chunk.Vouchers, chunk.Added)
		a.Log("%s: %d vouchers read, %d new", period[0][:7], chunk.Vouchers, chunk.Added)
	}
	message := fmt.Sprintf("Read %d vouchers from Tally, %d were new.", read, added)
	if err := client.Finish(ctx, job.ID, true, message); err != nil {
		return fmt.Errorf("telling the ERP the Sync is done: %w", err)
	}
	a.Status.SyncEnd(true, message)
	a.Log("Done: %d read, %d new", read, added)
	return nil
}

// ReadMasters reads the groups and ledgers of the company in Tally.
func ReadMasters(ctx context.Context, client *tally.Client, address string) (tally.Masters, error) {
	groups, err := client.Do(ctx, address, tally.Collection("Gs", "Group", "Name,Parent", "", ""), "groups")
	if err != nil {
		return tally.Masters{}, err
	}
	ledgers, err := client.Do(ctx, address, tally.Collection("Ls", "Ledger", "Name,Parent", "", ""), "ledgers")
	if err != nil {
		return tally.Masters{}, err
	}
	return tally.Masters{Groups: tally.ParseMasters(groups, "GROUP"), Ledgers: tally.ParseMasters(ledgers, "LEDGER")}, nil
}

// Check reads the masters and one month of vouchers (the month of from) and reports what it found. It sends nothing to the ERP.
func Check(ctx context.Context, client *tally.Client, address, from string) ([]string, error) {
	start, err := time.Parse("2006-01-02", from)
	if err != nil {
		return nil, fmt.Errorf("bad date %q (use yyyy-mm-dd)", from)
	}
	masters, err := ReadMasters(ctx, client, address)
	if err != nil {
		return nil, err
	}
	end := time.Date(start.Year(), start.Month()+1, 0, 0, 0, 0, 0, time.UTC).Format("2006-01-02")
	began := time.Now()
	xml, err := client.Do(ctx, address, tally.Collection("Vs", "Voucher", tally.VoucherFields, from, end), "vouchers")
	if err != nil {
		return nil, err
	}
	took := time.Since(began).Round(time.Second)
	s := tally.Summarize(xml)
	verdict := "Something is missing: send this output to the developer."
	if s.Vouchers > 0 && s.WithLedgers == s.Vouchers && s.WithIDs == s.Vouchers {
		verdict = "Looks right."
	}
	return []string{
		fmt.Sprintf("Masters: %d groups, %d ledgers", len(masters.Groups), len(masters.Ledgers)),
		fmt.Sprintf("%s to %s: %d vouchers; %d with ledger entries, %d with stock lines, %d with Tally ids", from, end, s.Vouchers, s.WithLedgers, s.WithStock, s.WithIDs),
		fmt.Sprintf("Tally took %s and sent %.1f MB for that month.", took, float64(len(xml))/(1<<20)),
		verdict,
	}, nil
}
