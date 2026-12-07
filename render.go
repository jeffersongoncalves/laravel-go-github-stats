package githubstats

import (
	"context"
	"embed"
	"fmt"
	"html/template"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"
)

//go:embed templates/*.svg
var templateFiles embed.FS

// views escape every GitHub value (names, languages) the way Blade's {{ }} does.
var views = template.Must(template.ParseFS(templateFiles, "templates/*.svg"))

func render(name string, data map[string]any) (string, error) {
	var b strings.Builder
	// The XML declaration lives here: html/template would escape it as text.
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?>` + "\n")
	if err := views.ExecuteTemplate(&b, name, data); err != nil {
		return "", err
	}
	return b.String(), nil
}

// num prints a coordinate the short way: 12, 12.5, 12.35.
func num(f float64) string { return strconv.FormatFloat(math.Round(f*100)/100, 'f', -1, 64) }

// thousands is PHP's number_format($n): 1234567 -> 1,234,567.
func thousands(n int) string {
	s := strconv.Itoa(max(n, -n))
	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + "," + s[i:]
	}
	if n < 0 {
		return "-" + s
	}
	return s
}

// day formats a GitHub date or datetime with a Go layout; unparsable values come back as is.
func day(value, layout string) string {
	for _, in := range []string{time.RFC3339, time.DateOnly} {
		if t, err := time.Parse(in, value); err == nil {
			return t.Format(layout)
		}
	}
	return value
}

func base(v view) map[string]any {
	return map[string]any{"Theme": v.theme, "HideBorder": v.hideBorder}
}

func renderStats(ctx context.Context, l *loader, v view) (string, error) {
	s, err := l.stats(ctx)
	if err != nil {
		return "", err
	}
	data := base(v)
	data["Title"] = s.Name
	var rows []map[string]any
	for i, st := range []struct {
		label string
		value int
		icon  string
	}{{"Total Stars", s.TotalStars, "star"}, {"Total Commits", s.TotalCommits, "commit"}, {"Total PRs", s.TotalPRs, "pr"},
		{"Total Issues", s.TotalIssues, "issue"}, {"Followers", s.Followers, "followers"}} {
		rows = append(rows, map[string]any{"Label": st.label, "Value": thousands(st.value), "Icon": st.icon, "Delay": i * 150, "Y": 60 + i*25})
	}
	data["Stats"] = rows
	return render("stats.svg", data)
}

func renderTopLangs(ctx context.Context, l *loader, v view) (string, error) {
	langs, err := l.languages(ctx)
	if err != nil {
		return "", err
	}
	data := base(v)
	height := 45 + len(langs)*25 + 40
	data["Height"], data["RectHeight"] = height, height-1
	var bar, items []map[string]any
	offset := 0.0
	for i, lang := range langs {
		bar = append(bar, map[string]any{"X": num(offset), "W": num(lang.Percentage * 3), "Color": lang.Color})
		offset += lang.Percentage * 3
		x := 25
		if i%2 == 1 {
			x = 175
		}
		items = append(items, map[string]any{"X": x, "Y": 75 + i/2*25, "Name": lang.Name, "Color": lang.Color, "Pct": num(lang.Percentage)})
	}
	data["Bar"], data["Languages"] = bar, items
	return render("top-langs.svg", data)
}

func renderStreak(ctx context.Context, l *loader, v view) (string, error) {
	s, err := l.streak(ctx)
	if err != nil {
		return "", err
	}
	const layout = "Jan 2, 2006"
	data := base(v)
	data["Total"], data["Current"], data["Longest"] = thousands(s.TotalContributions), thousands(s.CurrentStreak), thousands(s.LongestStreak)
	data["TotalRange"], data["CurrentRange"], data["LongestRange"] = "", "No active streak", "N/A"
	if s.CreatedAt != "" {
		data["TotalRange"] = day(s.CreatedAt, layout) + " - Present"
	}
	if s.CurrentStreakStart != "" && s.CurrentStreakEnd != "" {
		data["CurrentRange"] = day(s.CurrentStreakStart, layout) + " - " + day(s.CurrentStreakEnd, layout)
	}
	if s.LongestStreakStart != "" && s.LongestStreakEnd != "" {
		data["LongestRange"] = day(s.LongestStreakStart, layout) + " - " + day(s.LongestStreakEnd, layout)
	}
	return render("streak.svg", data)
}

type trophyColor struct{ bg, border, text string }

var (
	darkTrophies = map[string]trophyColor{"S": {"ffd700", "ffc107", "ffd700"}, "A": {"c0c0c0", "a0a0a0", "c0c0c0"},
		"B": {"cd7f32", "b87333", "cd7f32"}, "C": {"e8e8e8", "cccccc", "b0b0b0"}, "D": {"f0f0f0", "dddddd", "999999"},
		"none": {"f5f5f5", "eeeeee", "777777"}}
	lightTrophies = map[string]trophyColor{"S": {"ffd700", "ffc107", "6d5300"}, "A": {"c0c0c0", "a0a0a0", "404040"},
		"B": {"cd7f32", "b87333", "4a2f0e"}, "C": {"e8e8e8", "cccccc", "555555"}, "D": {"f0f0f0", "dddddd", "777777"},
		"none": {"f5f5f5", "eeeeee", "aaaaaa"}}
)

// isDark is a background luminance under 0.5, read like PHP's hexdec(substr(...)).
func isDark(bg string) bool {
	channel := func(i int) float64 {
		if i >= len(bg) {
			return 0
		}
		n, _ := strconv.ParseUint(bg[i:min(i+2, len(bg))], 16, 8)
		return float64(n)
	}
	return (0.299*channel(0)+0.587*channel(2)+0.114*channel(4))/255 < 0.5
}

func renderTrophies(ctx context.Context, l *loader, v view) (string, error) {
	trophies, err := l.trophies(ctx)
	if err != nil {
		return "", err
	}
	noFrame, noBg := boolParam(v.query, "no_frame", false), boolParam(v.query, "no_bg", false)
	cols := min(len(trophies), 4)
	if v.query.Has("column") {
		cols = max(1, min(10, leadingInt(v.query.Get("column"))))
	}
	cols = max(cols, 1)
	rows := (len(trophies) + cols - 1) / cols
	const size, gap = 120, 10
	width, height := cols*size+(cols-1)*gap+20, rows*size+(rows-1)*gap+20
	dark := isDark(v.theme.Bg)
	colors, iconOpacity := lightTrophies, "0.3"
	if dark {
		colors, iconOpacity = darkTrophies, "0.6"
	}
	data := base(v)
	data["Width"], data["Height"], data["InnerWidth"], data["InnerHeight"] = width, height, width-1, height-1
	data["Fill"], data["FillOpacity"], data["IconOpacity"] = "#"+v.theme.Bg, "1", iconOpacity
	if noBg {
		data["Fill"], data["FillOpacity"] = "transparent", "0"
	}
	var items []map[string]any
	for i, t := range trophies {
		tc, ok := colors[t.Level]
		if !ok {
			tc = colors["none"]
		}
		item := map[string]any{"X": 10 + i%cols*(size+gap), "Y": 10 + i/cols*(size+gap), "Name": t.Name, "Icon": t.Icon,
			"Value": thousands(t.Value), "Level": t.Level, "LevelColor": tc.text, "IconColor": tc.text,
			"Stroke": "#" + tc.border, "Fill": "#" + tc.bg, "FillOpacity": "0.15"}
		if t.Level == "none" {
			item["Level"] = "?"
		}
		if dark {
			item["IconColor"] = v.theme.Icon
		}
		if noFrame {
			item["Stroke"] = "none"
		}
		if noBg {
			item["Fill"], item["FillOpacity"] = "transparent", "0"
		}
		items = append(items, item)
	}
	data["Trophies"] = items
	return render("trophies.svg", data)
}

type row struct {
	blocks []string
	height float64
}

// chart is the line chart of a metrics block.
func chart(theme Theme, series []Point, w, top float64, step int, dots bool) map[string]any {
	const height, left = 90.0, 44.0
	width := w - left - 24
	n := len(series)
	c := map[string]any{"Theme": theme, "Top": top, "Empty": n == 0, "EmptyX": num(w / 2), "EmptyY": top + 50}
	if n == 0 {
		return c
	}
	peak := 1
	for _, p := range series {
		peak = max(peak, p.Count)
	}
	var path strings.Builder
	var xs []float64
	var marks []map[string]any
	for i, p := range series {
		ratio := 0.5
		if n > 1 {
			ratio = float64(i) / float64(n-1)
		}
		x := math.Round((left+ratio*width)*10) / 10
		y := math.Round((height-float64(p.Count)/float64(peak)*(height-6))*10) / 10
		xs = append(xs, x)
		cmd := "L"
		if i == 0 {
			cmd = "M"
		}
		fmt.Fprintf(&path, "%s %s %s ", cmd, num(x), num(y))
		if (n-1-i)%step == 0 {
			marks = append(marks, map[string]any{"X": num(x), "Y": num(y), "Label": p.Label, "Dot": dots || n == 1})
		}
	}
	line := strings.TrimSpace(path.String())
	c["Line"] = line
	c["Area"] = fmt.Sprintf("%s L %s %s L %s %s Z", line, num(xs[n-1]), num(height), num(xs[0]), num(height))
	c["Max"], c["Mid"] = peak, int(math.Round(float64(peak)/2))
	c["AxisX"], c["AxisEnd"] = left-8, num(left+width)
	c["Marks"] = marks
	return c
}

func renderMetrics(ctx context.Context, l *loader, v view, width float64, rows []row) (string, error) {
	const gap = 12.0
	type block struct {
		name       string
		x, y, w, h float64
	}
	var blocks []block
	y := 0.0
	for _, r := range rows {
		if len(r.blocks) == 0 {
			continue
		}
		bw := (width - gap*float64(len(r.blocks)-1)) / float64(len(r.blocks))
		for i, name := range r.blocks {
			blocks = append(blocks, block{name, float64(i) * (bw + gap), y, bw, r.height})
		}
		y += r.height + gap
	}
	needs := func(names ...string) bool {
		return slices.ContainsFunc(blocks, func(b block) bool { return slices.Contains(names, b.name) })
	}

	// Only load what the blocks render: stats pays a query per year on a cold cache.
	var stats *Stats
	var activity *Activity
	if needs("profile", "dev-score", "general-stats") {
		s, err := l.stats(ctx)
		if err != nil {
			return "", err
		}
		stats = &s
	}
	if needs("dev-score", "monthly-chart", "activity-graph", "general-stats") {
		a, err := l.activity(ctx)
		if err != nil {
			return "", err
		}
		activity = &a
	}
	var langs []Language
	if needs("languages") {
		all, err := l.languages(ctx)
		if err != nil {
			return "", err
		}
		hidden := map[string]bool{}
		for _, name := range strings.Split(v.query.Get("hide_langs"), ",") {
			hidden[strings.ToLower(strings.TrimSpace(name))] = true
		}
		for _, lang := range all {
			if !hidden[strings.ToLower(lang.Name)] {
				langs = append(langs, lang)
			}
		}
		langs = withPercentages(langs)
	}

	data := base(v)
	data["Width"], data["Height"] = num(width), num(max(1, y-gap))
	data["Name"] = ""
	if stats != nil {
		data["Name"] = stats.Name
	}
	var cards []map[string]any
	for i, b := range blocks {
		bv := map[string]any{"Name": b.name, "X": num(b.x), "Y": num(b.y), "W": num(b.w), "H": num(b.h),
			"InnerW": num(b.w - 1), "InnerH": num(b.h - 1), "Center": num(b.w / 2), "Delay": i * 100}
		switch b.name {
		case "dev-score":
			track := b.w - 40
			var metrics []map[string]any
			for j, m := range []struct {
				label, value, color string
				ratio               float64
			}{
				{"Contribution Days", fmt.Sprintf("%d days", activity.ActiveDays), "58a6ff", float64(activity.ActiveDays) / 365},
				{"Community Reach", thousands(stats.Followers) + " followers", "f0883e", float64(stats.Followers) / 1000},
				{"Repositories", thousands(stats.TotalRepos) + " repos", "d29922", float64(stats.TotalRepos) / 50},
				{"Stars Earned", thousands(stats.TotalStars) + " stars", "3fb950", float64(stats.TotalStars) / 1000},
			} {
				metrics = append(metrics, map[string]any{"Label": m.label, "Value": m.value, "Color": m.color, "Y": 50 + j*30,
					"Fill": num(math.Round(track*min(1, m.ratio)*10) / 10)})
			}
			bv["Track"], bv["Metrics"] = num(track), metrics
		case "general-stats":
			rank := Rank(*stats)
			color := "9ca3af"
			switch {
			case rank == "S":
				color = "fbbf24"
			case strings.HasPrefix(rank, "A"):
				color = "34d399"
			case strings.HasPrefix(rank, "B"):
				color = "60a5fa"
			}
			var rows []map[string]any
			for j, st := range []struct {
				label string
				value int
				icon  string
			}{{"Total Stars", stats.TotalStars, "star"}, {"Contributions (1y)", activity.Total, "activity"},
				{"Total Commits", stats.TotalCommits, "commit"}, {"Total PRs", stats.TotalPRs, "pr"}, {"Total Issues", stats.TotalIssues, "issue"}} {
				rows = append(rows, map[string]any{"Label": st.label, "Value": thousands(st.value), "Icon": st.icon, "Y": 64 + j*27})
			}
			bv["Stats"], bv["Rank"], bv["RankColor"], bv["ValueX"], bv["RankX"] = rows, rank, color, num(b.w-130), num(b.w-62)
		case "languages":
			bar := b.w - 40
			column := bar / 2
			var segments, items []map[string]any
			offset := 0.0
			for j, lang := range langs {
				segment := math.Round(bar*lang.Percentage) / 100
				segments = append(segments, map[string]any{"X": num(offset), "W": num(segment), "Color": lang.Color})
				offset += segment
				items = append(items, map[string]any{"X": num(20 + float64(j%2)*column), "Y": 86 + j/2*26, "Name": lang.Name,
					"Color": lang.Color, "Pct": fmt.Sprintf("%.1f", lang.Percentage), "PctX": num(column - 16)})
			}
			bv["Bar"], bv["Segments"], bv["Languages"] = num(bar), segments, items
		case "monthly-chart":
			bv["Chart"] = chart(v.theme, activity.Monthly, b.w, 52, 2, false)
		case "activity-graph":
			if d := activity.Daily; len(d) > 0 {
				bv["Range"] = day(d[0].Date, "Jan 2") + " – " + day(d[len(d)-1].Date, "Jan 2, 2006")
			}
			bv["Chart"] = chart(v.theme, activity.Daily, b.w, 62, 5, true)
		}
		cards = append(cards, bv)
	}
	data["Blocks"] = cards
	return render("metrics.svg", data)
}
