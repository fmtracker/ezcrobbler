// Package migrate copies plays from Last.fm to FmTracker.
package migrate

import (
	"context"
	"errors"
	"fmt"
	"net"
	"sync"
	"time"

	fmtracker "github.com/fmtracker/libgo"

	"github.com/fmtracker/ezcrobbler/internal/config"
	"github.com/fmtracker/ezcrobbler/internal/lastfm"
)

// MaxBatch is the most plays FmTracker takes in one request.
const MaxBatch = 1000

const maxAttempts = 10

// retryBase is the first wait after a failed request; it doubles up to a minute.
var retryBase = time.Second

// Options configure a [Runner].
type Options struct {
	Lastfm      *lastfm.Client
	LastfmUser  string
	FmTracker   *fmtracker.Client
	ClientName  string // stored with each play as the player's name; may be empty
	BatchSize   int    // plays per FmTracker request, 1 to MaxBatch
	Concurrency int    // Last.fm pages fetched at once
	DryRun      bool   // fetch but do not submit

	State *config.State // nil keeps no progress
	Key   string        // the import's key in State
}

// Plan is the window an import covers and the Last.fm pages left in it.
type Plan struct {
	Range      lastfm.Range
	TotalPages int
	Total      int // plays in the window
	StartPage  int // first page to fetch; pages above it were imported before
}

// Remaining is the plays not imported yet. Only the oldest page (the last) can be short, so the
// pages left are all full ones, unless the oldest is among them.
func (p Plan) Remaining() int { return min(p.Total, p.StartPage*lastfm.PageSize) }

// Done is the plays an earlier, interrupted run imported.
func (p Plan) Done() int { return p.Total - p.Remaining() }

// Resumed reports whether the plan picks up an interrupted import.
func (p Plan) Resumed() bool { return p.StartPage < p.TotalPages }

// NewPlan counts the plays in r. resumeFrom is the page an interrupted import stopped at, or 0.
func NewPlan(ctx context.Context, c *lastfm.Client, user string, r lastfm.Range, resumeFrom int) (Plan, error) {
	if r.To.IsZero() {
		r.To = time.Now().Truncate(time.Second)
	}
	var page *lastfm.Page
	err := retry(ctx, nil, "count Last.fm plays", lastfm.Retryable, func() error {
		var err error
		page, err = c.RecentTracks(ctx, user, 1, r)
		return err
	})
	if err != nil {
		return Plan{}, err
	}
	plan := Plan{Range: r, TotalPages: page.TotalPages, Total: page.Total, StartPage: page.TotalPages}
	if resumeFrom > 0 && resumeFrom < plan.TotalPages {
		plan.StartPage = resumeFrom
	}
	return plan, nil
}

// Outcome of one play, FmTracker's result names plus our own.
const (
	OutcomeAccepted  = string(fmtracker.SubmissionAccepted)
	OutcomeDuplicate = string(fmtracker.SubmissionDuplicate)
	OutcomeDryRun    = "dry_run"
)

// Stats are the totals so far.
type Stats struct {
	Fetched    int // plays read from Last.fm
	Submitted  int // plays FmTracker answered for (or would have, in a dry run)
	Accepted   int
	Duplicates int
	Ignored    int
	Reasons    map[string]int // why plays were ignored
	PagesDone  int            // pages fully submitted, this run
	Requests   int            // FmTracker requests
}

// Event tells a [Reporter] what happened.
type Event interface{ event() }

// PageFetched is a Last.fm page read.
type PageFetched struct {
	Page   int
	Tracks int
}

// BatchDone is a batch FmTracker answered.
type BatchDone struct {
	Stats  Stats
	Recent []Play // the batch's last plays, oldest first
	Page   int    // the last Last.fm page fully submitted
}

// Play is a submitted play and its outcome.
type Play struct {
	lastfm.Track
	Outcome string
}

// Retrying is a failed request that will be made again after Wait.
type Retrying struct {
	What    string
	Attempt int
	Wait    time.Duration
	Err     error
}

// Phase is what the runner is waiting for.
type Phase struct{ Name string }

const (
	PhaseFetching   = "fetching"
	PhaseSubmitting = "submitting"
)

func (PageFetched) event() {}
func (BatchDone) event()   {}
func (Retrying) event()    {}
func (Phase) event()       {}

// Reporter receives events. It must not block for long.
type Reporter func(Event)

// Runner imports the plays of one [Plan].
type Runner struct {
	opt    Options
	plan   Plan
	report Reporter
	gate   gate
	stats  Stats
}

