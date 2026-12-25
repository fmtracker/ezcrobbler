# ezcrobbler

Imports a [Last.fm](https://www.last.fm) listening history into
[FmTracker](https://github.com/fmtracker/femme), in a terminal UI built with Charm's Bubble Tea, Bubbles,
Lip Gloss and Huh.

- A form asks for everything and remembers it. It is pre-filled from earlier runs, the environment
  and flags.
- A live dashboard shows progress, speed, time left, what FmTracker took, skipped and ignored (and why),
  and the latest plays. `p` pauses, `q` stops.
- Plays go oldest first, up to 1000 per request. Last.fm is read 4 pages at a time, within its rate
  limit of 5 requests a second. Failed requests are retried with growing waits, or as long as FmTracker's
  `Retry-After` asks.
- Progress is saved after every batch. A stopped or failed import resumes where it stopped. After a
  finished one, the next run offers to import only newer scrobbles.
- Running an import twice does no harm: FmTracker skips plays it already has (same track, same second).

## Setup

You need a Last.fm API key; [create one](https://www.last.fm/api/account/create) with any name. The
Last.fm profile must not hide its recent listening (Settings → Privacy) while the import runs.

To sign in to FmTracker, pick one in the form:

| Method | What you need |
| --- | --- |
| API token | a token from `POST /v1/me/tokens`; the simplest |
| Username and password | your FmTracker login; used once, never saved, and the session is ended after the import |
| Browser approval | an app's `client_id` (`POST /v1/me/apps`, no redirect URIs); you approve a code in the browser, the app gets the `scrobble` scope only, and its token is kept for next time |

## Running

```sh
direnv allow   # or: nix develop
go run .
```

or `nix run github:fmtracker/ezcrobbler`, or `go install github.com/fmtracker/ezcrobbler@latest`.

Without a terminal, or with `-y`, it asks nothing and logs instead, for scripts and servers:

```sh
LASTFM_API_KEY=... FMTRACKER_TOKEN=... ezcrobbler -y --lastfm-user rj --url https://fm.example.com
```

## Configuration

Flags override the environment, which overrides the config file.

| Flag | Variable | Meaning |
| --- | --- | --- |
| `--lastfm-key` | `LASTFM_API_KEY` | Last.fm API key |
| `--lastfm-user` | `LASTFM_USER` | the Last.fm profile to import |
| `--lastfm-url` | `LASTFM_API_URL` | API root of a Last.fm-compatible service, e.g. `https://libre.fm/2.0/` |
| `--url` | `FMTRACKER_URL` | FmTracker's address |
| `--token` | `FMTRACKER_TOKEN` | FmTracker API token |
| `--client-id` | `FMTRACKER_CLIENT_ID` | FmTracker app, for browser approval |
| `--from`, `--to` | | days to import, `YYYY-MM-DD`, both included; default everything |
| `--client` | | player name stored with each play, default `Last.fm import`; may be empty |
| `--batch` | | plays per FmTracker request, 1 to 1000, default 1000 |
| `--concurrency` | | Last.fm pages fetched at once, 1 to 8, default 4 |
| `--dry-run` | | read from Last.fm, send nothing |
| `--restart` | | ignore an earlier import's progress |
| `--no-save` | | do not write the config file |
| `-y` | | ask nothing |

Settings are kept in `~/.config/ezcrobbler/config.json` (`$XDG_CONFIG_HOME`), mode 600. The API key
and token are only written when "Remember these settings" is on; passwords never are. Progress is
in `~/.local/state/ezcrobbler/state.json` (`$XDG_STATE_HOME`), per Last.fm user and FmTracker account.

Exit status: 0 done, 1 failed, 2 bad settings, 130 stopped.

## Notes

- Last.fm does not tell how long a track is, so imported plays have no duration. FmTracker counts them
  and reports them as `unknown_duration_plays`.
- FmTracker ignores plays from before October 2002 (`too_old`) and plays without an artist or title.
  The dashboard and summary count them by reason.
- The import covers a window that ends when it starts, so Last.fm's pages stay put while you keep
  listening. "Only newer scrobbles" starts two weeks before the last import ended, because Last.fm
  accepts plays that late; FmTracker skips the overlap.

## Layout

- `main.go`: flags and the flow from form to summary.
- `internal/lastfm`: the Last.fm reader, with its rate limit and error codes.
- `internal/migrate`: the import: ordered parallel fetching, batching, retries, pause and saved
  progress. Tested against fake Last.fm and FmTracker servers.
- `internal/config`: settings and progress files.
- `internal/ui`: the form, browser sign-in, dashboard and summaries.

```sh
go test ./...
go vet ./...
```
