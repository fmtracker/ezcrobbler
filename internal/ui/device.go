package ui

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"runtime"
	"strings"
	"time"

	"charm.land/bubbles/v2/spinner"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	fmtracker "github.com/fmtracker/libgo"
)

// ErrCanceled is returned when the user leaves a screen with q or ctrl+c.
var ErrCanceled = errors.New("canceled")

type deviceResult struct {
	token *fmtracker.AppToken
	err   error
}

type deviceModel struct {
	ctx     context.Context
	cancel  context.CancelFunc
	oauth   *fmtracker.OAuth
	auth    *fmtracker.DeviceAuth
	expires time.Time
	spinner spinner.Model
	note    string
	result  deviceResult
}

// DeviceSignIn shows the code to approve and waits until the user answers in the browser.
func DeviceSignIn(ctx context.Context, oauth *fmtracker.OAuth, auth *fmtracker.DeviceAuth) (*fmtracker.AppToken, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	m := deviceModel{
		ctx:     ctx,
		cancel:  cancel,
		oauth:   oauth,
		auth:    auth,
		expires: time.Now().Add(time.Duration(auth.ExpiresIn) * time.Second),
		spinner: spinner.New(spinner.WithSpinner(spinner.Points), spinner.WithStyle(lipgloss.NewStyle().Foreground(pink))),
	}
	final, err := tea.NewProgram(m, tea.WithContext(ctx)).Run()
	if err != nil {
		if errors.Is(err, tea.ErrProgramKilled) || errors.Is(err, context.Canceled) {
			return nil, ErrCanceled
		}
		return nil, err
	}
	r := final.(deviceModel).result
	return r.token, r.err
}

func (m deviceModel) Init() tea.Cmd { return tea.Batch(m.spinner.Tick, m.wait) }

// wait polls until a final answer; a lost connection only means polling again.
func (m deviceModel) wait() tea.Msg {
	for {
		token, err := m.oauth.WaitDevice(m.ctx, m.auth)
		switch {
		case err == nil:
			return deviceResult{token: token}
		case errors.Is(err, fmtracker.ErrAccessDenied):
			return deviceResult{err: errors.New("the sign-in was refused in the browser")}
		case errors.Is(err, fmtracker.ErrExpiredToken):
			return deviceResult{err: errors.New("the code expired before it was approved; run again for a new one")}
		case m.ctx.Err() != nil:
			return deviceResult{err: ErrCanceled}
		}
		select {
		case <-time.After(5 * time.Second):
		case <-m.ctx.Done():
			return deviceResult{err: ErrCanceled}
		}
	}
}

func (m deviceModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.KeyPressMsg:
		switch msg.String() {
		case "q", "esc", "ctrl+c":
			m.result.err = ErrCanceled
			m.cancel()
			return m, tea.Quit
		case "o", "enter":
			if err := openBrowser(m.link()); err != nil {
				m.note = warnStyle.Render("couldn't open a browser: " + err.Error())
			} else {
				m.note = okStyle.Render("opened in your browser")
			}
		}
	case deviceResult:
		m.result = msg
		return m, tea.Quit
	case spinner.TickMsg:
		var cmd tea.Cmd
		m.spinner, cmd = m.spinner.Update(msg)
		return m, cmd
	}
	return m, nil
}

func (m deviceModel) link() string {
	if m.auth.VerificationURIComplete != "" {
		return m.auth.VerificationURIComplete
	}
	return m.auth.VerificationURI
}

func (m deviceModel) View() tea.View {
	if m.result.token != nil || m.result.err != nil {
		return tea.NewView("")
	}
	code := lipgloss.NewStyle().
		Foreground(lipgloss.Color("#1A1A24")).Background(pink).Bold(true).
		Padding(0, 2).Render(spaced(m.auth.UserCode))
	left := time.Until(m.expires).Round(time.Second)
	var b strings.Builder
	b.WriteString(boldStyle.Render("Approve ezcrobbler in your browser") + "\n\n")
	b.WriteString(row("Go to", 8, accentStyle.Underline(true).Render(m.auth.VerificationURI)) + "\n\n")
	b.WriteString(row("Code", 8, code) + "\n\n")
	b.WriteString(m.spinner.View() + " " + subtleStyle.Render(fmt.Sprintf("waiting for approval · code expires in %s", DurationText(max(left, 0)))))
	if m.note != "" {
		b.WriteString("\n" + m.note)
	}
	help := keyStyle.Render("o") + subtleStyle.Render(" open in browser  ") + keyStyle.Render("q") + subtleStyle.Render(" cancel")
	return tea.NewView(cardStyle.Render(b.String()) + "\n " + help + "\n")
}

// spaced puts thin gaps between the characters of a code, so it reads well at a glance.
func spaced(code string) string { return strings.Join(strings.Split(code, ""), " ") }

func openBrowser(url string) error {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.Command("open", url)
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", url)
	default:
		cmd = exec.Command("xdg-open", url)
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	go cmd.Wait() //nolint:errcheck // reap it; whether it worked shows in the browser
	return nil
}
