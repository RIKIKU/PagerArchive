// Package dontstore is a template's "Don't store pages" (R96, ADR 0072): an
// admin marks a template whose pages the operator must not keep. A page to a
// capcode any of its aliases covers is dropped at ingest (internal/ingest),
// and the pages already stored for those capcodes are deleted here, by a
// long job (R91): a run kept in the database, each batch of pages deleted in
// one transaction with the run's place, so a crash, restart or upgrade
// carries it on from its last batch, and an admin can pause, carry on, stop
// or start it again. Counts and codes only (P1-P3): never a page's text or a
// capcode.
package dontstore

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"

	"github.com/RIKIKU/PagerArchive/internal/longjob"
	"github.com/RIKIKU/PagerArchive/internal/store"
	"github.com/RIKIKU/PagerArchive/internal/store/db"
	"github.com/RIKIKU/PagerArchive/internal/telemetry"
)

// BatchSize is how many pages one batch deletes, in one short transaction:
// small enough that it never holds a lock long or keeps a page waiting.
const BatchSize = 500

// The refusals' codes.
const (
	CodeNotRunning = "dont_store_not_running"
	CodeNotPaused  = "dont_store_not_paused"
	CodeStopped    = "dont_store_stopped"
	// CodeConfirm: a change would delete stored pages, and needs the admin
	// to confirm it, having seen how many.
	CodeConfirm = "confirm_delete_pages"
)

// ConfirmError is a change that would delete stored pages (R96c): nothing
// was changed, and Pages is how many it would delete.
type ConfirmError struct {
	Pages int64
}

func (e *ConfirmError) Error() string {
	return fmt.Sprintf("this would delete %d stored pages; confirm it to go ahead", e.Pages)
}

// Covered is the capcodes and patterns of every alias on a "Don't store
// pages" template now, in q's transaction: Guard compares them with the
// ones after a change.
func Covered(ctx context.Context, q *db.Queries) (map[string]bool, error) {
	ps, err := q.DontStorePatterns(ctx)
	if err != nil {
		return nil, err
	}
	out := make(map[string]bool, len(ps))
	for _, p := range ps {
		out[p] = true
	}
	return out, nil
}

// Guard runs at the end of a change to templates or aliases, in its
// transaction (R96c, R96e): before is Covered from before the change. When
// the change covers capcodes no "Don't store pages" template covered, it
// waits for every page being stored to commit (so none decided on before
// the change is missed), and counts the stored pages to them. With none,
// that's all. With some and no confirm, it refuses with ConfirmError, and
// the caller's transaction rolls back. Confirmed, their waiting
// notifications and integrations' deliveries go at once, and the deletion
// starts (or starts again from the first page, keeping what it has done,
// if it was under way), in the same transaction. It returns how many pages
// it counted.
func Guard(ctx context.Context, q *db.Queries, before map[string]bool, confirm bool, by *int64) (int64, error) {
	after, err := q.DontStorePatterns(ctx)
	if err != nil {
		return 0, err
	}
	var added []string
	for _, p := range after {
		if !before[p] {
			added = append(added, p)
		}
	}
	if len(added) == 0 {
		return 0, nil
	}
	if err := q.LockDontStore(ctx); err != nil {
		return 0, err
	}
	n, err := q.CountMessagesMatching(ctx, added)
	if err != nil {
		return 0, err
	}
	if n == 0 {
		return 0, nil
	}
	if !confirm {
		return n, &ConfirmError{Pages: n}
	}
	if _, err := q.ForgetNotificationsMatching(ctx, added); err != nil {
		return n, err
	}
	if _, err := q.CancelDeliveriesMatching(ctx, added); err != nil {
		return n, err
	}
	return n, start(ctx, q, n, by)
}

// start puts the run at the first page in state running, with n more pages
// to delete: a new run, or one that had finished, counts from 0; one under
// way (running, paused or stopped) keeps what it has deleted. Its epoch goes
// up, so a batch finishing meanwhile doesn't write its place over the new
// start.
func start(ctx context.Context, q *db.Queries, n int64, by *int64) error {
	r, err := q.LockDontStoreRun(ctx)
	if errors.Is(err, pgx.ErrNoRows) {
		return q.CreateDontStoreRun(ctx, db.CreateDontStoreRunParams{Total: n, StartedBy: by})
	} else if err != nil {
		return err
	}
	keep := longjob.StateOf(r.State) != longjob.Idle
	total := n
	if keep {
		total = r.Done + max(r.Total-r.Done, 0) + n
	}
	return q.RestartDontStoreRun(ctx, db.RestartDontStoreRunParams{Total: total, KeepDone: keep, StartedBy: by, ID: r.ID})
}

