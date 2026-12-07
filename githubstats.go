// Package githubstats serves self-hosted GitHub stat cards for Laravel for Go: profile stats, top
// languages, contribution streak, trophies and a block-based metrics card, rendered as themed SVG
// from the GitHub GraphQL API and cached.
package githubstats

import (
	"context"
	"crypto/md5"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	laravel "go.laravel.com"
	"go.laravel.com/cache"
	"go.laravel.com/config"
	"go.laravel.com/console"
	"go.laravel.com/date"
	"go.laravel.com/middleware"
	"go.laravel.com/routing"
	"go.laravel.com/web"
)

// Config is the package config, read from GITHUB_* env vars.
type Config struct {
	// Username (GITHUB_USERNAME), default jeffersongoncalves. Every endpoint is locked to it.
	Username string
	// Token (GITHUB_TOKEN): a personal access token with read:user (repo for private stats).
	Token string
	// DataTTL (GITHUB_STATS_DATA_TTL, seconds) caches the GitHub data, default 4 hours.
	DataTTL time.Duration
	// SVGTTL (GITHUB_STATS_SVG_TTL, seconds) caches each rendered card, default 1 hour.
	SVGTTL time.Duration
	// RetryTimes (GITHUB_STATS_RETRY_TIMES) is the total attempts on 5xx and connection errors,
	// default 3. 4xx responses are never retried.
	RetryTimes int
	// RetrySleep (GITHUB_STATS_RETRY_SLEEP, milliseconds) is the wait between attempts, default 2s.
	RetrySleep time.Duration
	GraphQLURL string
	// Theme (GITHUB_STATS_THEME) is the default theme, default tokyonight.
	Theme string
	// HideBorder is the default of the hide_border query parameter.
	HideBorder bool
	// LangsCount is how many languages the cards show, default 8.
	LangsCount int
	// RoutePrefix (GITHUB_STATS_ROUTE_PREFIX), default api: /api/stats, /api/streak...
	RoutePrefix string
	// Middleware runs on every route after the throttle and the username lock.
	Middleware []web.Middleware
}

// DefaultConfig is the config without env vars.
func DefaultConfig() Config {
	return Config{
		Username:    "jeffersongoncalves",
		DataTTL:     4 * time.Hour,
		SVGTTL:      time.Hour,
		RetryTimes:  3,
		RetrySleep:  2 * time.Second,
		GraphQLURL:  "https://api.github.com/graphql",
		Theme:       "tokyonight",
		LangsCount:  8,
		RoutePrefix: "api",
	}
}

// Package is the package and the stats service.
type Package struct {
	configure []func(cfg *Config)
	config    Config
}

// New returns the package. configure runs after the env vars.
func New(configure ...func(cfg *Config)) *Package {
	p := &Package{configure: configure, config: DefaultConfig()}
	for _, f := range configure {
		f(&p.config)
	}
	return p
}

// WithConfig returns a service for cfg, without the package's env reading.
func WithConfig(cfg Config) *Package { return &Package{config: cfg} }

// Register reads the env, installs the service, the routes and the github:refresh command.
func (p *Package) Register(app *laravel.Registrar) error {
	env := app.Env()
	cfg := DefaultConfig()
	cfg.Username = env.String("GITHUB_USERNAME", cfg.Username)
	cfg.Token = env.String("GITHUB_TOKEN", "")
	cfg.DataTTL = time.Duration(env.Int("GITHUB_STATS_DATA_TTL", 14400)) * time.Second
	cfg.SVGTTL = time.Duration(env.Int("GITHUB_STATS_SVG_TTL", 3600)) * time.Second
	cfg.RetryTimes = env.Int("GITHUB_STATS_RETRY_TIMES", cfg.RetryTimes)
	cfg.RetrySleep = time.Duration(env.Int("GITHUB_STATS_RETRY_SLEEP", 2000)) * time.Millisecond
	cfg.Theme = env.String("GITHUB_STATS_THEME", cfg.Theme)
	cfg.RoutePrefix = env.String("GITHUB_STATS_ROUTE_PREFIX", cfg.RoutePrefix)
	for _, f := range p.configure {
		f(&cfg)
	}
	p.config = cfg
	app.Services(p)
	app.Bare(p.routes)
	app.Commands(refreshCommand{})
	return nil
}

// From resolves the registered package.
func From(ctx context.Context) *Package { return laravel.ServicesOf[*Package](ctx) }

