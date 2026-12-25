package ui

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"charm.land/huh/v2"

	"github.com/fmtracker/ezcrobbler/internal/config"
	"github.com/fmtracker/ezcrobbler/internal/lastfm"
	"github.com/fmtracker/ezcrobbler/internal/migrate"
)

// Accounts renders both ends of the import once they answered.
func Accounts(lfm *lastfm.User, fmTrackerUser, host string) string {
	var b strings.Builder
	name := lfm.Name
	if lfm.RealName != "" {
		name += subtleStyle.Render(" (" + lfm.RealName + ")")
	}
	b.WriteString(lastfmStyle.Render("Last.fm") + "\n")
	b.WriteString(row("user", 11, textStyle.Render(name)) + "\n")
	b.WriteString(row("scrobbles", 11, boldStyle.Render(Number(lfm.Playcount))) + "\n")
	if !lfm.Registered.IsZero() && lfm.Registered.Unix() > 0 {
		b.WriteString(row("since", 11, textStyle.Render(Date(lfm.Registered))) + "\n")
	}
	b.WriteString("\n" + fmTrackerStyle.Render("FmTracker") + "\n")
	b.WriteString(row("user", 11, textStyle.Render(fmTrackerUser)) + "\n")
	b.WriteString(row("server", 11, textStyle.Render(host)))
	return cardStyle.Render(b.String())
}

// Window choices for an import that ran before.
const (
	WindowResume  = "resume"
	WindowRestart = "restart"
	WindowNew     = "new"
	WindowAll     = "all"
)

// ChooseWindow asks how to go on from an earlier import into the same account.
func ChooseWindow(p *config.Progress) (string, error) {
	var choice string
	var options []huh.Option[string]
	var title, desc string
	if p.Unfinished() {
		done := p.TotalPages - p.NextPage
		title = "An earlier import stopped part way"
		desc = fmt.Sprintf("%s of %s pages are in, last touched %s.", Number(done), Number(p.TotalPages),
			time.Unix(p.UpdatedAt, 0).Local().Format("2 Jan 15:04"))
		options = []huh.Option[string]{
			huh.NewOption("Resume where it stopped", WindowResume),
			huh.NewOption("Start over (plays already in are skipped)", WindowRestart),
		}
		choice = WindowResume
	} else {
		title = "This account was imported before"
		desc = "Last import went up to " + time.Unix(p.SyncedUntil, 0).Local().Format("2 Jan 2006 15:04") + "."
		options = []huh.Option[string]{
			huh.NewOption("Only newer scrobbles", WindowNew),
			huh.NewOption("Everything again (plays already in are skipped)", WindowAll),
		}
		choice = WindowNew
	}
	err := huh.NewForm(huh.NewGroup(
		huh.NewSelect[string]().Title(title).Description(desc).Options(options...).Value(&choice),
	)).WithTheme(Theme).Run()
	return choice, err
}

// Plan renders what is about to happen.
func Plan(plan migrate.Plan, dryRun bool) string {
	var b strings.Builder
	b.WriteString(row("window", 11, textStyle.Render(Date(plan.Range.From)+" – "+Date(plan.Range.To))) + "\n")
	b.WriteString(row("scrobbles", 11, boldStyle.Render(Number(plan.Total))))
	if plan.Resumed() {
		b.WriteString(subtleStyle.Render(fmt.Sprintf("  (%s left after the earlier run)", Number(plan.Remaining()))))
	}
	b.WriteString("\n" + row("pages", 11, textStyle.Render(Number(plan.TotalPages))+subtleStyle.Render(" from Last.fm, oldest first")))
	if dryRun {
		b.WriteString("\n" + row("mode", 11, warnStyle.Render("dry run, nothing is sent")))
	}
	return cardStyle.Render(b.String())
}

// Summary renders how the import ended.
func Summary(res Result, plan migrate.Plan, labels Labels) string {
	s := res.Stats
	var b strings.Builder
	switch {
	case res.Err == nil && labels.DryRun:
		b.WriteString(okStyle.Bold(true).Render("✓ Dry run complete"))
	case res.Err == nil:
		b.WriteString(okStyle.Bold(true).Render("✓ Import complete"))
	case errors.Is(res.Err, ErrCanceled):
		b.WriteString(warnStyle.Bold(true).Render("⏸ Import stopped"))
	default:
		b.WriteString(errStyle.Render("✗ Import failed"))
	}
	b.WriteString(subtleStyle.Render("  in " + DurationText(res.Elapsed)))
	b.WriteString("\n\n")

	if labels.DryRun {
		b.WriteString(row("read", 14, boldStyle.Render(Number(s.Fetched))) + subtleStyle.Render(" scrobbles from Last.fm") + "\n")
	} else {
		b.WriteString(row("new", 14, okStyle.Render(Number(s.Accepted))) + "\n")
		b.WriteString(row("already there", 14, textStyle.Render(Number(s.Duplicates))) + "\n")
		b.WriteString(row("ignored", 14, ignoredValue(s.Ignored)) + "\n")
		for reason, n := range s.Reasons {
			b.WriteString(row("", 14, faintStyle.Render("· "+ReasonText(reason)+" "+Number(n))) + "\n")
		}
		b.WriteString(row("requests", 14, subtleStyle.Render(Number(s.Requests))) + "\n")
	}
	if secs := res.Elapsed.Seconds(); secs > 1 && s.Submitted > 0 {
		b.WriteString(row("speed", 14, subtleStyle.Render(fmt.Sprintf("%.0f scrobbles/s", float64(s.Submitted)/secs))) + "\n")
	}

	switch {
	case res.Err == nil:
	case errors.Is(res.Err, ErrCanceled):
		if !labels.DryRun {
			b.WriteString("\n" + subtleStyle.Render("Run again to resume from page ") +
				boldStyle.Render(Number(plan.TotalPages-plan.StartPage+s.PagesDone+1)) + subtleStyle.Render("."))
		}
	default:
		b.WriteString("\n" + errStyle.Render(res.Err.Error()))
		if !labels.DryRun {
			b.WriteString("\n" + subtleStyle.Render("Progress is saved; run again to resume."))
		}
	}
	style := cardStyle
	if res.Err != nil && !errors.Is(res.Err, ErrCanceled) {
		style = errCardStyle.Width(cardWidth())
	}
	return style.Render(strings.TrimRight(b.String(), "\n"))
}

func ignoredValue(n int) string {
	if n == 0 {
		return textStyle.Render("0")
	}
	return warnStyle.Render(Number(n))
}
