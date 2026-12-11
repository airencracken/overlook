// SPDX-License-Identifier: AGPL-3.0-or-later

package dashboard

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf16"

	"github.com/charmbracelet/x/ansi"
	"golang.org/x/sync/errgroup"
)

type pageLink struct {
	ID     string `json:"id"`
	Title  string `json:"title"`
	Shared bool   `json:"shared,omitempty"`
}

type pageData struct {
	pageLink
	Pages   []pageLink   `json:"pages"`
	Widgets []widgetData `json:"widgets"`
	columns int
}

func findPage(d Dashboard, id string) (Page, bool) {
	for _, page := range d.Pages {
		if id == "" || id == page.ID {
			return page, true
		}
	}
	return Page{}, false
}

func (s *Service) readPage(ctx context.Context, v viewer, d Dashboard, page Page) pageData {
	result := pageData{
		pageLink: pageLink{page.ID, page.Name, page.shared},
		Widgets:  make([]widgetData, len(page.Widgets)),
		Pages:    make([]pageLink, 0, len(d.Pages)),
		columns:  page.Columns,
	}
	for _, p := range d.Pages {
		result.Pages = append(result.Pages, pageLink{p.ID, p.Name, p.shared})
	}
	now := time.Now()
	var fetches errgroup.Group
	fetches.SetLimit(4)
	for i, widget := range page.Widgets {
		fetches.Go(func() error {
			result.Widgets[i] = s.readWidget(ctx, v, d, page, widget, now)
			return nil
		})
	}
	_ = fetches.Wait()
	return result
}

// Plain text and ANSI both strip publisher-supplied escapes and control
// characters. Only the renderer contributes terminal escape sequences.
func terminalText(value string, multiline bool) string {
	return strings.Map(func(r rune) rune {
		switch r {
		case '\n':
			if multiline {
				return r
			}
			return ' '
		case '\t', '\r', '\u2028', '\u2029':
			return ' '
		}
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			return -1
		}
		return r
	}, ansi.Strip(value))
}

func widgetText(widget widgetData, width int) string {
	body := strings.TrimSpace(terminalText(widgetLines(widget, width), true))
	if body == "" {
		body = "No content."
	}
	return body + changedLine(widget)
}

func (style terminalStyle) widget(widget widgetData) string {
	body := style.widgetBody(widget, style.width, "")
	return style.title(widget.Title) + "\n" + ansi.Hardwrap(body, style.width, true)
}

func (style terminalStyle) page(data pageData) string {
	if style.color {
		return style.gridPage(data)
	}
	var out strings.Builder
	fmt.Fprintln(&out, style.title(data.Title))
	for _, widget := range data.Widgets {
		fmt.Fprintf(&out, "\n%s\n", style.widget(widget))
	}
	fmt.Fprintln(&out, "\nPages:")
	for _, page := range data.Pages {
		fmt.Fprintln(&out, ansi.Hardwrap("  "+pageLabel(page), style.width, true))
	}
	return out.String()
}

func pageLabel(page pageLink) string {
	if page.Shared {
		return terminalText(page.Title, false) + " (" + page.ID + ", for everyone signed in)"
	}
	return terminalText(page.Title, false) + " (" + page.ID + ")"
}

// changedLine is the quiet note under a shared widget.
func changedLine(widget widgetData) string {
	if widget.Changed == nil {
		return ""
	}
	return "\n\nChanged by " + terminalText(widget.Changed.By, false) + " on " + widget.Changed.At.UTC().Format("2006-01-02 15:04") + " UTC"
}

