// Package lastfm reads a user's listening history from the Last.fm 2.0 API.
package lastfm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"sync"
	"time"
)

const (
	DefaultBaseURL = "https://ws.audioscrobbler.com/2.0/"
	// PageSize is the most plays user.getRecentTracks returns per page.
	PageSize = 200
	// Last.fm asks for no more than 5 requests a second, averaged over 5 minutes.
	DefaultInterval = 200 * time.Millisecond
)

// Client calls the Last.fm API. It is safe for concurrent use and keeps to Last.fm's rate limit.
type Client struct {
	BaseURL   string
	APIKey    string
	UserAgent string
	HTTP      *http.Client
	Interval  time.Duration // least time between two requests

	mu   sync.Mutex
	next time.Time
}

func New(apiKey, userAgent string) *Client {
	return &Client{
		BaseURL:   DefaultBaseURL,
		APIKey:    apiKey,
		UserAgent: userAgent,
		HTTP:      &http.Client{Timeout: 45 * time.Second},
		Interval:  DefaultInterval,
	}
}

// Error is a failure reported by Last.fm, or an HTTP failure without a Last.fm body.
type Error struct {
	Code    int // Last.fm error code, 0 if the body had none
	Status  int // HTTP status
	Message string
}

func (e *Error) Error() string {
	if hint := hints[e.Code]; hint != "" {
		return "last.fm: " + hint
	}
	if e.Code != 0 {
		return fmt.Sprintf("last.fm: error %d: %s", e.Code, e.Message)
	}
	return fmt.Sprintf("last.fm: HTTP %d: %s", e.Status, e.Message)
}

var hints = map[int]string{
	6:  "no such user",
	10: "invalid API key",
	17: "this user hides their recent listening; turn off \"Hide recent listening\" in the Last.fm privacy settings for the import",
	26: "this API key is suspended",
	29: "rate limit exceeded",
}

// Temporary reports whether trying again later may succeed.
func (e *Error) Temporary() bool {
	switch e.Code {
	case 8, 11, 16, 29: // operation failed, service offline, temporarily unavailable, rate limit
		return true
	case 0:
		return e.Status == http.StatusTooManyRequests || e.Status >= 500
	}
	return false
}

// Retryable reports whether err may go away when the same request is made again.
func Retryable(err error) bool {
	if err == nil || errors.Is(err, context.Canceled) {
		return false
	}
	var lfm *Error
	if errors.As(err, &lfm) {
		return lfm.Temporary()
	}
	var netErr net.Error
	if errors.As(err, &netErr) || errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	var syntax *json.SyntaxError
	return errors.As(err, &syntax) // Last.fm sometimes cuts deep pages short
}

// User is a Last.fm profile.
type User struct {
	Name       string
	RealName   string
	URL        string
	Playcount  int
	Registered time.Time
}

// UserInfo returns the profile of user.
func (c *Client) UserInfo(ctx context.Context, user string) (*User, error) {
	var body struct {
		User struct {
			Name       string  `json:"name"`
			RealName   string  `json:"realname"`
			URL        string  `json:"url"`
			Playcount  flexInt `json:"playcount"`
			Registered struct {
				Unixtime flexInt `json:"unixtime"`
			} `json:"registered"`
		} `json:"user"`
	}
	if err := c.call(ctx, url.Values{"method": {"user.getinfo"}, "user": {user}}, &body); err != nil {
		return nil, err
	}
	u := body.User
	return &User{
		Name:       u.Name,
		RealName:   u.RealName,
		URL:        u.URL,
		Playcount:  int(u.Playcount),
		Registered: time.Unix(int64(u.Registered.Unixtime), 0),
	}, nil
}

// Track is one play.
type Track struct {
	Artist     string
	Title      string
	Album      string
	MBID       string // MusicBrainz ID of the track, often empty
	ListenedAt time.Time
}

// Page is one page of a user's plays, newest first. Page 1 is the newest.
type Page struct {
	Page       int
	TotalPages int
	Total      int
	Tracks     []Track
}

// Range limits the plays to a time window. Zero times leave that side open.
type Range struct {
	From, To time.Time
}

