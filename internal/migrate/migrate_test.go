package migrate

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"sync"
	"testing"
	"time"

	fmtracker "github.com/fmtracker/libgo"

	"github.com/fmtracker/ezcrobbler/internal/config"
	"github.com/fmtracker/ezcrobbler/internal/lastfm"
)

const base = 1_500_000_000

// fakeLastfm serves n plays, one a minute from base, newest first like Last.fm.
type fakeLastfm struct {
	n        int
	mu       sync.Mutex
	failOnce map[int]bool // pages that answer with error 29 once
}

func (f *fakeLastfm) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	page, _ := strconv.Atoi(q.Get("page"))
	to, _ := strconv.ParseInt(q.Get("to"), 10, 64)
	f.mu.Lock()
	fail := f.failOnce[page]
	delete(f.failOnce, page)
	f.mu.Unlock()
	if fail {
		w.Write([]byte(`{"error":29,"message":"Rate Limit Exceeded"}`))
		return
	}
	// Plays in the window, newest first.
	var uts []int64
	for i := f.n - 1; i >= 0; i-- {
		at := int64(base + i*60)
		if to == 0 || at < to {
			uts = append(uts, at)
		}
	}
	type track struct {
		Artist map[string]string `json:"artist"`
		Name   string            `json:"name"`
		Album  map[string]string `json:"album"`
		Date   map[string]string `json:"date"`
	}
	var tracks []track
	for i := (page - 1) * 200; i < min(page*200, len(uts)); i++ {
		tracks = append(tracks, track{
			Artist: map[string]string{"#text": "Artist"},
			Name:   fmt.Sprint("Track ", uts[i]),
			Album:  map[string]string{"#text": ""},
			Date:   map[string]string{"uts": fmt.Sprint(uts[i])},
		})
	}
	pages := (len(uts) + 199) / 200
	json.NewEncoder(w).Encode(map[string]any{"recenttracks": map[string]any{
		"track": tracks,
		"@attr": map[string]string{"page": fmt.Sprint(page), "totalPages": fmt.Sprint(pages), "total": fmt.Sprint(len(uts))},
	}})
}

// fakeFmTracker stores plays like FmTracker: unique by track and time, too_old before 2002-10-01.
type fakeFmTracker struct {
	mu        sync.Mutex
	plays     map[string]bool
	order     []int64
	requests  int
	limitOnce bool // answer the first request with 429
}

func (f *fakeFmTracker) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/v1/scrobbles" || r.Header.Get("Authorization") != "Bearer tok" {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.limitOnce {
		f.limitOnce = false
		w.Header().Set("Retry-After", "0")
		w.WriteHeader(http.StatusTooManyRequests)
		w.Write([]byte(`{"error":{"code":"rate_limited","message":"slow down"}}`))
		return
	}
	f.requests++
	var body struct {
		Scrobbles []struct {
			Artist     string `json:"artist"`
			Title      string `json:"title"`
			ListenedAt int64  `json:"listened_at"`
			Client     string `json:"client"`
		} `json:"scrobbles"`
	}
	json.NewDecoder(r.Body).Decode(&body)
	res := fmtracker.BatchResult{}
	for _, s := range body.Scrobbles {
		key := s.Artist + "\x00" + s.Title + "\x00" + fmt.Sprint(s.ListenedAt)
		switch {
		case s.ListenedAt < 1_033_430_400:
			res.Ignored++
			res.Results = append(res.Results, fmtracker.SubmissionTooOld)
		case f.plays[key]:
			res.Duplicates++
			res.Results = append(res.Results, fmtracker.SubmissionDuplicate)
		default:
			f.plays[key] = true
			f.order = append(f.order, s.ListenedAt)
			res.Accepted++
			res.Results = append(res.Results, fmtracker.SubmissionAccepted)
		}
	}
	json.NewEncoder(w).Encode(res)
}

type env struct {
	lfm       *fakeLastfm
	FmTracker *fakeFmTracker
	opt       Options
	state     *config.State
}

