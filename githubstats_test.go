package githubstats_test

import (
	"strings"
	"testing"
	"time"

	laravel "go.laravel.com"
	"go.laravel.com/httpclienttest"
	"go.laravel.com/laraveltest"

	githubstats "github.com/jeffersongoncalves/laravel-go-github-stats"
)

func userPayload(name string) map[string]any {
	edge := func(size int, lang, color string) map[string]any {
		return map[string]any{"size": size, "node": map[string]any{"name": lang, "color": color}}
	}
	return map[string]any{"data": map[string]any{"user": map[string]any{
		"name": name, "login": "testuser", "createdAt": "2026-01-01T00:00:00Z",
		"followers": map[string]any{"totalCount": 42}, "following": map[string]any{"totalCount": 10},
		"repositories": map[string]any{
			"totalCount": 15,
			"nodes": []any{
				map[string]any{"name": "repo-1", "stargazerCount": 100, "languages": map[string]any{"edges": []any{
					edge(50000, "PHP", "#4F5D95"), edge(10000, "Blade", "#f7523f")}}},
				map[string]any{"name": "repo-2", "stargazerCount": 50, "languages": map[string]any{"edges": []any{
					edge(30000, "JavaScript", "#f1e05a")}}},
			},
			"pageInfo": map[string]any{"hasNextPage": false, "endCursor": nil},
		},
		"contributionsCollection": map[string]any{
			"totalCommitContributions": 500, "totalIssueContributions": 30, "totalPullRequestContributions": 80,
			"totalPullRequestReviewContributions": 25, "restrictedContributionsCount": 0,
			"contributionCalendar": calendar(),
		},
	}}}
}

func calendar() map[string]any {
	return map[string]any{"totalContributions": 635, "weeks": []any{map[string]any{"contributionDays": []any{
		map[string]any{"date": "2026-02-25", "contributionCount": 5},
		map[string]any{"date": "2026-02-26", "contributionCount": 3},
		map[string]any{"date": "2026-02-27", "contributionCount": 7},
	}}}}
}

func yearPayload() map[string]any {
	return map[string]any{"data": map[string]any{"user": map[string]any{"contributionsCollection": map[string]any{
		"totalCommitContributions": 500, "restrictedContributionsCount": 2, "contributionCalendar": calendar(),
	}}}}
}

// github answers the user query (the only one asking for repositories) and the yearly ones.
func github(t *testing.T, name string, with ...laraveltest.Option) (*laraveltest.Client, *httpclienttest.Fake) {
	t.Helper()
	opts := append([]laraveltest.Option{laraveltest.Env(map[string]string{"GITHUB_USERNAME": "testuser", "GITHUB_TOKEN": "ghp_x"})}, with...)
	client := laraveltest.New(t, laravel.Options{Packages: []laravel.Package{githubstats.New()}}, opts...)
	client.TravelTo(time.Date(2026, 2, 27, 12, 0, 0, 0, time.UTC))
	fake := httpclienttest.New(client).PreventStrayRequests().Respond("api.github.com/graphql", httpclienttest.AnswerFunc(
		func(req *httpclienttest.Request) httpclienttest.Answer {
			if strings.Contains(string(req.Body), "repositories(") {
				return httpclienttest.JSON(userPayload(name))
			}
			return httpclienttest.JSON(yearPayload())
		}))
	return client, fake
}

func TestStatsCard(t *testing.T) {
	client, fake := github(t, "Test User")

	client.Get("/api/stats").AssertOK().
		AssertHeader("Content-Type", "image/svg+xml; charset=utf-8").
		AssertHeader("Cache-Control", "public, max-age=3600, s-maxage=3600").
		AssertHeaderPresent("ETag").AssertHeaderPresent("Expires").
		AssertSee("<svg").AssertSee("Test User").AssertSee("Total Stars:").AssertSee(">150<").
		AssertSee(">502<"). // all-time commits: 500 public + 2 restricted for 2026
		AssertSee("fill: #70a5fd").AssertSee(`stroke="#38bdae"`)
	if !fake.Sent()[0].HasHeader("Authorization", "Bearer ghp_x") {
		t.Error("the GraphQL call has no token")
	}

	client.Get("/api/stats?theme=dark").AssertOK().AssertSee("0d1117").AssertDontSee("1a1b27")
	client.Get("/api/stats?hide_border=true").AssertOK().AssertDontSee(`stroke="#`)
	client.Get("/api/stats?theme=dark&bg_color=abc&title_color=zzz").AssertSee(`fill="#abc"`).AssertSee("fill: #58a6ff")

	sent := len(fake.Sent())
	client.Get("/api/stats").AssertOK()
	client.Get("/api/stats?theme=radical").AssertOK().AssertSee("fe428e")
	if len(fake.Sent()) != sent {
		t.Errorf("cached data refetched: %d requests, want %d", len(fake.Sent()), sent)
	}
}

