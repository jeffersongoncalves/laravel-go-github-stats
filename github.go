package githubstats

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net/url"
	"regexp"
	"slices"
	"time"

	"go.laravel.com/cache"
	"go.laravel.com/date"
	"go.laravel.com/httpclient"
)

// Stats are the profile totals. TotalCommits counts every year since the account was created,
// private (restricted) contributions included.
type Stats struct {
	Name         string `json:"name"`
	TotalStars   int    `json:"total_stars"`
	TotalCommits int    `json:"total_commits"`
	TotalPRs     int    `json:"total_prs"`
	TotalIssues  int    `json:"total_issues"`
	TotalReviews int    `json:"total_reviews"`
	Followers    int    `json:"followers"`
	TotalRepos   int    `json:"total_repos"`
}

// Language is one language summed over the owned repositories. Color is hex without #.
type Language struct {
	Name       string  `json:"name"`
	Color      string  `json:"color"`
	Size       int     `json:"size"`
	Percentage float64 `json:"percentage"`
}

// Day is one day of the contribution calendar (YYYY-MM-DD).
type Day struct {
	Date              string `json:"date"`
	ContributionCount int    `json:"contributionCount"`
}

// Streak is the all-time contribution streak. Empty dates mean none.
type Streak struct {
	CurrentStreak      int    `json:"current_streak"`
	LongestStreak      int    `json:"longest_streak"`
	TotalContributions int    `json:"total_contributions"`
	CurrentStreakStart string `json:"current_streak_start"`
	CurrentStreakEnd   string `json:"current_streak_end"`
	LongestStreakStart string `json:"longest_streak_start"`
	LongestStreakEnd   string `json:"longest_streak_end"`
	CreatedAt          string `json:"created_at"`
}

// Threshold is the minimum value of a trophy rank.
type Threshold struct {
	Rank string `json:"rank"`
	Min  int    `json:"min"`
}

// Trophy is a ranked achievement. Level is S, A, B, C, D or none.
type Trophy struct {
	Name       string      `json:"name"`
	Icon       string      `json:"icon"`
	Level      string      `json:"level"`
	Value      int         `json:"value"`
	Thresholds []Threshold `json:"thresholds"`
}

// Point is one point of an activity chart.
type Point struct {
	Date  string `json:"date,omitempty"`
	Label string `json:"label"`
	Count int    `json:"count"`
}

// Activity is the last-year contribution activity: Monthly holds the last 10 months, Daily the
// last 31 days.
type Activity struct {
	Total      int     `json:"total"`
	ActiveDays int     `json:"active_days"`
	Monthly    []Point `json:"monthly"`
	Daily      []Point `json:"daily"`
}

// Theme is a card palette, hex colors without #.
type Theme struct{ Bg, Title, Text, Icon, Border string }

var themes = map[string]Theme{
	"tokyonight": {"1a1b27", "70a5fd", "38bdae", "bf91f3", "38bdae"},
	"dark":       {"0d1117", "58a6ff", "c9d1d9", "3fb950", "30363d"},
	"radical":    {"141321", "fe428e", "a9fef7", "f8d847", "fe428e"},
	"merko":      {"0a0f0b", "abd200", "68b587", "b7d364", "abd200"},
	"gruvbox":    {"282828", "fabd2f", "ebdbb2", "fe8019", "fabd2f"},
	"onedark":    {"282c34", "e4bf7a", "abb2bf", "98c379", "e4bf7a"},
}

var hexColor = regexp.MustCompile(`^[0-9a-fA-F]{3,8}$`)

