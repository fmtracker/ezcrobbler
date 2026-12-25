package ui

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"charm.land/bubbles/v2/progress"
	"charm.land/bubbles/v2/spinner"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/fmtracker/ezcrobbler/internal/migrate"
)

// Labels name the two ends of an import for display.
type Labels struct {
	Lastfm    string // Last.fm username
	FmTracker string // FmTracker username
	Host      string // FmTracker host
	DryRun    bool
}

// Result is how an import ended.
type Result struct {
	Stats   migrate.Stats
	Err     error // nil when every page is in; ErrCanceled when the user stopped it
	Elapsed time.Duration
}

type eventMsg struct{ migrate.Event }
type doneMsg struct {
	stats migrate.Stats
	err   error
}

// control is shared by the copies of the model Bubble Tea makes.
type control struct {
	runner *migrate.Runner
	cancel context.CancelFunc
}

type dashboard struct {
	ctl      *control
	plan     migrate.Plan
	labels   Labels
	progress progress.Model
	spinner  spinner.Model
	width    int

	stats    migrate.Stats
	pages    int // pages fetched this run
	phase    string
	retry    *migrate.Retrying
	recent   []migrate.Play
	started  time.Time
	pausedAt time.Time
	paused   time.Duration // total time spent paused
	stopping bool
	result   *Result
}

const maxRecent = 7

// Import runs the import with a live dashboard and returns when it ends or the user stops it.
func Import(ctx context.Context, opt migrate.Options, plan migrate.Plan, labels Labels) Result {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	ctl := &control{cancel: cancel}
	m := dashboard{
		ctl:    ctl,
		plan:   plan,
		labels: labels,
		phase:  migrate.PhaseFetching,
		progress: progress.New(
			progress.WithColors(pink, violet),
			progress.WithFillCharacters('━', '─'),
			progress.WithoutPercentage(),
		),
		spinner: spinner.New(spinner.WithSpinner(spinner.MiniDot), spinner.WithStyle(lipgloss.NewStyle().Foreground(pink))),
		started: time.Now(),
		width:   80,
	}
	m.progress.EmptyColor = faint

	p := tea.NewProgram(m)
	ctl.runner = migrate.NewRunner(opt, plan, func(e migrate.Event) { p.Send(eventMsg{e}) })
	go func() {
		stats, err := ctl.runner.Run(ctx)
		p.Send(doneMsg{stats, err})
	}()

	final, err := p.Run()
	cancel()
	if err != nil {
		return Result{Err: err, Elapsed: time.Since(m.started)}
	}
	if r := final.(dashboard).result; r != nil {
		return *r
	}
	return Result{Err: ErrCanceled, Elapsed: time.Since(m.started)}
}

func (m dashboard) Init() tea.Cmd { return m.spinner.Tick }

func (m dashboard) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width = msg.Width
		m.progress.SetWidth(m.innerWidth())
		return m, nil

	case tea.KeyPressMsg:
		switch msg.String() {
		case "ctrl+c":
			if m.stopping { // a second ctrl+c does not wait for the request under way
				return m, tea.Quit
			}
			fallthrough
		case "q", "esc":
			if !m.stopping {
				m.stopping = true
				m.ctl.cancel()
			}
		case "p", "space":
			if m.stopping {
				break
			}
			if m.ctl.runner.Paused() {
				m.ctl.runner.Resume()
				m.paused += time.Since(m.pausedAt)
				m.phase = migrate.PhaseFetching
			} else {
				m.ctl.runner.Pause()
				m.pausedAt = time.Now()
			}
		}
		return m, nil

	case eventMsg:
		return m.handle(msg.Event)

	case doneMsg:
		err := msg.err
		if errors.Is(err, context.Canceled) {
			err = ErrCanceled
		}
		m.stats = msg.stats
		m.result = &Result{Stats: msg.stats, Err: err, Elapsed: m.elapsed()}
		return m, tea.Quit

	case spinner.TickMsg:
		var cmd tea.Cmd
		m.spinner, cmd = m.spinner.Update(msg)
		return m, cmd

	case progress.FrameMsg:
		var cmd tea.Cmd
		m.progress, cmd = m.progress.Update(msg)
		return m, cmd
	}
	return m, nil
}