// RecentTracks returns one page of user's plays within r. A track that is playing now has no time
// and is left out.
func (c *Client) RecentTracks(ctx context.Context, user string, page int, r Range) (*Page, error) {
	query := url.Values{
		"method": {"user.getrecenttracks"},
		"user":   {user},
		"limit":  {strconv.Itoa(PageSize)},
		"page":   {strconv.Itoa(page)},
	}
	if !r.From.IsZero() {
		query.Set("from", strconv.FormatInt(r.From.Unix(), 10))
	}
	if !r.To.IsZero() {
		query.Set("to", strconv.FormatInt(r.To.Unix(), 10))
	}
	var body struct {
		RecentTracks struct {
			Track oneOrMany[rawTrack] `json:"track"`
			Attr  struct {
				Page       flexInt `json:"page"`
				TotalPages flexInt `json:"totalPages"`
				Total      flexInt `json:"total"`
			} `json:"@attr"`
		} `json:"recenttracks"`
	}
	if err := c.call(ctx, query, &body); err != nil {
		return nil, err
	}
	rt := body.RecentTracks
	out := &Page{Page: int(rt.Attr.Page), TotalPages: int(rt.Attr.TotalPages), Total: int(rt.Attr.Total)}
	for _, t := range rt.Track {
		if t.Attr.NowPlaying == "true" || t.Date.UTS == 0 {
			continue
		}
		out.Tracks = append(out.Tracks, Track{
			Artist:     t.Artist.Text,
			Title:      t.Name,
			Album:      t.Album.Text,
			MBID:       t.MBID,
			ListenedAt: time.Unix(int64(t.Date.UTS), 0),
		})
	}
	return out, nil
}

type rawTrack struct {
	Name   string `json:"name"`
	MBID   string `json:"mbid"`
	Artist struct {
		Text string `json:"#text"`
	} `json:"artist"`
	Album struct {
		Text string `json:"#text"`
	} `json:"album"`
	Date struct {
		UTS flexInt `json:"uts"`
	} `json:"date"`
	Attr struct {
		NowPlaying string `json:"nowplaying"`
	} `json:"@attr"`
}

func (c *Client) call(ctx context.Context, query url.Values, out any) error {
	if err := c.wait(ctx); err != nil {
		return err
	}
	query.Set("api_key", c.APIKey)
	query.Set("format", "json")
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.BaseURL+"?"+query.Encode(), nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", c.UserAgent)
	res, err := c.HTTP.Do(req)
	if err != nil {
		return redact(err)
	}
	defer res.Body.Close()
	data, err := io.ReadAll(io.LimitReader(res.Body, 32<<20))
	if err != nil {
		return redact(err)
	}
	// Last.fm reports errors as {"error": N, "message": "..."}, with HTTP 200 as often as not.
	var failure struct {
		Error   int    `json:"error"`
		Message string `json:"message"`
	}
	if json.Unmarshal(data, &failure) == nil && failure.Error != 0 {
		return &Error{Code: failure.Error, Status: res.StatusCode, Message: failure.Message}
	}
	if res.StatusCode != http.StatusOK {
		return &Error{Status: res.StatusCode, Message: http.StatusText(res.StatusCode)}
	}
	return json.Unmarshal(data, out)
}

// redact keeps the API key, which is in the URL, out of error messages.
func redact(err error) error {
	var urlErr *url.Error
	if errors.As(err, &urlErr) {
		urlErr.URL = DefaultBaseURL
	}
	return err
}

// wait spaces requests out so that all goroutines together keep to the rate limit.
func (c *Client) wait(ctx context.Context) error {
	c.mu.Lock()
	now := time.Now()
	at := c.next
	if at.Before(now) {
		at = now
	}
	c.next = at.Add(c.Interval)
	c.mu.Unlock()
	if d := time.Until(at); d > 0 {
		t := time.NewTimer(d)
		defer t.Stop()
		select {
		case <-t.C:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return nil
}

// flexInt is a number Last.fm may send as a JSON number or a string.
type flexInt int64

func (n *flexInt) UnmarshalJSON(data []byte) error {
	var s string
	if json.Unmarshal(data, &s) == nil {
		if s == "" {
			*n = 0
			return nil
		}
		v, err := strconv.ParseInt(s, 10, 64)
		*n = flexInt(v)
		return err
	}
	var v int64
	err := json.Unmarshal(data, &v)
	*n = flexInt(v)
	return err
}

// oneOrMany is a list Last.fm sends as a bare object when it has one item.
type oneOrMany[T any] []T

func (l *oneOrMany[T]) UnmarshalJSON(data []byte) error {
	var many []T
	if err := json.Unmarshal(data, &many); err == nil {
		*l = many
		return nil
	}
	var one T
	if err := json.Unmarshal(data, &one); err != nil {
		return err
	}
	*l = []T{one}
	return nil
}