// Worker deletes the stored pages a "Don't store pages" template covers, in
// the background: after a change an admin confirmed (Wake), a resume or a
// start again, and after a restart.
type Worker struct {
	Store *store.Store
	Log   *slog.Logger
	// Poll is how often it looks at its run without being woken.
	Poll time.Duration
	// Tracer traces each walk that has work; nil traces nothing.
	Tracer trace.Tracer
	// Progress is how far the run has got, and its state, for /metrics and
	// the admin's status.
	Progress longjob.Progress
	// ProgressEvery is how often a run logs its progress: 30 s if 0.
	ProgressEvery time.Duration
	// AfterBatch, for tests, runs after each batch is committed.
	AfterBatch func(done int64)

	mu       sync.Mutex // one walk at a time
	wakeOnce sync.Once
	wake     chan struct{}
}

func (w *Worker) wakeCh() chan struct{} {
	w.wakeOnce.Do(func() { w.wake = make(chan struct{}, 1) })
	return w.wake
}

// Wake tells the worker its run may have changed. A nil Worker does nothing.
func (w *Worker) Wake() {
	if w == nil {
		return
	}
	select {
	case w.wakeCh() <- struct{}{}:
	default:
	}
}

// Status is the deletion as an admin sees it: its state, how many pages
// the run (or, while idle, the last one) has to delete and has deleted, its
// rate and time left while it runs, and the times. Counts only (P1-P3).
type Status struct {
	State   longjob.State `json:"state"`
	Total   int64         `json:"total"`
	Done    int64         `json:"done"`
	Percent int64         `json:"percent"`
	// PerMinute and ETASeconds are while it runs. ETASeconds is null until
	// some are done.
	PerMinute  int64      `json:"per_minute"`
	ETASeconds *int64     `json:"eta_seconds"`
	StartedAt  *time.Time `json:"started_at"`
	ChangedAt  *time.Time `json:"changed_at"`
	FinishedAt *time.Time `json:"finished_at"`
}

// GetStatus is the status now: the run in the database, with this worker's
// own count of the batch in hand while it runs.
func (w *Worker) GetStatus(ctx context.Context) (Status, error) {
	out := Status{State: longjob.Idle, Percent: 100}
	r, err := w.Store.GetDontStoreRun(ctx)
	if errors.Is(err, pgx.ErrNoRows) {
		return out, nil
	} else if err != nil {
		return out, err
	}
	out.State, out.Total, out.Done = longjob.StateOf(r.State), r.Total, r.Done
	out.StartedAt, out.ChangedAt, out.FinishedAt = &r.StartedAt, &r.ChangedAt, r.FinishedAt
	if s := w.Progress.Snapshot(); s.Run == r.ID && out.State == longjob.Running && s.Running {
		out.Done = max(out.Done, s.Done)
		perMin, eta := s.Rate(time.Now())
		out.PerMinute = int64(perMin)
		if eta >= 0 {
			out.ETASeconds = &eta
		}
	}
	out.Percent = longjob.Snapshot{Total: out.Total, Done: out.Done}.Percent()
	return out, nil
}

// Pause pauses the running deletion: it stops after the batch in hand, and
// carries on from there when resumed, even after a restart. Pages to the
// covered capcodes are still dropped as they arrive.
func (w *Worker) Pause(ctx context.Context) (Status, error) {
	return w.change(ctx, func(q *db.Queries, r *db.DontStoreRun) (longjob.State, error) {
		if r == nil || longjob.StateOf(r.State) != longjob.Running {
			return "", &longjob.Refusal{Code: CodeNotRunning, Message: "No deletion is running, so there's nothing to pause."}
		}
		return longjob.Paused, q.SetDontStoreRunState(ctx, db.SetDontStoreRunStateParams{State: string(longjob.Paused), ID: r.ID})
	})
}

// Resume carries on a paused deletion from where it got to.
func (w *Worker) Resume(ctx context.Context) (Status, error) {
	return w.change(ctx, func(q *db.Queries, r *db.DontStoreRun) (longjob.State, error) {
		if r != nil {
			switch longjob.StateOf(r.State) {
			case longjob.Paused:
				return longjob.Running, q.SetDontStoreRunState(ctx, db.SetDontStoreRunStateParams{State: string(longjob.Running), ID: r.ID})
			case longjob.Stopped:
				return "", &longjob.Refusal{Code: CodeStopped, Message: "The deletion was stopped, so it can't carry on: Start again runs it from the first page."}
			}
		}
		return "", &longjob.Refusal{Code: CodeNotPaused, Message: "The deletion isn't paused."}
	})
}

