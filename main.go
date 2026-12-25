// Command ezcrobbler copies a Last.fm listening history into FmTracker.
package main

import (
	"cmp"
	"context"
	"errors"
	"flag"
	"fmt"
	"net/url"
	"os"
	"os/signal"
	"syscall"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/huh/v2"
	"charm.land/huh/v2/spinner"
	"charm.land/lipgloss/v2"
	"charm.land/log/v2"
	"github.com/charmbracelet/x/term"
	fmtracker "github.com/fmtracker/libgo"
	"golang.org/x/sync/errgroup"

	"github.com/fmtracker/ezcrobbler/internal/config"
	"github.com/fmtracker/ezcrobbler/internal/lastfm"
	"github.com/fmtracker/ezcrobbler/internal/migrate"
	"github.com/fmtracker/ezcrobbler/internal/ui"
)

var version = "dev"

// lateScrobbles is how far back Last.fm takes plays, so an import of only newer plays starts that
// much before the last one ended; what is already in is skipped.
const lateScrobbles = 14 * 24 * time.Hour

const (
	exitOK       = 0
	exitFailed   = 1
	exitUsage    = 2
	exitCanceled = 130
)

func main() { os.Exit(run()) }

type app struct {
	interactive bool
	setup       ui.Setup
	cfgPath     string
	save        bool
	restart     bool
	lastfmURL   string
	summarized  bool // the import ran and its summary is on screen
	logger      *log.Logger
}

func run() int {
	flags := flag.NewFlagSet("ezcrobbler", flag.ContinueOnError)
	var (
		lfmKey       = flags.String("lastfm-key", "", "Last.fm API key (env LASTFM_API_KEY)")
		lfmUser      = flags.String("lastfm-user", "", "Last.fm username to import (env LASTFM_USER)")
		lfmURL       = flags.String("lastfm-url", "", "API root of a Last.fm-compatible service (env LASTFM_API_URL, default "+lastfm.DefaultBaseURL+")")
		fmTrackerURL = flags.String("url", "", "FmTracker server URL (env FMTRACKER_URL)")
		token        = flags.String("token", "", "FmTracker API token (env FMTRACKER_TOKEN)")
		clientID     = flags.String("client-id", "", "FmTracker app client_id, signs in through the browser (env FMTRACKER_CLIENT_ID)")
		from         = flags.String("from", "", "first day to import, YYYY-MM-DD")
		to           = flags.String("to", "", "last day to import, YYYY-MM-DD")
		batch        = flags.Int("batch", 0, "plays per FmTracker request, 1 to 1000 (default 1000)")
		concurrency  = flags.Int("concurrency", 0, "Last.fm pages fetched at once, 1 to 8 (default 4)")
		clientName   = flags.String("client", "", "player name stored with each play (default \"Last.fm import\")")
		dryRun       = flags.Bool("dry-run", false, "read from Last.fm, send nothing")
		yes          = flags.Bool("y", false, "ask nothing: take settings from flags, environment and config file")
		restart      = flags.Bool("restart", false, "ignore an earlier import's progress and start over")
		noSave       = flags.Bool("no-save", false, "do not write the config file")
		showVersion  = flags.Bool("version", false, "print the version")
	)
	flags.Usage = func() {
		fmt.Fprintf(os.Stderr, "ezcrobbler %s: import Last.fm scrobbles into FmTracker\n\nUsage: ezcrobbler [flags]\n\n", version)
		flags.PrintDefaults()
		fmt.Fprintf(os.Stderr, "\nSettings are kept in %s\nProgress is kept in %s\n", config.Path(), config.StatePath())
	}
	if err := flags.Parse(os.Args[1:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return exitOK
		}
		return exitUsage
	}
	if *showVersion {
		fmt.Println("ezcrobbler", version)
		return exitOK
	}

	a := &app{
		interactive: !*yes && term.IsTerminal(os.Stdin.Fd()) && term.IsTerminal(os.Stdout.Fd()),
		cfgPath:     config.Path(),
		save:        !*noSave,
		restart:     *restart,
		lastfmURL:   cmp.Or(*lfmURL, os.Getenv("LASTFM_API_URL")),
		logger:      log.NewWithOptions(os.Stderr, log.Options{ReportTimestamp: true, TimeFormat: time.TimeOnly}),
	}
	cfg, err := config.Load(a.cfgPath)
	if err != nil {
		a.logger.Warn("config file ignored", "path", a.cfgPath, "err", err)
		cfg = config.Defaults()
	}
	cfg.ApplyEnv()
	setString := func(dst *string, v string) {
		if v != "" {
			*dst = v
		}
	}
	setString(&cfg.LastfmAPIKey, *lfmKey)
	setString(&cfg.LastfmUser, *lfmUser)
	setString(&cfg.FmTrackerURL, *fmTrackerURL)
	setString(&cfg.FmTrackerClientID, *clientID)
	setString(&cfg.ClientName, *clientName)
	switch {
	case *token != "":
		cfg.FmTrackerToken, cfg.FmTrackerAuth = *token, config.AuthToken
	case *clientID != "":
		cfg.FmTrackerAuth = config.AuthDevice
	}
	if *batch > 0 {
		cfg.BatchSize = *batch
	}
	if *concurrency > 0 {
		cfg.Concurrency = *concurrency
	}
	a.setup = ui.Setup{Config: cfg, From: *from, To: *to, DryRun: *dryRun}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	code := a.main(ctx)
	if code == exitCanceled && a.interactive && !a.summarized {
		fmt.Println(lipgloss.NewStyle().Foreground(lipgloss.Color("#7C7C92")).Render("  bye ♫"))
	}
	return code
}