// resolveTheme picks ?theme= (else the configured one, else tokyonight) and applies the valid hex
// *_color overrides; anything else is ignored, so no query value reaches the SVG unchecked.
func (p *Package) resolveTheme(q url.Values) Theme {
	theme, ok := themes[q.Get("theme")]
	if !ok {
		if theme, ok = themes[p.config.Theme]; !ok {
			theme = themes["tokyonight"]
		}
	}
	for param, field := range map[string]*string{"bg_color": &theme.Bg, "title_color": &theme.Title,
		"text_color": &theme.Text, "icon_color": &theme.Icon, "border_color": &theme.Border} {
		if v := q.Get(param); hexColor.MatchString(v) {
			*field = v
		}
	}
	return theme
}

const userQuery = `query ($login: String!, $cursor: String) {
  user(login: $login) {
    name
    login
    avatarUrl
    createdAt
    followers { totalCount }
    following { totalCount }
    repositories(
      first: 100
      ownerAffiliations: OWNER
      orderBy: { field: STARGAZERS, direction: DESC }
      after: $cursor
    ) {
      totalCount
      nodes {
        name
        stargazerCount
        forkCount
        primaryLanguage { name color }
        languages(first: 10, orderBy: { field: SIZE, direction: DESC }) {
          edges {
            size
            node { name color }
          }
        }
      }
      pageInfo { hasNextPage endCursor }
    }
    contributionsCollection {
      totalCommitContributions
      totalIssueContributions
      totalPullRequestContributions
      totalPullRequestReviewContributions
      restrictedContributionsCount
      contributionCalendar {
        totalContributions
        weeks {
          contributionDays {
            contributionCount
            date
          }
        }
      }
    }
  }
}`

const commitsQuery = `query ($login: String!, $from: DateTime!, $to: DateTime!) {
  user(login: $login) {
    contributionsCollection(from: $from, to: $to) {
      totalCommitContributions
      restrictedContributionsCount
    }
  }
}`

const contributionsQuery = `query ($login: String!, $from: DateTime!, $to: DateTime!) {
  user(login: $login) {
    contributionsCollection(from: $from, to: $to) {
      restrictedContributionsCount
      contributionCalendar {
        totalContributions
        weeks {
          contributionDays {
            contributionCount
            date
          }
        }
      }
    }
  }
}`

type collection struct {
	TotalCommitContributions            int `json:"totalCommitContributions"`
	TotalIssueContributions             int `json:"totalIssueContributions"`
	TotalPullRequestContributions       int `json:"totalPullRequestContributions"`
	TotalPullRequestReviewContributions int `json:"totalPullRequestReviewContributions"`
	RestrictedContributionsCount        int `json:"restrictedContributionsCount"`
	ContributionCalendar                struct {
		TotalContributions int `json:"totalContributions"`
		Weeks              []struct {
			ContributionDays []Day `json:"contributionDays"`
		} `json:"weeks"`
	} `json:"contributionCalendar"`
}

func (c collection) days() []Day {
	var days []Day
	for _, w := range c.ContributionCalendar.Weeks {
		days = append(days, w.ContributionDays...)
	}
	return days
}

type repo struct {
	StargazerCount int `json:"stargazerCount"`
	Languages      struct {
		Edges []struct {
			Size int `json:"size"`
			Node struct {
				Name  string  `json:"name"`
				Color *string `json:"color"`
			} `json:"node"`
		} `json:"edges"`
	} `json:"languages"`
}

type user struct {
	Name      *string `json:"name"`
	Login     string  `json:"login"`
	CreatedAt string  `json:"createdAt"`
	Followers struct {
		TotalCount int `json:"totalCount"`
	} `json:"followers"`
	Repositories struct {
		TotalCount int    `json:"totalCount"`
		Nodes      []repo `json:"nodes"`
		PageInfo   struct {
			HasNextPage bool    `json:"hasNextPage"`
			EndCursor   *string `json:"endCursor"`
		} `json:"pageInfo"`
	} `json:"repositories"`
	ContributionsCollection *collection `json:"contributionsCollection"`
}

type envelope[T any] struct {
	Data struct {
		User *T `json:"user"`
	} `json:"data"`
	Errors []any `json:"errors"`
}