func (p *Package) routes(route *routing.Router, _ *config.Config) {
	if prefix := strings.Trim(p.config.RoutePrefix, "/"); prefix != "" {
		route = route.Prefix("/" + prefix)
	}
	stack := append([]web.Middleware{
		middleware.ThrottlePerMinute(60).WithBucket("github-stats"),
		lockUsername{p.config.Username},
	}, p.config.Middleware...)
	route.Middleware(stack...).Group(func(route *routing.Router) {
		route.Get("/stats", p.card("stats", renderStats)).Name("github-stats.stats")
		route.Get("/top-langs", p.card("langs", renderTopLangs)).Name("github-stats.top-langs")
		route.Get("/streak", p.card("streak", renderStreak)).Name("github-stats.streak")
		route.Get("/trophies", p.card("trophies", renderTrophies)).Name("github-stats.trophies")
		route.Get("/metrics", p.card("metrics", func(ctx context.Context, l *loader, v view) (string, error) {
			show := func(param, block string) []string {
				if boolParam(v.query, param, true) {
					return []string{block}
				}
				return nil
			}
			return renderMetrics(ctx, l, v, 850, []row{
				{show("profile", "profile"), 44},
				{slices.Concat(show("devscore", "dev-score"), show("header", "monthly-chart")), 178},
				{slices.Concat(show("stats", "general-stats"), show("languages", "languages")), 200},
				{show("graph", "activity-graph"), 180},
			})
		})).Name("github-stats.metrics")
		for _, b := range []struct {
			name   string
			height float64
		}{{"dev-score", 178}, {"monthly-chart", 178}, {"activity-graph", 180}} {
			route.Get("/"+b.name, p.card(b.name, func(ctx context.Context, l *loader, v view) (string, error) {
				return renderMetrics(ctx, l, v, 495, []row{{[]string{b.name}, b.height}})
			})).Name("github-stats." + b.name)
		}
		route.Get("/health", p.health).Name("github-stats.health")
	})
}

// lockUsername answers 403 when a username query parameter names someone else: the service is
// private by design.
type lockUsername struct{ username string }

func (m lockUsername) Handle(r *web.Request, next web.Next) *web.Response {
	if q := r.URL.Query(); q.Has("username") && q.Get("username") != m.username {
		return web.Abortf(http.StatusForbidden, "This service is private.")
	}
	return next(r)
}

// view is what every card handler resolves from the query string.
type view struct {
	query      url.Values
	theme      Theme
	hideBorder bool
}

// svgParams are the query parameters that change a rendered card, so its cache key.
var svgParams = []string{"theme", "bg_color", "title_color", "text_color", "icon_color", "border_color",
	"hide_border", "column", "no_frame", "no_bg", "profile", "devscore", "header", "stats", "languages", "graph", "hide_langs"}

func (p *Package) card(name string, render func(ctx context.Context, l *loader, v view) (string, error)) web.Handler {
	return func(r *web.Request) *web.Response {
		q := r.URL.Query()
		v := view{query: q, theme: p.resolveTheme(q), hideBorder: boolParam(q, "hide_border", p.config.HideBorder)}
		key := url.Values{}
		for _, k := range svgParams {
			if q.Has(k) {
				key[k] = q[k]
			}
		}
		sum := md5.Sum([]byte(key.Encode()))
		svg, err := p.rememberSVG(r, "github:svg:"+name+":"+hex.EncodeToString(sum[:]), func(ctx context.Context) (string, error) {
			return render(ctx, &loader{p: p}, v)
		})
		if err != nil {
			return web.Fail(err)
		}
		res := web.Text(svg)
		etag := md5.Sum([]byte(svg))
		res.Header.Set("Content-Type", "image/svg+xml; charset=utf-8")
		res.Header.Set("Cache-Control", "public, max-age=3600, s-maxage=3600")
		res.Header.Set("ETag", `"`+hex.EncodeToString(etag[:])+`"`)
		res.Header.Set("Expires", date.Now(r).Add(time.Hour).UTC().Format(http.TimeFormat))
		return res
	}
}

func (p *Package) health(r *web.Request) *web.Response {
	warm, _ := cache.Has(r, "github:user_stats")
	last, ok, _ := cache.Get[string](r, "github:last_refresh")
	if !ok {
		last = "never"
	}
	state := "cold"
	if warm {
		state = "warm"
	}
	return web.JSON(map[string]any{"status": "ok", "cache": state, "last_update": last, "username": p.config.Username})
}

// boolParam is PHP's FILTER_VALIDATE_BOOLEAN on a query parameter: 1, true, on and yes are true.
func boolParam(q url.Values, name string, fallback bool) bool {
	if !q.Has(name) {
		return fallback
	}
	switch strings.ToLower(strings.TrimSpace(q.Get(name))) {
	case "1", "true", "on", "yes":
		return true
	}
	return false
}

// leadingInt is PHP's (int) cast: the leading digits, 0 when there are none.
func leadingInt(s string) int {
	s = strings.TrimSpace(s)
	end := 0
	for end < len(s) && (s[end] >= '0' && s[end] <= '9' || end == 0 && s[end] == '-') {
		end++
	}
	n, _ := strconv.Atoi(s[:end])
	return n
}

type refreshCommand struct{}

func (refreshCommand) Name() string { return "github:refresh" }
func (refreshCommand) Description() string {
	return "Refresh the GitHub stats cache by fetching fresh data from the GitHub API"
}

func (refreshCommand) Run(ctx context.Context, c *console.Console) error {
	c.Info("Refreshing GitHub stats cache...")
	if err := From(ctx).Refresh(ctx); err != nil {
		return fmt.Errorf("Failed to refresh GitHub stats: %w", err)
	}
	c.Info("GitHub stats cache refreshed successfully.")
	return nil
}