func (a *app) main(ctx context.Context) int {
	if a.interactive {
		lipgloss.Println("\n" + ui.Banner() + "\n")
		if err := ui.SetupForm(&a.setup).RunWithContext(ctx); err != nil {
			if errors.Is(err, huh.ErrUserAborted) || errors.Is(err, context.Canceled) {
				return exitCanceled
			}
			return a.fail("setup", err)
		}
		a.setup.Finish()
	} else {
		a.setup.Finish()
		if err := a.setup.Validate(); err != nil {
			a.logger.Error("missing settings", "err", err)
			fmt.Fprintln(os.Stderr, "run ezcrobbler in a terminal without -y to fill them in, or see ezcrobbler -h")
			return exitUsage
		}
	}
	a.saveConfig()
	cfg := &a.setup.Config

	from, to, err := a.window()
	if err != nil {
		return a.fail("dates", err)
	}

	userAgent := "fmtracker-ezcrobbler/" + version
	lfm := lastfm.New(cfg.LastfmAPIKey, userAgent)
	if a.lastfmURL != "" {
		lfm.BaseURL = a.lastfmURL
	}
	tracker, err := fmtracker.NewClient(cfg.FmTrackerURL, fmtracker.WithUserAgent(userAgent))
	if err != nil {
		return a.fail("FmTracker URL", err)
	}
	host := cfg.FmTrackerURL
	if u, err := url.Parse(cfg.FmTrackerURL); err == nil {
		host = u.Host + u.Path
	}

	// Sign in to FmTracker.
	tracker, logout, err := a.signIn(ctx, tracker)
	if err != nil {
		if errors.Is(err, ui.ErrCanceled) || errors.Is(err, context.Canceled) || errors.Is(err, tea.ErrInterrupted) {
			return exitCanceled
		}
		return a.fail("FmTracker sign-in", err)
	}
	defer logout()

	// Both accounts answer?
	var lfmUser *lastfm.User
	var fmTrackerUser string
	err = a.step(ctx, "Checking both accounts…", func(ctx context.Context) error {
		g, ctx := errgroup.WithContext(ctx)
		g.Go(func() (err error) {
			lfmUser, err = lfm.UserInfo(ctx, cfg.LastfmUser)
			if err != nil {
				return fmt.Errorf("Last.fm user %q: %w", cfg.LastfmUser, err)
			}
			return nil
		})
		g.Go(func() error {
			v, err := tracker.ListenBrainz().ValidateToken(ctx)
			if err != nil {
				return fmt.Errorf("FmTracker at %s: %w", host, err)
			}
			if !v.Valid {
				return errors.New("FmTracker does not accept the token for scrobbling; it may be revoked, or an app token without the scrobble scope")
			}
			fmTrackerUser = v.UserName
			return nil
		})
		return g.Wait()
	})
	if err != nil {
		return a.failOrCancel("connection", err)
	}
	if a.interactive {
		lipgloss.Println(ui.Accounts(lfmUser, fmTrackerUser, host))
	} else {
		a.logger.Info("connected", "lastfm", lfmUser.Name, "scrobbles", lfmUser.Playcount, "FmTracker", fmTrackerUser+"@"+host)
	}

	// Which window: resume, only newer plays, or what was asked for.
	state, err := config.LoadState(config.StatePath())
	if err != nil {
		a.logger.Warn("progress file ignored", "path", config.StatePath(), "err", err)
	}
	key := config.Key(lfmUser.Name, cfg.FmTrackerURL, fmTrackerUser)
	r := lastfm.Range{From: from, To: to}
	resumeFrom := 0
	if prev := state.Get(key); prev != nil && !a.restart && a.setup.From == "" && a.setup.To == "" && (prev.Unfinished() || prev.SyncedUntil > 0) {
		choice := ui.WindowResume
		if !prev.Unfinished() {
			choice = ui.WindowNew
		}
		if a.interactive {
			if choice, err = ui.ChooseWindow(prev); err != nil {
				return a.failOrCancel("choice", err)
			}
		}
		switch choice {
		case ui.WindowResume:
			r = lastfm.Range{From: unixTime(prev.From), To: unixTime(prev.To)}
			resumeFrom = prev.NextPage
		case ui.WindowNew:
			r.From = time.Unix(prev.SyncedUntil, 0).Add(-lateScrobbles)
		}
		if !a.interactive {
			a.logger.Info("earlier import found", "using", choice)
		}
	}

	var plan migrate.Plan
	err = a.step(ctx, "Counting scrobbles…", func(ctx context.Context) (err error) {
		plan, err = migrate.NewPlan(ctx, lfm, lfmUser.Name, r, resumeFrom)
		return err
	})
	if err != nil {
		return a.failOrCancel("Last.fm", err)
	}

	opt := migrate.Options{
		Lastfm:      lfm,
		LastfmUser:  lfmUser.Name,
		FmTracker:   tracker,
		ClientName:  cfg.ClientName,
		BatchSize:   cfg.BatchSize,
		Concurrency: cfg.Concurrency,
		DryRun:      a.setup.DryRun,
		State:       state,
		Key:         key,
	}
	labels := ui.Labels{Lastfm: lfmUser.Name, FmTracker: fmTrackerUser, Host: host, DryRun: a.setup.DryRun}

	if plan.Total == 0 {
		migrate.NewRunner(opt, plan, nil).Run(ctx) //nolint:errcheck // only records that the window is done
		a.say("Nothing to import: no scrobbles in " + ui.Date(plan.Range.From) + " – " + ui.Date(plan.Range.To) + ".")
		return exitOK
	}

	if a.interactive {
		lipgloss.Println(ui.Plan(plan, a.setup.DryRun))
		start := true
		err := huh.NewForm(huh.NewGroup(huh.NewConfirm().
			Title(fmt.Sprintf("Import %s scrobbles?", ui.Number(plan.Remaining()))).
			Affirmative("Start").Negative("Cancel").
			Value(&start),
		)).WithTheme(ui.Theme).RunWithContext(ctx)
		if err != nil || !start {
			return exitCanceled
		}
		fmt.Println()
		res := ui.Import(ctx, opt, plan, labels)
		lipgloss.Println(ui.Banner() + "\n\n" + ui.Summary(res, plan, labels))
		a.summarized = true
		return resultCode(res.Err)
	}
	return a.importPlain(ctx, opt, plan, labels)
}