// loader memoizes the user payload for one request or refresh, so the builders that need it
// fetch it once on a cold cache.
type loader struct {
	p    *Package
	user *user
	repo []repo
}

// graphql POSTs a query, retrying 5xx and connection errors only. A failed status comes back as
// the response, a connection error as the error.
func (l *loader) graphql(ctx context.Context, query string, variables map[string]any) (*httpclient.Response, error) {
	cfg := l.p.config
	req := httpclient.Retry(max(1, cfg.RetryTimes), cfg.RetrySleep).RetryWhen(func(err error, _ int) bool {
		var status *httpclient.StatusError
		if errors.As(err, &status) {
			return status.Response.ServerError()
		}
		var conn *httpclient.ConnectionError
		return errors.As(err, &conn)
	}).AcceptJSON()
	if cfg.Token != "" {
		req = req.Token(cfg.Token)
	}
	res, err := req.JSON(map[string]any{"query": query, "variables": variables}).Post(ctx, cfg.GraphQLURL)
	if status, ok := errors.AsType[*httpclient.StatusError](err); ok {
		return status.Response, nil
	}
	return res, err
}

func (l *loader) fetchUser(ctx context.Context) (*user, error) {
	if l.user != nil {
		return l.user, nil
	}
	var first *user
	var repos []repo
	var cursor *string
	for {
		res, err := l.graphql(ctx, userQuery, map[string]any{"login": l.p.config.Username, "cursor": cursor})
		if err != nil {
			return nil, err
		}
		if res.Failed() {
			// 5xx bodies are full HTML pages; keep the log readable.
			body := res.Text()
			if len(body) > 500 {
				body = body[:500] + "..."
			}
			slog.ErrorContext(ctx, "GitHub GraphQL API request failed", "status", res.Status, "body", body)
			return nil, fmt.Errorf("GitHub API request failed: %d", res.Status)
		}
		data, _ := res.JSON[envelope[user]]()
		if data.Data.User == nil {
			slog.ErrorContext(ctx, "GitHub GraphQL API returned null user", "errors", data.Errors)
			return nil, errors.New("GitHub user not found or API error")
		}
		u := data.Data.User
		if first == nil {
			first = u
		}
		repos = append(repos, u.Repositories.Nodes...)
		next := u.Repositories.PageInfo.EndCursor
		if !u.Repositories.PageInfo.HasNextPage || next == nil || *next == "" {
			break
		}
		cursor = next
	}
	if first.Name == nil {
		first.Name = &first.Login
	}
	if first.ContributionsCollection == nil {
		first.ContributionsCollection = &collection{}
	}
	l.user, l.repo = first, repos
	return first, nil
}

// years walks every calendar year from the account creation to now, one GraphQL call each
// (contributionsCollection spans one year at most). A 5xx stops the walk (retries are already
// spent), other failures skip the year.
func (l *loader) years(ctx context.Context, createdAt, query string, each func(c collection)) error {
	now := date.Now(ctx).Year()
	start := now
	if t, err := time.Parse(time.RFC3339, createdAt); err == nil {
		start = t.Year()
	}
	for year := start; year <= now; year++ {
		res, err := l.graphql(ctx, query, map[string]any{
			"login": l.p.config.Username,
			"from":  fmt.Sprintf("%d-01-01T00:00:00Z", year),
			"to":    fmt.Sprintf("%d-12-31T23:59:59Z", year),
		})
		if err != nil {
			return err
		}
		if res.Failed() {
			slog.WarnContext(ctx, "GitHub GraphQL API (yearly contributions) failed", "year", year, "status", res.Status)
			if res.ServerError() {
				break
			}
			continue
		}
		data, _ := res.JSON[envelope[struct {
			ContributionsCollection *collection `json:"contributionsCollection"`
		}]]()
		if data.Data.User != nil && data.Data.User.ContributionsCollection != nil {
			each(*data.Data.User.ContributionsCollection)
		}
	}
	return nil
}

