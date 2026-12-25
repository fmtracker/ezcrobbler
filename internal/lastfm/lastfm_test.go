package lastfm

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func serve(t *testing.T, body string, status int) *Client {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("api_key") != "k" || r.URL.Query().Get("format") != "json" {
			t.Errorf("query = %s", r.URL.RawQuery)
		}
		w.WriteHeader(status)
		w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	c := New("k", "test")
	c.BaseURL, c.Interval = srv.URL, 0
	return c
}

func TestRecentTracksSingleObjectAndNowPlaying(t *testing.T) {
	// One play comes as an object, not a list; numbers come as strings.
	c := serve(t, `{"recenttracks":{"track":{"artist":{"mbid":"","#text":"Portishead"},"name":"Roads",
		"mbid":"x","album":{"#text":"Dummy"},"date":{"uts":"1700000000"}},
		"@attr":{"page":"1","totalPages":"1","total":"1","perPage":"200"}}}`, 200)
	p, err := c.RecentTracks(context.Background(), "u", 1, Range{})
	if err != nil {
		t.Fatal(err)
	}
	if p.Total != 1 || p.TotalPages != 1 || len(p.Tracks) != 1 {
		t.Fatalf("page = %+v", p)
	}
	tr := p.Tracks[0]
	if tr.Artist != "Portishead" || tr.Title != "Roads" || tr.Album != "Dummy" || tr.ListenedAt.Unix() != 1700000000 {
		t.Fatalf("track = %+v", tr)
	}

	c = serve(t, `{"recenttracks":{"track":[
		{"artist":{"#text":"A"},"name":"Now","album":{"#text":""},"@attr":{"nowplaying":"true"}},
		{"artist":{"#text":"B"},"name":"Then","album":{"#text":""},"date":{"uts":"1600000000"}}],
		"@attr":{"page":"1","totalPages":"1","total":"1"}}}`, 200)
	p, err = c.RecentTracks(context.Background(), "u", 1, Range{})
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Tracks) != 1 || p.Tracks[0].Title != "Then" {
		t.Fatalf("now playing not skipped: %+v", p.Tracks)
	}
}

func TestErrors(t *testing.T) {
	for _, tc := range []struct {
		body      string
		status    int
		retryable bool
		contains  string
	}{
		{`{"error":29,"message":"Rate Limit Exceeded"}`, 200, true, "rate limit"},
		{`{"error":8,"message":"Operation failed"}`, 500, true, "error 8"},
		{`{"error":10,"message":"Invalid API key"}`, 403, false, "invalid API key"},
		{`{"error":17,"message":"Login: User required to be logged in"}`, 200, false, "hide recent listening"},
		{`<html>bad gateway</html>`, 502, true, "502"},
	} {
		c := serve(t, tc.body, tc.status)
		_, err := c.UserInfo(context.Background(), "u")
		if err == nil {
			t.Fatalf("%s: no error", tc.body)
		}
		if Retryable(err) != tc.retryable {
			t.Errorf("%s: retryable = %v", tc.body, !tc.retryable)
		}
		if !strings.Contains(strings.ToLower(err.Error()), strings.ToLower(tc.contains)) {
			t.Errorf("%s: error %q lacks %q", tc.body, err, tc.contains)
		}
	}
}

func TestUserInfo(t *testing.T) {
	c := serve(t, `{"user":{"name":"RJ","realname":"Richard","playcount":"150316",
		"registered":{"unixtime":"1037793040","#text":1037793040}}}`, 200)
	u, err := c.UserInfo(context.Background(), "rj")
	if err != nil {
		t.Fatal(err)
	}
	if u.Name != "RJ" || u.Playcount != 150316 || u.Registered.Unix() != 1037793040 {
		t.Fatalf("user = %+v", u)
	}
}