func widgetLines(widget widgetData, width int) string {
	if widget.Error != "" {
		return widget.Error
	}
	var b strings.Builder
	switch data := widget.Data.(type) {
	case weatherData:
		unit := "C"
		if data.Units == "fahrenheit" {
			unit = "F"
		}
		fmt.Fprintf(&b, "%s  %.0f %s  %s\n", data.Place, data.Temperature, unit, weatherCondition(data.Code))
		for _, day := range data.Days {
			writeForecastDay(&b, day, fmt.Sprintf("%.0f / %.0f %s", day.Low, day.High, unit), width)
		}
		if data.Warning != "" {
			fmt.Fprintf(&b, "Cached forecast from %s\n%s", data.UpdatedAt.UTC().Format(time.RFC3339), data.Warning)
		}
	case feedResult:
		if data.Error != "" {
			return data.Error
		}
		for _, headline := range data.Headlines {
			fmt.Fprintf(&b, "- %s\n  %s\n", terminalText(headline.Title, false), terminalText(headline.URL, false))
		}
	case headlinesData:
		for _, headline := range data.Headlines {
			fmt.Fprintf(&b, "- %s [%s]\n  %s\n", terminalText(headline.Title, false),
				terminalText(headline.Source, false), terminalText(headline.URL, false))
		}
		if len(data.Unavailable) > 0 {
			fmt.Fprintf(&b, "Unavailable: %s\n", terminalText(strings.Join(data.Unavailable, ", "), false))
		}
	case tidingsShelf:
		for _, story := range data.Stories {
			fmt.Fprintf(&b, "- %s [%s]\n  %s\n", terminalText(story.Title, false), terminalText(story.Source, false), terminalText(story.URL, false))
		}
		if len(data.Stories) == 0 {
			b.WriteString("No stories in this shelf.\n")
		}
		if data.More {
			b.WriteString("More in Tidings\n")
		}
		b.WriteString(terminalText(data.URL, false))
	case imvaultCover:
		return imvaultLines(data)
	case folkweaveTimeline:
		return folkweaveLines(data)
	case songsteadQueue:
		return songsteadLines(data)
	case witmootUnread:
		return witmootLines(data)
	case agendaData:
		fmt.Fprintf(&b, "Today  %s (%s)\n", data.Today, data.TimeZone)
		for _, event := range data.Events {
			datetime := event.Date
			if event.StartsAt != nil {
				datetime += " " + event.StartsAt.Format("15:04")
			}
			fmt.Fprintf(&b, "%s  %s", datetime, terminalText(event.Label, false))
			if event.Calendar != "" {
				fmt.Fprintf(&b, " [%s]", terminalText(event.Calendar, false))
			}
			b.WriteByte('\n')
		}
		if len(data.Events) == 0 {
			b.WriteString("No upcoming dates.\n")
		}
		for _, warning := range data.Warnings {
			fmt.Fprintln(&b, terminalText(warning, false))
		}
		if data.More {
			b.WriteString("Showing the first 40 dates.\n")
		}
	case timerData:
		state := "Ready"
		switch {
		case data.EndsAt == 0:
		case data.SecondsRemaining == 0:
			state = "Finished"
		default:
			state = "Running"
		}
		fmt.Fprintf(&b, "%s  %s", state, (time.Duration(data.SecondsRemaining) * time.Second).String())
	case Photo:
		fmt.Fprintf(&b, "%s\n%s", terminalText(data.Description, false), terminalText(data.ImageURL, false))
		if data.LinkURL != "" {
			fmt.Fprintf(&b, "\nOpen  %s", terminalText(data.LinkURL, false))
		}
	case []Link:
		for _, link := range data {
			fmt.Fprintf(&b, "- %s\n  %s\n", terminalText(link.Label, false), terminalText(link.URL, false))
		}
	case []externalTask:
		for _, task := range data {
			fmt.Fprintf(&b, "- %s", terminalText(task.Text, false))
			if task.Due != "" {
				fmt.Fprintf(&b, " (due %s)", terminalText(task.Due, false))
			}
			b.WriteByte('\n')
		}
	case []Task:
		for _, task := range data {
			check := " "
			if task.Done {
				check = "x"
			}
			fmt.Fprintf(&b, "[%s] %s\n", check, terminalText(task.Text, false))
		}
	case appHealthData:
		return appHealthLines(data)
	case noteData:
		return data.Text
	case clockData:
		layout := "2006-01-02 15:04"
		if data.Format == "12" {
			layout = "2006-01-02 3:04 PM"
		}
		for _, clock := range data.Clocks {
			fmt.Fprintf(&b, "%s  %s\n", clock.Zone, clock.Time.Format(layout))
		}
	case dateData:
		if data.DaysRemaining == nil {
			return calendarLines(data.Today, len(calendarWeek), nil)
		}
		fmt.Fprintf(&b, "Target date  %s\nToday        %s UTC\nDays until target  %d", data.Date, data.Today, *data.DaysRemaining)
	case placeData:
		if data.Origin != nil {
			fmt.Fprintf(&b, "From  %s (%.5f, %.5f)\n", data.Origin.Label, data.Origin.Latitude, data.Origin.Longitude)
			fmt.Fprintf(&b, "%s route\n", data.Mode)
		}
		if data.Place != nil {
			fmt.Fprintf(&b, "%s (%.5f, %.5f)", data.Place.Label, data.Place.Latitude, data.Place.Longitude)
		}
	}
	return b.String()
}