func (l *loader) stats(ctx context.Context) (Stats, error) {
	return cache.Remember(ctx, "github:user_stats", l.p.config.DataTTL, func(ctx context.Context) (Stats, error) {
		u, err := l.fetchUser(ctx)
		if err != nil {
			return Stats{}, err
		}
		commits := 0
		if err := l.years(ctx, u.CreatedAt, commitsQuery, func(c collection) {
			commits += c.TotalCommitContributions + c.RestrictedContributionsCount
		}); err != nil {
			return Stats{}, err
		}
		c := u.ContributionsCollection
		s := Stats{Name: *u.Name, TotalCommits: cmp.Or(commits, c.TotalCommitContributions), TotalPRs: c.TotalPullRequestContributions,
			TotalIssues: c.TotalIssueContributions, TotalReviews: c.TotalPullRequestReviewContributions,
			Followers: u.Followers.TotalCount, TotalRepos: u.Repositories.TotalCount}
		for _, r := range l.repo {
			s.TotalStars += r.StargazerCount
		}
		return s, nil
	})
}

func (l *loader) languages(ctx context.Context) ([]Language, error) {
	return cache.Remember(ctx, "github:languages", l.p.config.DataTTL, func(ctx context.Context) ([]Language, error) {
		if _, err := l.fetchUser(ctx); err != nil {
			return nil, err
		}
		langs := []Language{}
		index := map[string]int{}
		for _, r := range l.repo {
			for _, e := range r.Languages.Edges {
				i, ok := index[e.Node.Name]
				if !ok {
					color := "8b8b8b"
					if e.Node.Color != nil {
						color = *e.Node.Color
					}
					i, index[e.Node.Name] = len(langs), len(langs)
					langs = append(langs, Language{Name: e.Node.Name, Color: trimHash(color)})
				}
				langs[i].Size += e.Size
			}
		}
		slices.SortStableFunc(langs, func(a, b Language) int { return b.Size - a.Size })
		langs = langs[:min(len(langs), max(0, l.p.config.LangsCount))]
		return withPercentages(langs), nil
	})
}

func trimHash(s string) string {
	for len(s) > 0 && s[0] == '#' {
		s = s[1:]
	}
	return s
}

// withPercentages sets each share of the total size, rounded to one decimal.
func withPercentages(langs []Language) []Language {
	total := 0
	for _, l := range langs {
		total += l.Size
	}
	for i := range langs {
		langs[i].Percentage = 0
		if total > 0 {
			langs[i].Percentage = math.Round(float64(langs[i].Size)/float64(total)*1000) / 10
		}
	}
	return langs
}

func (l *loader) streak(ctx context.Context) (Streak, error) {
	return cache.Remember(ctx, "github:streak", l.p.config.DataTTL, func(ctx context.Context) (Streak, error) {
		u, err := l.fetchUser(ctx)
		if err != nil {
			return Streak{}, err
		}
		byDate := map[string]Day{}
		total := 0
		if err := l.years(ctx, u.CreatedAt, contributionsQuery, func(c collection) {
			total += c.ContributionCalendar.TotalContributions + c.RestrictedContributionsCount
			for _, d := range c.days() {
				byDate[d.Date] = d
			}
		}); err != nil {
			return Streak{}, err
		}
		days := make([]Day, 0, len(byDate))
		for _, d := range byDate {
			days = append(days, d)
		}
		s := CalculateStreak(days, date.Now(ctx))
		s.TotalContributions, s.CreatedAt = total, u.CreatedAt
		return s, nil
	})
}