func (m dashboard) handle(e migrate.Event) (tea.Model, tea.Cmd) {
	switch e := e.(type) {
	case migrate.Phase:
		m.phase = e.Name
	case migrate.PageFetched:
		m.pages++
		m.retry = nil
	case migrate.Retrying:
		m.retry = &e
	case migrate.BatchDone:
		m.stats = e.Stats
		m.retry = nil
		m.recent = append(m.recent, e.Recent...)
		if len(m.recent) > maxRecent {
			m.recent = m.recent[len(m.recent)-maxRecent:]
		}
		return m, m.progress.SetPercent(m.fraction())
	}
	return m, nil
}

func (m dashboard) innerWidth() int {
	return max(min(m.width, 90)-cardStyle.GetHorizontalFrameSize()-2, 30)
}

func (m dashboard) done() int { return m.plan.Done() + m.stats.Submitted }

func (m dashboard) fraction() float64 {
	if m.plan.Total == 0 {
		return 1
	}
	return min(float64(m.done())/float64(m.plan.Total), 1)
}

func (m dashboard) elapsed() time.Duration {
	d := time.Since(m.started) - m.paused
	if !m.pausedAt.IsZero() && m.ctl.runner.Paused() {
		d -= time.Since(m.pausedAt)
	}
	return d
}

func (m dashboard) View() tea.View {
	if m.result != nil {
		return tea.NewView("")
	}
	w := m.innerWidth()
	var b strings.Builder

	// Header: who to whom.
	who := lastfmStyle.Render(m.labels.Lastfm) + subtleStyle.Render("  →  ") +
		fmTrackerStyle.Render(m.labels.FmTracker) + subtleStyle.Render(" @ "+m.labels.Host)
	if m.labels.DryRun {
		who += "  " + lipgloss.NewStyle().Foreground(lipgloss.Color("#1A1A24")).Background(yellow).Bold(true).Padding(0, 1).Render("DRY RUN")
	}
	b.WriteString(ansi.Truncate(who, w, "…") + "\n")
	b.WriteString(subtleStyle.Render(Date(m.plan.Range.From)+" – "+Date(m.plan.Range.To)) + "\n\n")

	// Progress.
	pct := fmt.Sprintf(" %3.0f%%", m.fraction()*100)
	m.progress.SetWidth(w - lipgloss.Width(pct))
	b.WriteString(m.progress.View() + boldStyle.Render(pct) + "\n\n")

	pageNow := min(m.plan.TotalPages-m.plan.StartPage+m.stats.PagesDone, m.plan.TotalPages)
	b.WriteString(boldStyle.Render(Number(min(m.done(), m.plan.Total))) +
		subtleStyle.Render(" of ") + boldStyle.Render(Number(m.plan.Total)) + subtleStyle.Render(" scrobbles") +
		faintStyle.Render("  ·  ") + subtleStyle.Render(fmt.Sprintf("page %s of %s", Number(pageNow), Number(m.plan.TotalPages))) + "\n")
	b.WriteString(ansi.Truncate(m.statusLine(), w, "…") + "\n\n")

	// Outcomes.
	if m.labels.DryRun {
		b.WriteString(accentStyle.Render("· "+Number(m.stats.Submitted)) + subtleStyle.Render(" read, nothing sent") + "\n")
	} else {
		b.WriteString(okStyle.Render("✓ "+Number(m.stats.Accepted)) + subtleStyle.Render(" new   ") +
			subtleStyle.Render("↺ "+Number(m.stats.Duplicates)+" already there   ") +
			outcomeIgnored(m.stats.Ignored) + "\n")
		if reasons := reasonsLine(m.stats.Reasons); reasons != "" {
			b.WriteString("  " + reasons + "\n")
		}
	}

	// The latest plays.
	if len(m.recent) > 0 {
		b.WriteString("\n")
		for _, p := range m.recent {
			b.WriteString(playLine(p, w) + "\n")
		}
	}

	view := Banner() + "\n\n" + cardStyle.Width(w+cardStyle.GetHorizontalFrameSize()).Render(strings.TrimRight(b.String(), "\n")) + "\n " + m.help() + "\n"
	return tea.NewView(view)
}