func NewRunner(opt Options, plan Plan, report Reporter) *Runner {
	opt.BatchSize = min(max(opt.BatchSize, 1), MaxBatch)
	opt.Concurrency = min(max(opt.Concurrency, 1), 8)
	if report == nil {
		report = func(Event) {}
	}
	r := &Runner{opt: opt, plan: plan, report: report}
	r.stats.Reasons = map[string]int{}
	r.gate.open = make(chan struct{})
	close(r.gate.open)
	return r
}

// Pause holds the import after the requests already under way; Resume lets it go on. Neither
// reports an event, so both are safe to call from the reporter's own goroutine (a UI loop).
func (r *Runner) Pause()  { r.gate.set(true) }
func (r *Runner) Resume() { r.gate.set(false) }
func (r *Runner) Paused() bool {
	return r.gate.closed()
}

type fetched struct {
	page   int
	tracks []lastfm.Track
	err    error
}

// Run imports the plan's pages from oldest to newest and returns the totals. Progress is saved after
// every batch, so a canceled run can be resumed with the same plan window.
func (r *Runner) Run(ctx context.Context) (Stats, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	if r.plan.TotalPages == 0 {
		return r.stats, r.saveProgress(0)
	}
	// Saved first, so that a run stopped during its first batch still resumes in the same window.
	if err := r.saveProgress(r.plan.StartPage); err != nil {
		return r.stats, err
	}

	// Pages are fetched concurrently but handed over in order: each fetch gets a slot in the queue,
	// and the queue's capacity bounds how many run at once.
	queue := make(chan chan fetched, r.opt.Concurrency)
	go func() {
		defer close(queue)
		for page := r.plan.StartPage; page >= 1; page-- {
			if r.gate.wait(ctx) != nil {
				return
			}
			slot := make(chan fetched, 1)
			select {
			case queue <- slot:
			case <-ctx.Done():
				return
			}
			go func() {
				tracks, err := r.fetch(ctx, page)
				slot <- fetched{page, tracks, err}
			}()
		}
	}()

	var buf []fmtracker.Submission
	var bufTracks []lastfm.Track
	bufPage := 0
	flush := func() error {
		if len(buf) == 0 {
			return nil
		}
		if err := r.submit(ctx, buf, bufTracks, bufPage); err != nil {
			return err
		}
		buf, bufTracks = buf[:0], bufTracks[:0]
		return nil
	}

	r.report(Phase{PhaseFetching})
	for slot := range queue {
		if err := ctx.Err(); err != nil {
			return r.stats, err
		}
		var res fetched
		select {
		case res = <-slot:
		case <-ctx.Done():
			return r.stats, ctx.Err()
		}
		if res.err != nil {
			return r.stats, fmt.Errorf("Last.fm page %d: %w", res.page, res.err)
		}
		r.stats.Fetched += len(res.tracks)
		r.report(PageFetched{Page: res.page, Tracks: len(res.tracks)})

		// Newest first on Last.fm; oldest first here, like the history it is.
		for i := len(res.tracks) - 1; i >= 0; i-- {
			t := res.tracks[i]
			bufTracks = append(bufTracks, t)
			buf = append(buf, fmtracker.Submission{
				Artist:        t.Artist,
				Title:         t.Title,
				Album:         t.Album,
				RecordingMBID: t.MBID,
				ListenedAt:    fmtracker.Timestamp{Time: t.ListenedAt},
				Client:        r.opt.ClientName,
			})
		}
		bufPage = res.page
		// Flush on page boundaries, so the saved progress is always a whole page.
		if len(buf) >= r.opt.BatchSize || len(buf)+lastfm.PageSize > r.opt.BatchSize {
			if err := flush(); err != nil {
				return r.stats, err
			}
		}
	}
	if err := ctx.Err(); err != nil {
		return r.stats, err
	}
	if err := flush(); err != nil {
		return r.stats, err
	}
	return r.stats, r.saveProgress(0)
}

func (r *Runner) fetch(ctx context.Context, page int) ([]lastfm.Track, error) {
	var out []lastfm.Track
	err := retry(ctx, r.report, fmt.Sprintf("Last.fm page %d", page), lastfm.Retryable, func() error {
		p, err := r.opt.Lastfm.RecentTracks(ctx, r.opt.LastfmUser, page, r.plan.Range)
		if err == nil {
			out = p.Tracks
		}
		return err
	})
	return out, err
}