// CalculateStreak finds the longest run of days with contributions and the current one, which
// counts back from today, or from yesterday when today has none yet.
func CalculateStreak(days []Day, now time.Time) Streak {
	var s Streak
	days = slices.Clone(days)
	slices.SortFunc(days, func(a, b Day) int { return cmp.Compare(a.Date, b.Date) })
	run, runStart := 0, ""
	for _, d := range days {
		s.TotalContributions += d.ContributionCount
		if d.ContributionCount <= 0 {
			run = 0
			continue
		}
		if run == 0 {
			runStart = d.Date
		}
		run++
		if run > s.LongestStreak {
			s.LongestStreak, s.LongestStreakStart, s.LongestStreakEnd = run, runStart, d.Date
		}
	}
	today := now.Format(time.DateOnly)
	for i := len(days) - 1; i >= 0; i-- {
		d := days[i]
		if d.Date > today {
			continue
		}
		if s.CurrentStreak == 0 {
			if d.ContributionCount > 0 {
				s.CurrentStreak, s.CurrentStreakStart, s.CurrentStreakEnd = 1, d.Date, d.Date
				continue
			}
			if d.Date == today {
				continue
			}
			break
		}
		if d.ContributionCount <= 0 {
			break
		}
		s.CurrentStreak++
		s.CurrentStreakStart = d.Date
	}
	return s
}

var trophyThresholds = map[string][]Threshold{
	"Stars":     {{"S", 1000}, {"A", 500}, {"B", 100}, {"C", 10}, {"D", 1}},
	"Commits":   {{"S", 5000}, {"A", 2000}, {"B", 500}, {"C", 100}, {"D", 1}},
	"Activity":  {{"S", 500}, {"A", 200}, {"B", 50}, {"C", 10}, {"D", 1}},
	"Repos":     {{"S", 100}, {"A", 50}, {"B", 20}, {"C", 5}, {"D", 1}},
	"Followers": {{"S", 1000}, {"A", 500}, {"B", 100}, {"C", 10}, {"D", 1}},
}

func (l *loader) trophies(ctx context.Context) ([]Trophy, error) {
	return cache.Remember(ctx, "github:trophies", l.p.config.DataTTL, func(ctx context.Context) ([]Trophy, error) {
		s, err := l.stats(ctx)
		if err != nil {
			return nil, err
		}
		defs := []Trophy{
			{Name: "Stars", Icon: "star", Value: s.TotalStars, Thresholds: trophyThresholds["Stars"]},
			{Name: "Commits", Icon: "commit", Value: s.TotalCommits, Thresholds: trophyThresholds["Commits"]},
			{Name: "Pull Requests", Icon: "pr", Value: s.TotalPRs, Thresholds: trophyThresholds["Activity"]},
			{Name: "Issues", Icon: "issue", Value: s.TotalIssues, Thresholds: trophyThresholds["Activity"]},
			{Name: "Repos", Icon: "repo", Value: s.TotalRepos, Thresholds: trophyThresholds["Repos"]},
			{Name: "Followers", Icon: "followers", Value: s.Followers, Thresholds: trophyThresholds["Followers"]},
			{Name: "Reviews", Icon: "review", Value: s.TotalReviews, Thresholds: trophyThresholds["Activity"]},
		}
		for i, t := range defs {
			defs[i].Level = "none"
			for _, th := range t.Thresholds {
				if t.Value >= th.Min {
					defs[i].Level = th.Rank
					break
				}
			}
		}
		return defs, nil
	})
}

func (l *loader) activity(ctx context.Context) (Activity, error) {
	return cache.Remember(ctx, "github:activity", l.p.config.DataTTL, func(ctx context.Context) (Activity, error) {
		u, err := l.fetchUser(ctx)
		if err != nil {
			return Activity{}, err
		}
		counts := map[string]int{}
		for _, d := range u.ContributionsCollection.days() {
			counts[d.Date] = d.ContributionCount
		}
		dates := slices.Sorted(func(yield func(string) bool) {
			for d := range counts {
				if !yield(d) {
					return
				}
			}
		})
		a := Activity{Monthly: []Point{}, Daily: []Point{}}
		for _, d := range dates {
			c := counts[d]
			a.Total += c
			if c != 0 {
				a.ActiveDays++
			}
			t, _ := time.Parse(time.DateOnly, d)
			if label := t.Format("Jan '06"); len(a.Monthly) > 0 && a.Monthly[len(a.Monthly)-1].Label == label {
				a.Monthly[len(a.Monthly)-1].Count += c
			} else {
				a.Monthly = append(a.Monthly, Point{Label: label, Count: c})
			}
		}
		a.Monthly = a.Monthly[max(0, len(a.Monthly)-10):]
		for _, d := range dates[max(0, len(dates)-31):] {
			t, _ := time.Parse(time.DateOnly, d)
			a.Daily = append(a.Daily, Point{Date: d, Label: t.Format("2"), Count: counts[d]})
		}
		return a, nil
	})
}

