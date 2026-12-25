package ui

import (
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"

	"charm.land/huh/v2"

	"github.com/fmtracker/ezcrobbler/internal/config"
)

// Setup is what the setup form fills in.
type Setup struct {
	Config   config.Config
	Password string
	From, To string // YYYY-MM-DD, empty for open
	DryRun   bool
	batch    string
}

// SetupForm asks for everything an import needs, starting from what s already holds.
func SetupForm(s *Setup) *huh.Form {
	s.batch = strconv.Itoa(s.Config.BatchSize)
	c := &s.Config
	auth := func(kind string) func() bool { return func() bool { return c.FmTrackerAuth != kind } }

	return huh.NewForm(
		huh.NewGroup(
			huh.NewNote().
				Title("Last.fm").
				Description("Where the scrobbles come from. Get an API key at\n"+
					accentStyle.Render("https://www.last.fm/api/account/create")+" (any name will do)."),
			huh.NewInput().
				Title("API key").
				Placeholder("32 hexadecimal characters").
				EchoMode(huh.EchoModePassword).
				Value(&c.LastfmAPIKey).
				Validate(validAPIKey),
			huh.NewInput().
				Title("Username").
				Description("The profile to read. Its recent listening must not be hidden.").
				Value(&c.LastfmUser).
				Validate(required("a Last.fm username")),
		),
		huh.NewGroup(
			huh.NewNote().
				Title("FmTracker").
				Description("Where the scrobbles go."),
			huh.NewInput().
				Title("Server URL").
				Placeholder("https://fm.example.com").
				Value(&c.FmTrackerURL).
				Validate(validURL),
			huh.NewSelect[string]().
				Title("Sign in with").
				Options(
					huh.NewOption("API token", config.AuthToken),
					huh.NewOption("Username and password", config.AuthPassword),
					huh.NewOption("Browser approval (OAuth device flow)", config.AuthDevice),
				).
				Value(&c.FmTrackerAuth),
		),
		huh.NewGroup(
			huh.NewInput().
				Title("API token").
				Description("Create one on the website, or with POST /v1/me/tokens.").
				EchoMode(huh.EchoModePassword).
				Value(&c.FmTrackerToken).
				Validate(required("a token")),
		).WithHideFunc(auth(config.AuthToken)),
		huh.NewGroup(
			huh.NewInput().
				Title("FmTracker username").
				Value(&c.FmTrackerUsername).
				Validate(required("a username")),
			huh.NewInput().
				Title("Password").
				Description("Used once to sign in and never saved; the session ends after the import.").
				EchoMode(huh.EchoModePassword).
				Value(&s.Password).
				Validate(required("the password")),
		).WithHideFunc(auth(config.AuthPassword)),
		huh.NewGroup(
			huh.NewInput().
				Title("App client ID").
				Description("The client_id of an app registered with POST /v1/me/apps.\n"+
					"You approve the sign-in in a browser; the app gets the scrobble scope only.").
				Value(&c.FmTrackerClientID).
				Validate(required("a client ID")),
		).WithHideFunc(auth(config.AuthDevice)),
		huh.NewGroup(
			huh.NewNote().
				Title("Import").
				Description("Everything is optional. Plays FmTracker already has are skipped,\n"+
					"so running an import twice does no harm."),
			huh.NewInput().
				Title("From").
				Description("First day to import. Empty: from the very first scrobble.").
				Placeholder("YYYY-MM-DD").
				Value(&s.From).
				Validate(validDate),
			huh.NewInput().
				Title("Until").
				Description("Last day to import. Empty: up to now.").
				Placeholder("YYYY-MM-DD").
				Value(&s.To).
				Validate(validDate),
			huh.NewInput().
				Title("Player name").
				Description("Stored with every play, to tell imported ones apart. May be empty.").
				Value(&c.ClientName),
			huh.NewInput().
				Title("Batch size").
				Description("Plays per request to FmTracker, 1 to 1000.").
				Value(&s.batch).
				Validate(validBatch),
			huh.NewConfirm().
				Title("Dry run?").
				Description("Read everything from Last.fm without sending anything to FmTracker.").
				Affirmative("Yes").
				Negative("No").
				Value(&s.DryRun),
			huh.NewConfirm().
				Title("Remember these settings?").
				Description("Saved to "+config.Path()+" (mode 600), API key and token included.\n"+
					"Passwords are never saved.").
				Affirmative("Yes").
				Negative("No").
				Value(&c.Remember),
		),
	).WithTheme(Theme).WithShowHelp(true)
}

