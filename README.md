![Laravel Go GitHub Stats](banners/laravel-go-github-stats.png)

# Laravel Go GitHub Stats

[![Release](https://img.shields.io/github/v/release/jeffersongoncalves/laravel-go-github-stats?style=flat-square)](https://github.com/jeffersongoncalves/laravel-go-github-stats/releases)
[![Tests](https://img.shields.io/github/actions/workflow/status/jeffersongoncalves/laravel-go-github-stats/tests.yml?branch=main&label=tests&style=flat-square)](https://github.com/jeffersongoncalves/laravel-go-github-stats/actions/workflows/tests.yml)
[![License](https://img.shields.io/github/license/jeffersongoncalves/laravel-go-github-stats?style=flat-square)](LICENSE.md)

Self-hosted GitHub stat cards for [Laravel for Go](https://go.laravel.com): profile stats, top languages, contribution streak, trophies and a block-based metrics card, rendered as themed SVG from the GitHub GraphQL API and cached. Embed them in a profile README without depending on a public card service.

Go port of [jeffersongoncalves/laravel-github-stats](https://github.com/jeffersongoncalves/laravel-github-stats).

> Laravel for Go is in beta (0.x). This module follows it and may break with it until 1.0.

## Installation

```bash
go get github.com/jeffersongoncalves/laravel-go-github-stats
```

```go
import githubstats "github.com/jeffersongoncalves/laravel-go-github-stats"

laravel.Options{
	Packages: []laravel.Package{githubstats.New()},
}
```

| Env | Default | |
|---|---|---|
| `GITHUB_USERNAME` | `jeffersongoncalves` | The only user served: a `?username=` naming anyone else gets a 403 |
| `GITHUB_TOKEN` | | Personal access token with `read:user` (`repo` to count private repos) |
| `GITHUB_STATS_DATA_TTL` | `14400` | Seconds the GitHub data stays cached |
| `GITHUB_STATS_SVG_TTL` | `3600` | Seconds each rendered card stays cached |
| `GITHUB_STATS_RETRY_TIMES` | `3` | Attempts on 5xx and connection errors (4xx fails fast) |
| `GITHUB_STATS_RETRY_SLEEP` | `2000` | Milliseconds between attempts |
| `GITHUB_STATS_THEME` | `tokyonight` | Default theme |
| `GITHUB_STATS_ROUTE_PREFIX` | `api` | Route prefix |

`githubstats.New(func(cfg *githubstats.Config) { ... })` sets the rest in code: `LangsCount` (8), `HideBorder`, `GraphQLURL` and `Middleware` (appended to every route). The cache is the app's default store.

## Usage

Routes, throttled to 60 requests per minute per IP:

| Route | Card | Query parameters |
|---|---|---|
| `GET /api/stats` | Stars, commits, PRs, issues, followers | |
| `GET /api/top-langs` | Most used languages | |
| `GET /api/streak` | Total contributions, current and longest streak | |
| `GET /api/trophies` | Ranked trophies (S to D) | `column` (1-10), `no_frame`, `no_bg` |
| `GET /api/metrics` | Profile, developer score, monthly chart, stats with rating, languages, activity graph | `profile`, `devscore`, `header`, `stats`, `languages`, `graph` (`false` hides a block), `hide_langs=php,blade` |
| `GET /api/dev-score` | Developer score block | |
| `GET /api/monthly-chart` | Monthly contributions block | |
| `GET /api/activity-graph` | Daily contributions block | |
| `GET /api/health` | JSON: cache `warm`/`cold`, last refresh, username | |

Every card takes `theme` (`tokyonight`, `dark`, `radical`, `merko`, `gruvbox`, `onedark`), `hide_border`, and hex overrides `bg_color`, `title_color`, `text_color`, `icon_color`, `border_color` (invalid values are ignored).

```markdown
![Stats](https://stats.example.com/api/stats?theme=dark)
![Metrics](https://stats.example.com/api/metrics?hide_langs=html,css)
```

Schedule `github:refresh` to drop the cache and fetch everything again:

```go
laravel.Options{
	Schedule: func(ctx context.Context, s *schedule.Schedule) { s.Command("github:refresh").Hourly() },
}
```

The data is also available in code:

```go
gh := githubstats.From(ctx)
stats, err := gh.Stats(ctx)       // Name, TotalStars, TotalCommits (all-time), TotalPRs...
langs, err := gh.Languages(ctx)   // largest first, with Percentage
streak, err := gh.Streak(ctx)
trophies, err := gh.Trophies(ctx)
activity, err := gh.Activity(ctx) // last 10 months, last 31 days
err = gh.Refresh(ctx)

githubstats.Rank(stats)                     // "S", "A+", ... "C"
githubstats.CalculateStreak(days, time.Now())
```

Errors come back as `error` (GitHub failure status, unknown user, connection error) and the card routes answer 500; nothing is cached on failure. GitHub values (names, languages) are HTML-escaped in the SVG. `githubstats.WithConfig(cfg)` builds the service without the env.

Differences from the PHP package: the cards are `html/template` SVGs embedded in the module (no publishable Blade views), the unused `rest_url` and `show_icons` settings are gone, and dates follow the app's clock (`date.Now`).

## Testing

```bash
go test ./...
```

## License

The MIT License (MIT). See [LICENSE](LICENSE.md).