// window reads --from and --to; the To day is included.
func (a *app) window() (from, to time.Time, err error) {
	if a.setup.From != "" {
		if from, err = ui.ParseDate(a.setup.From); err != nil {
			return
		}
	}
	if a.setup.To != "" {
		if to, err = ui.ParseDate(a.setup.To); err != nil {
			return
		}
		to = to.AddDate(0, 0, 1)
	}
	if !from.IsZero() && !to.IsZero() && !from.Before(to) {
		err = errors.New("the first day is after the last")
	}
	return
}

// signIn returns the client with a token that may scrobble, and what to do when the import is over.
func (a *app) signIn(ctx context.Context, tracker *fmtracker.Client) (*fmtracker.Client, func(), error) {
	cfg := &a.setup.Config
	switch cfg.FmTrackerAuth {
	case config.AuthPassword:
		var session *fmtracker.Session
		err := a.step(ctx, "Signing in to FmTracker…", func(ctx context.Context) (err error) {
			session, err = tracker.Login(ctx, cfg.FmTrackerUsername, a.setup.Password)
			return err
		})
		if err != nil {
			if errors.Is(err, fmtracker.ErrUnauthorized) {
				err = errors.New("wrong username or password")
			}
			return nil, nil, err
		}
		signedIn := tracker.WithToken(session.Token)
		return signedIn, func() {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			signedIn.Logout(ctx) //nolint:errcheck // the session is only ours; failing to end it is harmless
		}, nil

	case config.AuthDevice:
		oauth := tracker.OAuth(cfg.FmTrackerClientID)
		var device *fmtracker.DeviceAuth
		err := a.step(ctx, "Asking FmTracker for a sign-in code…", func(ctx context.Context) (err error) {
			device, err = oauth.StartDevice(ctx, fmtracker.ScopeScrobble)
			return err
		})
		if err != nil {
			return nil, nil, err
		}
		var token *fmtracker.AppToken
		if a.interactive {
			token, err = ui.DeviceSignIn(ctx, oauth, device)
		} else {
			a.logger.Info("approve the sign-in in a browser", "url", device.VerificationURI, "code", device.UserCode)
			token, err = oauth.WaitDevice(ctx, device)
		}
		if err != nil {
			return nil, nil, err
		}
		// Next time the token is enough.
		cfg.FmTrackerToken, cfg.FmTrackerAuth = token.AccessToken, config.AuthToken
		a.saveConfig()
		a.say("✓ Signed in to FmTracker")
		return tracker.WithToken(token.AccessToken), func() {}, nil

	default:
		return tracker.WithToken(cfg.FmTrackerToken), func() {}, nil
	}
}