func TestOtherCards(t *testing.T) {
	client, _ := github(t, "Test User")

	client.Get("/api/top-langs").AssertOK().AssertHeader("Content-Type", "image/svg+xml; charset=utf-8").
		AssertSee("Most Used Languages").AssertSee("PHP").AssertSee("55.6%").AssertSee("33.3%").AssertSee("11.1%").
		AssertSee(`fill="#4F5D95"`).AssertSee(`height="160"`)

	client.Get("/api/streak").AssertOK().AssertSee("Current Streak").
		AssertSee("Jan 1, 2026 - Present").AssertSee(">637<"). // 635 + 2 restricted
		AssertSee("Feb 25, 2026 - Feb 27, 2026").AssertDontSee("No active streak")

	client.Get("/api/trophies").AssertOK().AssertSee("Stars").AssertSee("Pull Requests").AssertSee(`width="530"`)
	client.Get("/api/trophies?column=3").AssertSee(`width="400"`)
	client.Get("/api/trophies?column=99").AssertSee(`width="1310"`) // clamped to 10 columns
	client.Get("/api/trophies?no_frame=true").AssertSee(`stroke="none"`)
	client.Get("/api/trophies?no_bg=1").AssertSee(`fill-opacity="0"`).AssertSee(`fill="transparent"`)

	// html/template rejected nothing it could not escape (CSS colors, path data, coordinates).
	for _, route := range []string{"stats", "top-langs", "streak", "trophies", "metrics"} {
		body := client.Get("/api/" + route + "?theme=gruvbox&icon_color=fff").AssertOK().AssertDontSee("ZgotmplZ").AssertSee("fabd2f").Body
		if !strings.HasPrefix(body, `<?xml version="1.0" encoding="UTF-8"?>`+"\n<svg ") {
			t.Errorf("%s does not start with the XML declaration:\n%.120s", route, body)
		}
	}
}

func TestMetricsCards(t *testing.T) {
	client, _ := github(t, "Test User")

	client.Get("/api/metrics").AssertOK().AssertSee(`width="850"`).AssertSee("Test User").
		AssertSee("Developer Score").AssertSee("Monthly Contributions").AssertSee("GitHub Stats").
		AssertSee("Most Used Languages").AssertSee("Contribution Activity").AssertSee("Rating")

	client.Get("/api/metrics?profile=false&devscore=false&header=false&graph=false").AssertOK().
		AssertDontSee("Test User").AssertDontSee("Developer Score").AssertDontSee("Monthly Contributions").
		AssertDontSee("Contribution Activity").AssertSee("GitHub Stats").AssertSee("Most Used Languages")

	client.Get("/api/metrics?hide_langs=javascript,%20Blade").AssertOK().
		AssertSee("PHP").AssertSee("100.0%").AssertDontSee("JavaScript").AssertDontSee("Blade")

	for route, title := range map[string]string{"dev-score": "Developer Score", "monthly-chart": "Monthly Contributions", "activity-graph": "Contribution Activity"} {
		client.Get("/api/"+route).AssertOK().AssertHeader("Content-Type", "image/svg+xml; charset=utf-8").
			AssertSee(`width="495"`).AssertSee(title)
	}
	monthly := client.Get("/api/monthly-chart").Body
	if !strings.Contains(monthly, "<circle") || !strings.Contains(monthly, "Feb &#39;26") {
		t.Errorf("single-point chart without its marker:\n%s", monthly)
	}
	client.Get("/api/activity-graph").AssertSee("Daily contributions · Feb 25 – Feb 27, 2026")
}

func TestActivityCardsSkipTheYearlyQueries(t *testing.T) {
	for _, route := range []string{"monthly-chart", "activity-graph"} {
		client, fake := github(t, "Test User")
		client.Get("/api/" + route).AssertOK()
		fake.AssertNotSent(func(req *httpclienttest.Request) bool { return strings.Contains(string(req.Body), "$from") })
	}
}

func TestUserInputIsEscaped(t *testing.T) {
	client, _ := github(t, `<script>alert("x")</script>`)

	body := client.Get("/api/stats?bg_color=%22%2F%3E%3Cscript%3E&theme=%3Cb%3E").AssertOK().Body
	if strings.Contains(body, "<script>") || !strings.Contains(body, "&lt;script&gt;") {
		t.Errorf("name not escaped:\n%s", body)
	}
	if !strings.Contains(body, `fill="#1a1b27"`) {
		t.Errorf("an invalid color or theme was not ignored:\n%s", body)
	}
	if body := client.Get("/api/metrics").Body; strings.Contains(body, "<script>") {
		t.Errorf("metrics name not escaped:\n%s", body)
	}
}

