// Package ui is the terminal interface: the setup form, the sign-in screen, the import dashboard
// and the summaries around them.
package ui

import (
	"fmt"
	"os"
	"strings"
	"time"

	"charm.land/huh/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/term"
)

var (
	pink   = lipgloss.Color("#FF5FAF")
	violet = lipgloss.Color("#A78BFA")
	red    = lipgloss.Color("#E3343A") // Last.fm
	green  = lipgloss.Color("#5FD7A0")
	yellow = lipgloss.Color("#F5D76E")
	orange = lipgloss.Color("#FF9F5A")
	text   = lipgloss.Color("#E4E4EF")
	muted  = lipgloss.Color("#7C7C92")
	faint  = lipgloss.Color("#45455A")
)

var (
	titleStyle     = lipgloss.NewStyle().Bold(true).Foreground(pink)
	subtleStyle    = lipgloss.NewStyle().Foreground(muted)
	faintStyle     = lipgloss.NewStyle().Foreground(faint)
	textStyle      = lipgloss.NewStyle().Foreground(text)
	boldStyle      = lipgloss.NewStyle().Foreground(text).Bold(true)
	lastfmStyle    = lipgloss.NewStyle().Foreground(red).Bold(true)
	fmTrackerStyle = lipgloss.NewStyle().Foreground(pink).Bold(true)
	okStyle        = lipgloss.NewStyle().Foreground(green)
	warnStyle      = lipgloss.NewStyle().Foreground(yellow)
	errStyle       = lipgloss.NewStyle().Foreground(red).Bold(true)
	accentStyle    = lipgloss.NewStyle().Foreground(violet)
	keyStyle       = lipgloss.NewStyle().Foreground(violet).Bold(true)

	cardStyle = lipgloss.NewStyle().
			Border(lipgloss.RoundedBorder()).
			BorderForeground(violet).
			Padding(1, 2)
	errCardStyle = cardStyle.BorderForeground(red)
	badgeStyle   = lipgloss.NewStyle().Foreground(lipgloss.Color("#1A1A24")).Background(pink).Bold(true).Padding(0, 1)
)

// Banner is the title line shown above every screen.
func Banner() string {
	return badgeStyle.Render("♫ ezcrobbler") + "  " +
		lastfmStyle.Render("Last.fm") + subtleStyle.Render(" → ") + fmTrackerStyle.Render("FmTracker")
}

// Theme is the huh theme, Charm's with this palette.
var Theme huh.Theme = huh.ThemeFunc(func(isDark bool) *huh.Styles {
	t := huh.ThemeCharm(isDark)
	t.Focused.Base = t.Focused.Base.BorderForeground(violet)
	t.Focused.Title = t.Focused.Title.Foreground(pink).Bold(true)
	t.Focused.NoteTitle = t.Focused.NoteTitle.Foreground(pink).Bold(true)
	t.Group.Title = t.Group.Title.Foreground(pink).Bold(true)
	t.Focused.Description = t.Focused.Description.Foreground(muted)
	t.Focused.SelectSelector = t.Focused.SelectSelector.Foreground(pink)
	t.Focused.NextIndicator = t.Focused.NextIndicator.Foreground(pink)
	t.Focused.PrevIndicator = t.Focused.PrevIndicator.Foreground(pink)
	t.Focused.SelectedOption = t.Focused.SelectedOption.Foreground(violet)
	t.Focused.TextInput.Cursor = t.Focused.TextInput.Cursor.Foreground(pink)
	t.Focused.TextInput.Prompt = t.Focused.TextInput.Prompt.Foreground(violet)
	t.Focused.FocusedButton = t.Focused.FocusedButton.Background(pink).Foreground(lipgloss.Color("#1A1A24")).Bold(true)
	t.Focused.ErrorIndicator = t.Focused.ErrorIndicator.Foreground(red)
	t.Focused.ErrorMessage = t.Focused.ErrorMessage.Foreground(red)
	t.Blurred = t.Focused
	t.Blurred.Base = t.Blurred.Base.BorderStyle(lipgloss.HiddenBorder())
	t.Blurred.Title = t.Blurred.Title.Foreground(muted).Bold(false)
	t.Blurred.NextIndicator = lipgloss.NewStyle()
	t.Blurred.PrevIndicator = lipgloss.NewStyle()
	return t
})

// row renders "label  value" with the label padded to width.
func row(label string, width int, value string) string {
	return subtleStyle.Render(fmt.Sprintf("%-*s", width, label)) + value
}

// Number formats n with thousands separators.
func Number(n int) string {
	s := fmt.Sprint(n)
	neg := strings.HasPrefix(s, "-")
	s = strings.TrimPrefix(s, "-")
	var b strings.Builder
	for i, c := range s {
		if i > 0 && (len(s)-i)%3 == 0 {
			b.WriteByte(',')
		}
		b.WriteRune(c)
	}
	if neg {
		return "-" + b.String()
	}
	return b.String()
}

// Date formats t as a local day, or "the beginning" for zero.
func Date(t time.Time) string {
	if t.IsZero() {
		return "the beginning"
	}
	return t.Local().Format("2 Jan 2006")
}

// DurationText formats d coarsely: "2h 05m", "4m 12s", "9s".
func DurationText(d time.Duration) string {
	d = d.Round(time.Second)
	switch {
	case d >= time.Hour:
		return fmt.Sprintf("%dh %02dm", int(d.Hours()), int(d.Minutes())%60)
	case d >= time.Minute:
		return fmt.Sprintf("%dm %02ds", int(d.Minutes()), int(d.Seconds())%60)
	default:
		return fmt.Sprintf("%ds", int(d.Seconds()))
	}
}

// Error renders a failure as a card, wrapped to the terminal.
func Error(title string, err error) string {
	return errCardStyle.Width(cardWidth()).Render(errStyle.Render("✗ "+title) + "\n\n" + textStyle.Render(err.Error()))
}

// cardWidth is the width of a card with text that may need wrapping.
func cardWidth() int {
	w, _, err := term.GetSize(os.Stdout.Fd())
	if err != nil || w <= 0 {
		w = 80
	}
	return max(min(w, 90)-2, 30)
}