// importPlain runs the import with log lines, for scripts and pipes.
func (a *app) importPlain(ctx context.Context, opt migrate.Options, plan migrate.Plan, labels ui.Labels) int {
	a.logger.Info("importing", "scrobbles", plan.Remaining(), "pages", plan.TotalPages,
		"from", ui.Date(plan.Range.From), "to", ui.Date(plan.Range.To), "dry_run", opt.DryRun)
	started := time.Now()
	runner := migrate.NewRunner(opt, plan, func(e migrate.Event) {
		switch e := e.(type) {
		case migrate.BatchDone:
			done := min(plan.Done()+e.Stats.Submitted, plan.Total)
			a.logger.Info("batch",
				"progress", fmt.Sprintf("%.1f%%", 100*float64(done)/float64(max(plan.Total, 1))),
				"done", done, "new", e.Stats.Accepted, "duplicates", e.Stats.Duplicates, "ignored", e.Stats.Ignored)
		case migrate.Retrying:
			a.logger.Warn("retrying", "what", e.What, "attempt", e.Attempt, "in", e.Wait, "err", e.Err)
		}
	})
	stats, err := runner.Run(ctx)
	if errors.Is(err, context.Canceled) {
		err = ui.ErrCanceled
	}
	lipgloss.Fprintln(os.Stderr, ui.Summary(ui.Result{Stats: stats, Err: err, Elapsed: time.Since(started)}, plan, labels))
	return resultCode(err)
}

// step runs fn behind a spinner, or with a log line when nobody watches.
func (a *app) step(ctx context.Context, title string, fn func(context.Context) error) error {
	if !a.interactive {
		a.logger.Info(title)
		return fn(ctx)
	}
	return spinner.New().
		Title(" " + title).
		WithTheme(spinnerTheme).
		Context(ctx).
		ActionWithErr(fn).
		Run()
}

var spinnerTheme = spinner.ThemeFunc(func(bool) *spinner.Styles {
	return &spinner.Styles{
		Spinner: lipgloss.NewStyle().Foreground(lipgloss.Color("#FF5FAF")),
		Title:   lipgloss.NewStyle().Foreground(lipgloss.Color("#7C7C92")),
	}
})

func (a *app) saveConfig() {
	if !a.save {
		return
	}
	if err := config.Save(a.cfgPath, a.setup.Config); err != nil {
		a.logger.Warn("could not save settings", "path", a.cfgPath, "err", err)
	}
}

func (a *app) say(s string) {
	if a.interactive {
		lipgloss.Println(lipgloss.NewStyle().Foreground(lipgloss.Color("#5FD7A0")).Render(s))
	} else {
		a.logger.Info(s)
	}
}

func (a *app) fail(what string, err error) int {
	if a.interactive {
		lipgloss.Println(ui.Error(what, err))
	} else {
		a.logger.Error(what, "err", err)
	}
	return exitFailed
}

func (a *app) failOrCancel(what string, err error) int {
	if errors.Is(err, context.Canceled) || errors.Is(err, tea.ErrInterrupted) || errors.Is(err, huh.ErrUserAborted) {
		return exitCanceled
	}
	return a.fail(what, err)
}

func resultCode(err error) int {
	switch {
	case err == nil:
		return exitOK
	case errors.Is(err, ui.ErrCanceled):
		return exitCanceled
	default:
		return exitFailed
	}
}

func unixTime(s int64) time.Time {
	if s == 0 {
		return time.Time{}
	}
	return time.Unix(s, 0)
}