func writeForecastDay(out *strings.Builder, day forecastDay, temperatures string, width int) {
	label := day.Date
	if date, err := time.Parse(time.DateOnly, day.Date); err == nil {
		label = date.Format("Mon")
	}
	summary := label + "  " + temperatures
	condition := weatherCondition(day.Code)
	if ansi.StringWidth(summary)+2+len(condition) <= width {
		fmt.Fprintln(out, summary+"  "+condition)
	} else {
		fmt.Fprintln(out, summary)
		writeForecastDetail(out, condition, width)
	}
	var daylight []string
	if day.Sunrise != "" {
		daylight = append(daylight, "Sunrise "+day.Sunrise)
	}
	if day.Sunset != "" {
		daylight = append(daylight, "Sunset "+day.Sunset)
	}
	if len(daylight) == 0 {
		return
	}
	if line := strings.Join(daylight, "  "); len(line) <= width {
		writeForecastDetail(out, line, width)
	} else {
		for _, line := range daylight {
			writeForecastDetail(out, line, width)
		}
	}
}

func writeForecastDetail(out *strings.Builder, line string, width int) {
	if len(line)+2 <= width {
		out.WriteString("  ")
	}
	fmt.Fprintln(out, line)
}

const calendarWeek = "Su Mo Tu We Th Fr Sa"

func calendarLines(today string, width int, highlight func(string) string) string {
	date, err := time.Parse(time.DateOnly, today)
	if err != nil {
		return "Calendar date unavailable."
	}
	todayCell := fmt.Sprintf("%2d", date.Day())
	if highlight != nil {
		todayCell = highlight(todayCell)
	}
	if width < len(calendarWeek) {
		return fmt.Sprintf("%s\nToday  %s UTC", date.Format("January 2006"), todayCell)
	}
	first := time.Date(date.Year(), date.Month(), 1, 0, 0, 0, 0, time.UTC)
	last := first.AddDate(0, 1, -1).Day()
	var b strings.Builder
	fmt.Fprintf(&b, "%s\n%s\n", first.Format("January 2006"), calendarWeek)
	b.WriteString(strings.Repeat("   ", int(first.Weekday())))
	for day := 1; day <= last; day++ {
		if day == date.Day() {
			b.WriteString(todayCell)
		} else {
			fmt.Fprintf(&b, "%2d", day)
		}
		if (int(first.Weekday())+day)%7 == 0 || day == last {
			b.WriteByte('\n')
		} else {
			b.WriteByte(' ')
		}
	}
	fmt.Fprintf(&b, "Today  %s UTC", today)
	return b.String()
}

func weatherCondition(code int) string {
	switch {
	case code == 0:
		return "Clear"
	case code <= 3:
		return "Cloudy"
	case code <= 48:
		return "Fog"
	case code <= 57:
		return "Drizzle"
	case code <= 67:
		return "Rain"
	case code <= 77:
		return "Snow"
	case code <= 82:
		return "Showers"
	case code <= 86:
		return "Snow showers"
	default:
		return "Thunderstorms"
	}
}