func (m dashboard) statusLine() string {
	if m.stopping {
		return m.spinner.View() + warnStyle.Render(" stopping, saving progress…")
	}
	if m.retry != nil {
		return warnStyle.Render(fmt.Sprintf("⚠ %s failed (%s), trying again in %s", m.retry.What, shortErr(m.retry.Err), DurationText(m.retry.Wait)))
	}
	if m.ctl.runner.Paused() {
		return warnStyle.Render("⏸ paused") + subtleStyle.Render(" · press p to go on")
	}
	elapsed := m.elapsed()
	parts := []string{}
	switch m.phase {
	case migrate.PhaseSubmitting:
		parts = append(parts, "sending to FmTracker")
	default:
		parts = append(parts, "reading Last.fm")
	}
	if secs := elapsed.Seconds(); secs >= 2 && m.stats.Submitted > 0 {
		rate := float64(m.stats.Submitted) / secs
		parts = append(parts, fmt.Sprintf("%.0f/s", rate))
		left := time.Duration(float64(max(m.plan.Total-m.done(), 0))/rate) * time.Second
		parts = append(parts, DurationText(left)+" left")
	}
	parts = append(parts, DurationText(elapsed)+" elapsed")
	return m.spinner.View() + " " + subtleStyle.Render(strings.Join(parts, "  ·  "))
}

func (m dashboard) help() string {
	pause := "pause"
	if m.ctl.runner.Paused() {
		pause = "resume"
	}
	return keyStyle.Render("p") + subtleStyle.Render(" "+pause+"  ") +
		keyStyle.Render("q") + subtleStyle.Render(" stop (progress is saved)")
}

func outcomeIgnored(n int) string {
	if n == 0 {
		return subtleStyle.Render("✗ 0 ignored")
	}
	return warnStyle.Render("✗ "+Number(n)) + subtleStyle.Render(" ignored")
}

// ReasonText explains a FmTracker result in a few words.
func ReasonText(reason string) string {
	switch reason {
	case "too_short":
		return "too short"
	case "bad_artist":
		return "no artist"
	case "bad_track":
		return "no title"
	case "too_old":
		return "before Oct 2002"
	case "too_new":
		return "in the future"
	}
	return strings.ReplaceAll(reason, "_", " ")
}

func reasonsLine(reasons map[string]int) string {
	if len(reasons) == 0 {
		return ""
	}
	keys := make([]string, 0, len(reasons))
	for k := range reasons {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool { return reasons[keys[i]] > reasons[keys[j]] })
	parts := make([]string, len(keys))
	for i, k := range keys {
		parts[i] = ReasonText(k) + " " + Number(reasons[k])
	}
	return faintStyle.Render(strings.Join(parts, " · "))
}

func playLine(p migrate.Play, width int) string {
	var icon string
	switch p.Outcome {
	case migrate.OutcomeAccepted:
		icon = okStyle.Render("✓")
	case migrate.OutcomeDuplicate:
		icon = subtleStyle.Render("↺")
	case migrate.OutcomeDryRun:
		icon = accentStyle.Render("·")
	default:
		icon = warnStyle.Render("✗")
	}
	when := faintStyle.Render(p.ListenedAt.Local().Format("2006-01-02 15:04"))
	what := textStyle.Render(p.Artist) + subtleStyle.Render(" — ") + textStyle.Render(p.Title)
	if p.Outcome != migrate.OutcomeAccepted && p.Outcome != migrate.OutcomeDuplicate && p.Outcome != migrate.OutcomeDryRun {
		what += warnStyle.Render("  (" + ReasonText(p.Outcome) + ")")
	}
	line := when + "  " + icon + " " + what
	return ansi.Truncate(line, width, "…")
}

// shortErr is the first line of an error, bounded, for the status line.
func shortErr(err error) string {
	s, _, _ := strings.Cut(err.Error(), "\n")
	return ansi.Truncate(s, 48, "…")
}