// submit sends buf in batches and records the page as done when all of it is in.
func (r *Runner) submit(ctx context.Context, buf []fmtracker.Submission, tracks []lastfm.Track, page int) error {
	for start := 0; start < len(buf); start += r.opt.BatchSize {
		if err := r.gate.wait(ctx); err != nil {
			return err
		}
		end := min(start+r.opt.BatchSize, len(buf))
		batch := buf[start:end]
		results := make([]string, len(batch))

		if r.opt.DryRun {
			for i := range results {
				results[i] = OutcomeDryRun
			}
		} else {
			r.report(Phase{PhaseSubmitting})
			var res *fmtracker.BatchResult
			err := retry(ctx, r.report, "FmTracker submission", fmTrackerRetryable, func() error {
				var err error
				res, err = r.opt.FmTracker.SubmitScrobbles(ctx, batch...)
				return err
			})
			if err != nil {
				return fmt.Errorf("FmTracker: %w", err)
			}
			r.stats.Requests++
			r.stats.Accepted += res.Accepted
			r.stats.Duplicates += res.Duplicates
			r.stats.Ignored += res.Ignored
			for i, outcome := range res.Results {
				if i < len(results) {
					results[i] = string(outcome)
				}
				if outcome != fmtracker.SubmissionAccepted && outcome != fmtracker.SubmissionDuplicate {
					r.stats.Reasons[string(outcome)]++
				}
			}
		}
		r.stats.Submitted += len(batch)

		last := end == len(buf)
		if last {
			r.stats.PagesDone = r.plan.StartPage - page + 1
			if err := r.saveProgress(page - 1); err != nil {
				return err
			}
		}
		recent := make([]Play, 0, 8)
		for i := max(start, end-8); i < end; i++ {
			recent = append(recent, Play{Track: tracks[i], Outcome: results[i-start]})
		}
		stats := r.stats
		stats.Reasons = make(map[string]int, len(r.stats.Reasons))
		for k, v := range r.stats.Reasons {
			stats.Reasons[k] = v
		}
		r.report(BatchDone{Stats: stats, Recent: recent, Page: page})
		r.report(Phase{PhaseFetching})
	}
	return nil
}

// saveProgress records that next is the page to fetch next, 0 when the window is done.
func (r *Runner) saveProgress(next int) error {
	if r.opt.State == nil || r.opt.DryRun {
		return nil
	}
	p := config.Progress{
		From:       unix(r.plan.Range.From),
		To:         unix(r.plan.Range.To),
		TotalPages: r.plan.TotalPages,
		NextPage:   next,
		UpdatedAt:  time.Now().Unix(),
	}
	if prev := r.opt.State.Get(r.opt.Key); prev != nil {
		p.SyncedUntil = prev.SyncedUntil
	}
	if next == 0 {
		p.SyncedUntil = p.To
	}
	if err := r.opt.State.Put(r.opt.Key, p); err != nil {
		return fmt.Errorf("save progress: %w", err)
	}
	return nil
}

func unix(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.Unix()
}

func fmTrackerRetryable(err error) bool {
	if errors.Is(err, fmtracker.ErrRateLimited) || errors.Is(err, fmtracker.ErrInternal) {
		return true
	}
	var apiErr *fmtracker.Error
	if errors.As(err, &apiErr) {
		return apiErr.StatusCode >= 500 || apiErr.StatusCode == 429
	}
	var netErr net.Error
	return errors.As(err, &netErr)
}

// retry calls fn until it succeeds, fails for good, or maxAttempts are used, waiting longer each
// time, or as long as FmTracker asks.
func retry(ctx context.Context, report Reporter, what string, retryable func(error) bool, fn func() error) error {
	wait := retryBase
	for attempt := 1; ; attempt++ {
		err := fn()
		if err == nil || ctx.Err() != nil || !retryable(err) || attempt == maxAttempts {
			return err
		}
		d := wait
		var apiErr *fmtracker.Error
		if errors.As(err, &apiErr) && apiErr.RetryAfter > 0 {
			d = apiErr.RetryAfter
		}
		if report != nil {
			report(Retrying{What: what, Attempt: attempt, Wait: d, Err: err})
		}
		t := time.NewTimer(d)
		select {
		case <-t.C:
		case <-ctx.Done():
			t.Stop()
			return ctx.Err()
		}
		wait = min(wait*2, time.Minute)
	}
}

// gate is open unless paused; waiting on it blocks while paused.
type gate struct {
	mu   sync.Mutex
	open chan struct{} // closed while open
}

func (g *gate) set(paused bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	isPaused := g.isClosed()
	switch {
	case paused && !isPaused:
		g.open = make(chan struct{})
	case !paused && isPaused:
		close(g.open)
	}
}

func (g *gate) isClosed() bool {
	select {
	case <-g.open:
		return false
	default:
		return true
	}
}

func (g *gate) closed() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.isClosed()
}

func (g *gate) wait(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	g.mu.Lock()
	ch := g.open
	g.mu.Unlock()
	select {
	case <-ch:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