func curlClient(r *http.Request) bool {
	agent := strings.ToLower(r.UserAgent())
	return strings.HasPrefix(agent, "curl/") || strings.HasPrefix(agent, "wget/") || strings.HasPrefix(agent, "httpie/")
}

func isTerminalRequest(r *http.Request) bool {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		return false
	}
	if r.URL.Path == "/terminal" || strings.HasPrefix(r.URL.Path, "/terminal/") {
		return true
	}
	if r.URL.Path != "/" {
		return false
	}
	return r.URL.Query().Has("format") || curlClient(r) && r.Header.Get("Accept") != "text/html"
}

func encodeTerminalJSON(out *bytes.Buffer, data any) error {
	raw, err := json.Marshal(data)
	if err != nil {
		return err
	}
	// JSON already escapes C0. Escape the remaining Unicode controls so a
	// terminal can display the JSON safely while decoders retain the data.
	for _, r := range string(raw) {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			if r <= 0xffff {
				fmt.Fprintf(out, "\\u%04x", r)
			} else {
				first, second := utf16.EncodeRune(r)
				fmt.Fprintf(out, "\\u%04x\\u%04x", first, second)
			}
		} else {
			out.WriteRune(r)
		}
	}
	out.WriteByte('\n')
	return nil
}

func (s *Service) terminalHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Vary", "User-Agent, Accept")
	q := r.URL.Query()
	format := q.Get("format")
	if !q.Has("format") {
		format = "text"
		switch strings.ToLower(strings.TrimSpace(r.Header.Get("Accept"))) {
		case "application/json":
			format = "json"
		case "text/plain":
		default:
			if curlClient(r) {
				format = "ansi"
			}
		}
	}
	if len(q["format"]) > 1 || format != "text" && format != "ansi" && format != "json" {
		http.Error(w, "Choose text, ansi, or json.", http.StatusBadRequest)
		return
	}
	width := 80
	if q.Has("width") {
		n, err := strconv.Atoi(q.Get("width"))
		if err != nil || n < 20 || n > 240 || len(q["width"]) != 1 {
			http.Error(w, "Choose a width between 20 and 240.", http.StatusBadRequest)
			return
		}
		width = n
	}
	v := currentViewer(r)
	d := s.viewDashboard(v)
	ctx, cancel := context.WithTimeout(r.Context(), 17*time.Second)
	defer cancel()
	style := terminalStyle{width: width, color: format == "ansi", palette: d.Palette, theme: d.Theme}
	var out bytes.Buffer
	var data any
	status := http.StatusOK
	if r.URL.Path == "/terminal/index" {
		index := terminalDirectory(d)
		data = index
		if format != "json" {
			style.writeDirectory(&out, index)
		}
	} else if id := r.PathValue("id"); id != "" {
		page, widget, exists := findWidget(d, id, "")
		if !exists {
			http.Error(w, "Widget not found.", http.StatusNotFound)
			return
		}
		result := s.readWidget(ctx, v, d, page, widget, time.Now())
		status, data = result.status, result
		if format != "json" {
			if style.color {
				fmt.Fprintln(&out, strings.Join(style.card(result), "\n"))
			} else {
				fmt.Fprintln(&out, style.widget(result))
			}
		}
	} else {
		page, exists := findPage(d, r.PathValue("page"))
		if !exists {
			http.Error(w, "Page not found.", http.StatusNotFound)
			return
		}
		result := s.readPage(ctx, v, d, page)
		data = result
		if format != "json" {
			out.WriteString(style.page(result))
		}
	}
	if format == "json" {
		if err := encodeTerminalJSON(&out, data); err != nil {
			http.Error(w, "The dashboard could not be encoded.", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
	} else {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	}
	w.Header().Set("Content-Length", strconv.Itoa(out.Len()))
	w.WriteHeader(status)
	if r.Method != http.MethodHead {
		_, _ = w.Write(out.Bytes())
	}
}