// Stop cancels the running or paused deletion. The pages it deleted stay
// deleted; the rest stay stored until Start again, or the next confirmed
// change, runs it from the first page.
func (w *Worker) Stop(ctx context.Context) (Status, error) {
	return w.change(ctx, func(q *db.Queries, r *db.DontStoreRun) (longjob.State, error) {
		if r != nil {
			switch longjob.StateOf(r.State) {
			case longjob.Running, longjob.Paused:
				return longjob.Stopped, q.SetDontStoreRunState(ctx, db.SetDontStoreRunStateParams{State: string(longjob.Stopped), ID: r.ID})
			case longjob.Stopped:
				return "", &longjob.Refusal{Code: CodeNotRunning, Message: "The deletion is already stopped."}
			}
		}
		return "", &longjob.Refusal{Code: CodeNotRunning, Message: "No deletion is running or paused, so there's nothing to stop."}
	})
}

// StartAgain runs the deletion from the first page, whatever its state:
// every stored page a "Don't store pages" template covers now is deleted.
// It's counted from 0 again.
func (w *Worker) StartAgain(ctx context.Context, by *int64) (Status, error) {
	return w.change(ctx, func(q *db.Queries, r *db.DontStoreRun) (longjob.State, error) {
		ps, err := q.DontStorePatterns(ctx)
		if err != nil {
			return "", err
		}
		var n int64
		if len(ps) > 0 {
			if n, err = q.CountMessagesMatching(ctx, ps); err != nil {
				return "", err
			}
		}
		if r == nil {
			return longjob.Running, q.CreateDontStoreRun(ctx, db.CreateDontStoreRunParams{Total: n, StartedBy: by})
		}
		return longjob.Running, q.RestartDontStoreRun(ctx, db.RestartDontStoreRunParams{Total: n, KeepDone: false, StartedBy: by, ID: r.ID})
	})
}

// change is an admin's change of state, in one transaction with the run
// locked, so it waits for a batch ending at that moment.
func (w *Worker) change(ctx context.Context, fn func(*db.Queries, *db.DontStoreRun) (longjob.State, error)) (Status, error) {
	var to longjob.State
	err := w.Store.InTx(ctx, func(q *db.Queries) error {
		var rp *db.DontStoreRun
		r, err := q.LockDontStoreRun(ctx)
		if err == nil {
			rp = &r
		} else if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		to, err = fn(q, rp)
		return err
	})
	if err != nil {
		return Status{}, err
	}
	w.Progress.Interrupt(to)
	w.Wake()
	return w.GetStatus(ctx)
}

// Run carries on a running deletion in the background until ctx ends. It
// wakes when told (Wake) and polls.
func (w *Worker) Run(ctx context.Context) {
	poll := w.Poll
	if poll <= 0 {
		poll = time.Minute
	}
	for ctx.Err() == nil {
		if _, err := w.RunOnce(ctx); err != nil && ctx.Err() == nil {
			w.Log.Error("dont store deletion", "error", store.SafeError(err))
		}
		select {
		case <-ctx.Done():
		case <-w.wakeCh():
		case <-time.After(poll):
		}
	}
}

// RunOnce does the running run, from its last batch, until it finishes or
// an admin pauses or stops it. It returns whether this call finished it.
func (w *Worker) RunOnce(ctx context.Context) (finished bool, err error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	for {
		r, err := w.Store.GetDontStoreRun(ctx)
		if errors.Is(err, pgx.ErrNoRows) {
			return false, nil
		} else if err != nil {
			return false, err
		}
		st := longjob.StateOf(r.State)
		if st != longjob.Running {
			if st != longjob.Idle || w.Progress.Snapshot().Run == 0 {
				w.Progress.Hold(st, r.ID, r.Total, r.Done, r.StartedAt)
			}
			return false, nil
		}
		done, again, err := w.walk(ctx, r)
		if err != nil || !again {
			return done, err
		}
	}
}