func setup(t *testing.T, n int) *env {
	t.Helper()
	retryBase = time.Millisecond
	e := &env{lfm: &fakeLastfm{n: n, failOnce: map[int]bool{}}, FmTracker: &fakeFmTracker{plays: map[string]bool{}}}
	lfmSrv := httptest.NewServer(e.lfm)
	fmTrackerSrv := httptest.NewServer(e.FmTracker)
	t.Cleanup(lfmSrv.Close)
	t.Cleanup(fmTrackerSrv.Close)

	lfm := lastfm.New("k", "test")
	lfm.BaseURL, lfm.Interval = lfmSrv.URL, 0
	FmTracker, err := fmtracker.NewClient(fmTrackerSrv.URL, fmtracker.WithToken("tok"))
	if err != nil {
		t.Fatal(err)
	}
	e.state, err = config.LoadState(filepath.Join(t.TempDir(), "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	e.opt = Options{Lastfm: lfm, LastfmUser: "u", FmTracker: FmTracker, ClientName: "import",
		BatchSize: 1000, Concurrency: 3, State: e.state, Key: "k"}
	return e
}

func (e *env) plan(t *testing.T, resumeFrom int, r lastfm.Range) Plan {
	t.Helper()
	if r.To.IsZero() {
		r.To = time.Unix(base+1e7, 0)
	}
	p, err := NewPlan(context.Background(), e.opt.Lastfm, "u", r, resumeFrom)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestImportsEverythingOldestFirst(t *testing.T) {
	e := setup(t, 1050)
	e.lfm.failOnce[3] = true     // retried
	e.FmTracker.limitOnce = true // retried after Retry-After
	plan := e.plan(t, 0, lastfm.Range{})
	if plan.TotalPages != 6 || plan.Total != 1050 {
		t.Fatalf("plan = %+v", plan)
	}

	var retries int
	stats, err := NewRunner(e.opt, plan, func(ev Event) {
		if _, ok := ev.(Retrying); ok {
			retries++
		}
	}).Run(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if stats.Accepted != 1050 || stats.Duplicates != 0 || stats.Submitted != 1050 || stats.Fetched != 1050 {
		t.Fatalf("stats = %+v", stats)
	}
	if stats.Requests != 2 { // 5 whole pages, then the last 50
		t.Errorf("requests = %d, want 2", stats.Requests)
	}
	if retries != 2 {
		t.Errorf("retries = %d, want 2", retries)
	}
	for i := 1; i < len(e.FmTracker.order); i++ {
		if e.FmTracker.order[i] <= e.FmTracker.order[i-1] {
			t.Fatalf("play %d out of order", i)
		}
	}
	p := e.state.Get("k")
	if p == nil || p.Unfinished() || p.SyncedUntil != plan.Range.To.Unix() {
		t.Fatalf("progress = %+v", p)
	}

	// Again: nothing new.
	stats, err = NewRunner(e.opt, e.plan(t, 0, lastfm.Range{}), nil).Run(context.Background())
	if err != nil || stats.Accepted != 0 || stats.Duplicates != 1050 {
		t.Fatalf("second run: %+v, %v", stats, err)
	}
}

func TestResumesAfterStop(t *testing.T) {
	e := setup(t, 1050)
	e.opt.BatchSize = 400 // two pages a batch
	e.opt.Concurrency = 1
	plan := e.plan(t, 0, lastfm.Range{})

	ctx, cancel := context.WithCancel(context.Background())
	_, err := NewRunner(e.opt, plan, func(ev Event) {
		if _, ok := ev.(BatchDone); ok {
			cancel() // stop after the first batch
		}
	}).Run(ctx)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v", err)
	}
	p := e.state.Get("k")
	if !p.Unfinished() || p.NextPage != 4 || p.TotalPages != 6 {
		t.Fatalf("progress = %+v", p)
	}
	// The oldest page has the odd 50: pages 6 and 5 make the first batch.
	if len(e.FmTracker.plays) != 250 {
		t.Fatalf("FmTracker has %d plays", len(e.FmTracker.plays))
	}

	resumed := e.plan(t, p.NextPage, lastfm.Range{To: time.Unix(p.To, 0)})
	if !resumed.Resumed() || resumed.Done() != 250 || resumed.Remaining() != 800 {
		t.Fatalf("resumed plan = %+v", resumed)
	}
	stats, err := NewRunner(e.opt, resumed, nil).Run(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if stats.Accepted != 800 || stats.Duplicates != 0 || len(e.FmTracker.plays) != 1050 {
		t.Fatalf("stats = %+v, FmTracker has %d", stats, len(e.FmTracker.plays))
	}
	if e.state.Get("k").Unfinished() {
		t.Fatal("still unfinished")
	}
}

func TestDryRunSendsNothing(t *testing.T) {
	e := setup(t, 300)
	e.opt.DryRun = true
	stats, err := NewRunner(e.opt, e.plan(t, 0, lastfm.Range{}), nil).Run(context.Background())
	if err != nil || stats.Submitted != 300 || stats.Accepted != 0 {
		t.Fatalf("stats = %+v, %v", stats, err)
	}
	if e.FmTracker.requests != 0 || e.state.Get("k") != nil {
		t.Fatal("dry run sent plays or saved progress")
	}
}

func TestSmallBatchesAndPause(t *testing.T) {
	e := setup(t, 450)
	e.opt.BatchSize = 150
	r := NewRunner(e.opt, e.plan(t, 0, lastfm.Range{}), nil)
	r.Pause()
	done := make(chan struct{})
	var stats Stats
	go func() {
		stats, _ = r.Run(context.Background())
		close(done)
	}()
	time.Sleep(50 * time.Millisecond)
	select {
	case <-done:
		t.Fatal("ran while paused")
	default:
	}
	r.Resume()
	<-done
	if stats.Accepted != 450 || stats.Requests != 5 { // oldest page 50 alone, then 150+50 twice
		t.Fatalf("stats = %+v", stats)
	}
}