func TestHealthLockAndRefresh(t *testing.T) {
	client, fake := github(t, "Test User")

	client.Get("/api/health").AssertOK().AssertJSON(map[string]any{"status": "ok", "cache": "cold", "username": "testuser", "last_update": "never"})
	client.Get("/api/health?username=testuser").AssertOK()
	client.Get("/api/health?username=hacker").AssertForbidden()
	client.Get("/api/stats?username=hacker").AssertForbidden()

	client.Get("/api/stats").AssertOK()
	before := len(fake.Sent())
	client.Command("github:refresh").AssertSuccessful().AssertErrorOutputContains("GitHub stats cache refreshed successfully.")
	if len(fake.Sent()) == before {
		t.Error("refresh fetched nothing")
	}
	client.Get("/api/health").AssertOK().AssertJSON(map[string]any{"cache": "warm"}).AssertSee(`"last_update":"2026-02-27T`)
}

func TestGitHubFailures(t *testing.T) {
	client := laraveltest.New(t, laravel.Options{Packages: []laravel.Package{githubstats.New(func(cfg *githubstats.Config) {
		cfg.RetrySleep = time.Millisecond
	})}})
	fake := httpclienttest.New(client).Respond("api.github.com/graphql", httpclienttest.Text("<html>boom</html>").WithStatus(502))
	client.Get("/api/stats").AssertInternalServerError()
	fake.AssertSentCount(3) // 5xx retried

	client = laraveltest.New(t, laravel.Options{Packages: []laravel.Package{githubstats.New()}})
	fake = httpclienttest.New(client).Respond("api.github.com/graphql", httpclienttest.JSON(map[string]any{"message": "Bad credentials"}).WithStatus(401))
	client.Get("/api/streak").AssertInternalServerError()
	fake.AssertSentCount(1) // 4xx fails fast

	client = laraveltest.New(t, laravel.Options{Packages: []laravel.Package{githubstats.New()}})
	httpclienttest.New(client).Respond("api.github.com/graphql", httpclienttest.JSON(map[string]any{"data": map[string]any{"user": nil}}))
	if _, err := githubstats.From(client.Context()).Stats(client.Context()); err == nil || err.Error() != "GitHub user not found or API error" {
		t.Errorf("err = %v", err)
	}
	client.Command("github:refresh").AssertFailed().AssertErrorOutputContains("Failed to refresh GitHub stats")
}

func TestCalculateStreak(t *testing.T) {
	now := time.Date(2026, 2, 27, 9, 0, 0, 0, time.UTC)
	days := func(counts ...int) []githubstats.Day {
		var out []githubstats.Day
		for i, c := range counts {
			out = append(out, githubstats.Day{Date: time.Date(2026, 2, 28-len(counts)+i, 0, 0, 0, 0, time.UTC).Format(time.DateOnly), ContributionCount: c})
		}
		return out
	}

	if s := githubstats.CalculateStreak(nil, now); s != (githubstats.Streak{}) {
		t.Errorf("empty = %+v", s)
	}
	s := githubstats.CalculateStreak(days(1, 2, 3, 0, 1, 1), now)
	if s.LongestStreak != 3 || s.LongestStreakStart != "2026-02-22" || s.LongestStreakEnd != "2026-02-24" || s.TotalContributions != 8 {
		t.Errorf("longest = %+v", s)
	}
	if s := githubstats.CalculateStreak(days(0, 3, 5, 2), now); s.CurrentStreak != 3 || s.CurrentStreakStart != "2026-02-25" || s.CurrentStreakEnd != "2026-02-27" {
		t.Errorf("current = %+v", s)
	}
	if s := githubstats.CalculateStreak(days(3, 5, 0), now); s.CurrentStreak != 2 || s.CurrentStreakEnd != "2026-02-26" {
		t.Errorf("from yesterday = %+v", s)
	}
	if s := githubstats.CalculateStreak(days(3, 0, 0), now); s.CurrentStreak != 0 || s.CurrentStreakStart != "" {
		t.Errorf("broken = %+v", s)
	}
}

func TestRank(t *testing.T) {
	for _, c := range []struct {
		stats githubstats.Stats
		want  string
	}{
		{githubstats.Stats{}, "C"},
		{githubstats.Stats{TotalStars: 250}, "C"},
		{githubstats.Stats{TotalStars: 251}, "C+"},
		{githubstats.Stats{TotalCommits: 100}, "C+"},
		{githubstats.Stats{TotalCommits: 1000}, "A-"},
		{githubstats.Stats{TotalCommits: 1100}, "A"},
		{githubstats.Stats{TotalCommits: 5000}, "S"},
	} {
		if got := githubstats.Rank(c.stats); got != c.want {
			t.Errorf("Rank(%+v) = %s, want %s", c.stats, got, c.want)
		}
	}
}