// walk does run r from where it got to, a batch at a time, and finishes it
// once no page after its place is covered. again is true when it stopped
// because the run changed (paused, stopped or started again).
func (w *Worker) walk(ctx context.Context, r db.DontStoreRun) (finished, again bool, err error) {
	ctx, span := telemetry.Or(w.Tracer).Start(ctx, "dont_store")
	defer span.End()
	var n int64
	defer func() { span.SetAttributes(attribute.Int64("pagerarchive.dont_store.pages", n)) }()
	w.Progress.Begin(r.ID, r.Total, r.Done, r.StartedAt, time.Now())
	if r.Done == 0 && r.AfterID == 0 {
		w.Log.InfoContext(ctx, "dont store deletion started", "total", r.Total)
	} else {
		w.Log.InfoContext(ctx, "dont store deletion carried on", "state", string(longjob.Running), "done", r.Done, "total", r.Total)
	}
	stopLog := longjob.LogProgress(ctx, w.ProgressEvery, &w.Progress, func(ctx context.Context, args ...any) {
		w.Log.InfoContext(ctx, "dont store deletion progress", args...)
	})
	defer stopLog()
	// Large events that lost pages follow the pages they still hold, and
	// one left with none goes, as after retention (R87e), whenever the walk
	// ends; the nightly run's retention does the same.
	defer func() {
		if n > 0 && err == nil {
			err = w.tidy(ctx)
		}
	}()
	after := r.AfterID
	for {
		if w.Progress.Interrupted() {
			return false, true, nil
		}
		b, err := w.batch(ctx, r, after)
		n += b.deleted
		if err != nil {
			return false, false, err
		}
		if w.AfterBatch != nil {
			w.AfterBatch(n)
		}
		if b.changed || b.cut {
			return false, true, nil
		}
		after = b.last
		if b.end {
			break
		}
	}
	stopLog()
	changed := false
	var cur db.DontStoreRun
	err = w.Store.InTx(ctx, func(q *db.Queries) error {
		c, err := q.LockDontStoreRun(ctx)
		if err != nil {
			return err
		}
		cur = c
		if c.ID != r.ID || c.Epoch != r.Epoch || longjob.StateOf(c.State) != longjob.Running {
			changed = true
			return nil
		}
		// The pages in the probably-noise quarantine (R35i) to the covered
		// capcodes go too.
		if _, err := q.DeleteNotStoredDiscarded(ctx); err != nil {
			return err
		}
		return q.FinishDontStoreRun(ctx, r.ID)
	})
	if err != nil || changed {
		return false, changed, err
	}
	perMin, _ := w.Progress.Snapshot().Rate(time.Now())
	// Every covered page is gone: the run's total is what it deleted.
	w.Progress.Finish()
	w.Progress.Hold(longjob.Idle, r.ID, cur.Done, cur.Done, r.StartedAt)
	w.Log.InfoContext(ctx, "dont store deletion finished", "count", cur.Done, "deleted", cur.Done,
		"seconds", int64(time.Since(r.StartedAt).Seconds()), "per_minute", int64(perMin))
	return true, false, nil
}

// batchResult is how a batch went: the pages it deleted and the walk's new
// place; changed when the run was started again meanwhile (the pages are
// deleted, its place isn't written), cut when it was paused or stopped
// meanwhile, end when no covered page was left after its place.
type batchResult struct {
	deleted, last     int64
	changed, cut, end bool
}

// batch deletes the next covered pages after after, and writes the run's
// place and count, in one transaction: what the run says it has deleted, it
// has.
func (w *Worker) batch(ctx context.Context, r db.DontStoreRun, after int64) (batchResult, error) {
	var b batchResult
	err := w.Store.InTx(ctx, func(q *db.Queries) error {
		b = batchResult{last: after}
		res, err := q.DeleteNotStoredBatch(ctx, db.DeleteNotStoredBatchParams{AfterID: after, Batch: BatchSize})
		if err != nil {
			return err
		}
		b.deleted, b.last, b.end = res.Deleted, res.Last, res.Picked < BatchSize
		cur, err := q.LockDontStoreRun(ctx)
		if errors.Is(err, pgx.ErrNoRows) {
			b.changed = true
			return nil
		} else if err != nil {
			return err
		}
		if cur.ID != r.ID || cur.Epoch != r.Epoch {
			b.changed = true
			return nil
		}
		if err := q.AdvanceDontStoreRun(ctx, db.AdvanceDontStoreRunParams{AfterID: b.last, Deleted: b.deleted, ID: r.ID}); err != nil {
			return err
		}
		if longjob.StateOf(cur.State) != longjob.Running {
			b.cut = true
		}
		return nil
	})
	if err != nil {
		return batchResult{}, err
	}
	for range b.deleted {
		w.Progress.Add()
	}
	return b, nil
}

// tidy is what retention does after deleting pages (R87e): an event goes
// with its last page, and each event's start and end follow the pages it
// still holds.
func (w *Worker) tidy(ctx context.Context) error {
	if _, err := w.Store.DeleteEmptyLargeEvents(ctx); err != nil {
		return err
	}
	_, err := w.Store.RefreshLargeEventSpans(ctx)
	return err
}