// Finish copies the form's text fields back into the config.
func (s *Setup) Finish() {
	if n, err := strconv.Atoi(strings.TrimSpace(s.batch)); err == nil {
		s.Config.BatchSize = n
	}
	s.Config.LastfmAPIKey = strings.TrimSpace(s.Config.LastfmAPIKey)
	s.Config.LastfmUser = strings.TrimSpace(s.Config.LastfmUser)
	s.Config.FmTrackerURL = strings.TrimRight(strings.TrimSpace(s.Config.FmTrackerURL), "/")
	s.Config.FmTrackerToken = strings.TrimSpace(s.Config.FmTrackerToken)
	s.Config.FmTrackerUsername = strings.TrimSpace(s.Config.FmTrackerUsername)
	s.Config.FmTrackerClientID = strings.TrimSpace(s.Config.FmTrackerClientID)
}

// Validate checks settings that came from flags, the environment or the file, without the form.
func (s *Setup) Validate() error {
	c := s.Config
	type check struct {
		name string
		err  error
	}
	checks := []check{
		{"Last.fm API key (--lastfm-key, LASTFM_API_KEY)", validAPIKey(c.LastfmAPIKey)},
		{"Last.fm user (--lastfm-user, LASTFM_USER)", required("a username")(c.LastfmUser)},
		{"FmTracker URL (--url, FMTRACKER_URL)", validURL(c.FmTrackerURL)},
		{"--from", validDate(s.From)},
		{"--to", validDate(s.To)},
		{"--batch", validBatch(strconv.Itoa(c.BatchSize))},
	}
	switch c.FmTrackerAuth {
	case config.AuthToken:
		checks = append(checks, check{"FmTracker token (--token, FMTRACKER_TOKEN)", required("a token")(c.FmTrackerToken)})
	case config.AuthPassword:
		if c.FmTrackerUsername == "" || s.Password == "" {
			checks = append(checks, check{"FmTracker sign-in", errors.New("username and password sign-in needs the form; use a token with -y")})
		}
	case config.AuthDevice:
		checks = append(checks, check{"FmTracker client ID (--client-id, FMTRACKER_CLIENT_ID)", required("a client ID")(c.FmTrackerClientID)})
	default:
		return fmt.Errorf("unknown sign-in method %q", c.FmTrackerAuth)
	}
	for _, check := range checks {
		if check.err != nil {
			return fmt.Errorf("%s: %w", check.name, check.err)
		}
	}
	return nil
}

func required(what string) func(string) error {
	return func(v string) error {
		if strings.TrimSpace(v) == "" {
			return fmt.Errorf("enter %s", what)
		}
		return nil
	}
}

func validAPIKey(v string) error {
	v = strings.TrimSpace(v)
	if len(v) != 32 {
		return errors.New("a Last.fm API key is 32 hexadecimal characters")
	}
	for _, c := range v {
		if !strings.ContainsRune("0123456789abcdefABCDEF", c) {
			return errors.New("a Last.fm API key is 32 hexadecimal characters")
		}
	}
	return nil
}

func validURL(v string) error {
	u, err := url.Parse(strings.TrimSpace(v))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return errors.New("enter an http:// or https:// address")
	}
	return nil
}

func validDate(v string) error {
	if strings.TrimSpace(v) == "" {
		return nil
	}
	if _, err := ParseDate(v); err != nil {
		return errors.New("use YYYY-MM-DD")
	}
	return nil
}

func validBatch(v string) error {
	n, err := strconv.Atoi(strings.TrimSpace(v))
	if err != nil || n < 1 || n > 1000 {
		return errors.New("a number from 1 to 1000")
	}
	return nil
}

// ParseDate reads YYYY-MM-DD as the start of that day, local time.
func ParseDate(v string) (time.Time, error) {
	return time.ParseInLocation(time.DateOnly, strings.TrimSpace(v), time.Local)
}