// Rank is the weighted developer rating: S, A+, A, A-, B+, B, B-, C+ or C.
func Rank(s Stats) string {
	// Weights 0.3/0.25/0.15/0.1/0.1/0.1 scaled by 20 to stay in integer math.
	score := s.TotalCommits*6 + s.TotalPRs*5 + s.TotalIssues*3 + s.TotalReviews*2 + s.TotalStars*2 + s.Followers*2
	for _, t := range []Threshold{{"S", 1000}, {"A+", 500}, {"A", 300}, {"A-", 200}, {"B+", 150}, {"B", 100}, {"B-", 50}, {"C+", 25}} {
		if score > t.Min*20 {
			return t.Rank
		}
	}
	return "C"
}

// Stats returns the cached profile totals.
func (p *Package) Stats(ctx context.Context) (Stats, error) { return (&loader{p: p}).stats(ctx) }

// Languages returns the cached top languages, largest first.
func (p *Package) Languages(ctx context.Context) ([]Language, error) {
	return (&loader{p: p}).languages(ctx)
}

// Streak returns the cached all-time contribution streak.
func (p *Package) Streak(ctx context.Context) (Streak, error) { return (&loader{p: p}).streak(ctx) }

// Trophies returns the cached trophies.
func (p *Package) Trophies(ctx context.Context) ([]Trophy, error) {
	return (&loader{p: p}).trophies(ctx)
}

// Activity returns the cached last-year activity.
func (p *Package) Activity(ctx context.Context) (Activity, error) {
	return (&loader{p: p}).activity(ctx)
}

const svgIndexKey = "github:svg:keys"

// rememberSVG caches a rendered card and tracks its key, which depends on the query string, so
// Refresh can drop every card.
func (p *Package) rememberSVG(ctx context.Context, key string, render func(ctx context.Context) (string, error)) (string, error) {
	keys, _, _ := cache.Get[[]string](ctx, svgIndexKey)
	if !slices.Contains(keys, key) {
		_ = cache.Put(ctx, svgIndexKey, append(keys, key), max(p.config.DataTTL, p.config.SVGTTL))
	}
	return cache.Remember(ctx, key, p.config.SVGTTL, render)
}

// Refresh drops the data and every rendered card, fetches everything again and records the time
// the health endpoint reports.
func (p *Package) Refresh(ctx context.Context) error {
	keys, _, _ := cache.Get[[]string](ctx, svgIndexKey)
	for _, key := range append(keys, svgIndexKey, "github:user_stats", "github:languages", "github:streak", "github:trophies", "github:activity") {
		if err := cache.Forget(ctx, key); err != nil {
			return err
		}
	}
	l := &loader{p: p}
	if _, err := l.stats(ctx); err != nil {
		return err
	}
	if _, err := l.languages(ctx); err != nil {
		return err
	}
	if _, err := l.streak(ctx); err != nil {
		return err
	}
	if _, err := l.trophies(ctx); err != nil {
		return err
	}
	if _, err := l.activity(ctx); err != nil {
		return err
	}
	return cache.Put(ctx, "github:last_refresh", date.Now(ctx).Format("2006-01-02T15:04:05-07:00"), p.config.DataTTL)
}
