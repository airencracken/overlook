// SPDX-License-Identifier: AGPL-3.0-or-later

package dashboard

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

func TestTerminalANSIUsesSavedThemePaletteAndColumns(t *testing.T) {
	store := terminalStore(t, "private notes")
	d := store.Snapshot()
	d.Palette, d.Theme = "slate", "light"
	d.Pages[0].Columns = 3
	d.Pages[0].Widgets[1].Wide = true
	if _, err := store.Save(d); err != nil {
		t.Fatal(err)
	}
	handler := NewService(store, Config{})
	request := httptest.NewRequest(http.MethodGet, "http://localhost:8086/terminal?width=80", nil)
	request.Header.Set("User-Agent", "curl/8.0")
	result := httptest.NewRecorder()
	handler.ServeHTTP(result, request)
	body := result.Body.String()
	if result.Code != 200 || !strings.Contains(body, "48;2;36;94;182") || !strings.Contains(body, "38;2;36;94;182") {
		t.Fatalf("ANSI output did not use the Slate light accent: %d, %q", result.Code, body)
	}
	for _, line := range strings.Split(ansi.Strip(body), "\n") {
		if strings.Contains(line, "Quick links") {
			if !strings.Contains(line, "Notes") || strings.Contains(line, "Clock") || ansi.StringWidth(line) != 80 {
				t.Fatalf("configured columns and wide notes did not share a row: %q", line)
			}
			return
		}
	}
	t.Fatal("Quick links card was absent")
}

func TestTerminalCardsFitNarrowAndWideScreensWithoutControlInjection(t *testing.T) {
	d := pageData{
		pageLink: pageLink{ID: "home", Title: "Dashboard\x1b[2J"},
		Pages:    []pageLink{{ID: "home", Title: "Dashboard"}, {ID: "work", Title: "A wide name " + strings.Repeat("界", 40)}},
		columns:  4,
		Widgets: []widgetData{
			{Title: "First", Data: noteData{strings.Repeat("界xyz", 40) + "\x1b]52;c;blocked\a"}},
			{Title: "Second", Data: noteData{"visible"}},
			{Title: "Wide", Data: noteData{"line one\nline two"}, wide: true},
		},
	}
	for _, width := range []int{20, 39, 80, 103, 120, 240} {
		style := terminalStyle{width: width, color: true, theme: "dark", palette: "sage"}
		ansiPage := style.page(d)
		if !strings.Contains(ansiPage, "48;2;174;201;156") || strings.Contains(ansiPage, "\x1b[2J") || strings.Contains(ansiPage, "blocked") {
			t.Fatalf("wrong colors or unsafe controls at width %d", width)
		}
		for _, line := range strings.Split(ansiPage, "\n") {
			if ansi.StringWidth(line) > width {
				t.Fatalf("line wider than %d columns: %q", width, line)
			}
			if width == 20 && strings.Contains(line, "First") && strings.Contains(line, "Second") {
				t.Fatal("narrow terminal did not use a single column")
			}
		}
	}
}

func TestTerminalWeatherKeepsWeekdaysAndDaylightReadable(t *testing.T) {
	widget := widgetData{Title: "Weather", Data: weatherData{
		Place: "Example", Units: "fahrenheit", forecast: forecast{
			Temperature: 61, Code: 0,
			Days: []forecastDay{
				{Date: "2026-12-04", High: 64, Low: 50, Code: 95, Sunrise: "07:01", Sunset: "16:49"},
				{Date: "2026-12-05", High: 62, Low: 49, Code: 63, Sunset: "16:51"},
			},
		},
	}}
	wide := ansi.Strip(strings.Join((terminalStyle{width: 48, color: true}).card(widget), "\n"))
	for _, want := range []string{"Example", "61°F  Clear", "- O -", "Fri  50° / 64°  Thunderstorms", "Sunrise 07:01  Sunset 16:49"} {
		if !strings.Contains(wide, want) {
			t.Errorf("weather card is missing %q", want)
		}
	}
	for _, output := range []string{
		strings.Join((terminalStyle{width: 20, color: true}).card(widget), "\n"),
		(terminalStyle{width: 20}).widget(widget),
	} {
		plain := ansi.Strip(output)
		for _, want := range []string{"Fri  50", "Sat  49", "Thunderstorms", "Sunrise 07:01", "Sunset 16:49", "Sunset 16:51"} {
			if !strings.Contains(plain, want) {
				t.Errorf("compact forecast split or omitted %q: %q", want, plain)
			}
		}
		if strings.Contains(plain, "- O -") || strings.Count(plain, "Sunrise") != 1 {
			t.Errorf("compact forecast had a glyph or an invented time: %q", plain)
		}
		for _, line := range strings.Split(output, "\n") {
			if ansi.StringWidth(line) > 20 {
				t.Errorf("forecast exceeds 20 columns: %q", line)
			}
		}
	}
}

func TestTerminalCalendarHighlightsOnlyToday(t *testing.T) {
	for _, tc := range []struct {
		palette, theme, today, previous, cell, background string
	}{
		{"slate", "light", "2024-02-09", " 8 ", " 9", "48;2;36;94;182"},
		{"sage", "dark", "2024-02-29", "28 ", "29", "48;2;174;201;156"},
	} {
		t.Run(tc.theme, func(t *testing.T) {
			widget := widgetData{Title: "Calendar", Data: dateData{Today: tc.today}}
			style := terminalStyle{width: 30, color: true, palette: tc.palette, theme: tc.theme}
			highlight := regexp.MustCompile(`\x1b\[[0-9;]*` + tc.background + `m` + tc.cell + `\x1b\[m`)
			for _, output := range []string{strings.Join(style.card(widget), "\n"), style.widget(widget)} {
				cell := highlight.FindString(output)
				if strings.Count(output, tc.background) != 1 || cell == "" || !strings.Contains(output, tc.previous+cell) {
					t.Errorf("expected a single highlighted cell for %s: %q", tc.today, output)
				}
				for _, line := range strings.Split(output, "\n") {
					if ansi.StringWidth(line) > style.width {
						t.Errorf("calendar exceeds %d columns: %q", style.width, line)
					}
				}
			}
			colors := style.colors()
			bodyColor := ansi.Style{}.ForegroundColor(lipgloss.Color(colors.text)).BackgroundColor(lipgloss.Color(colors.raised)).String()
			card := strings.Join(style.card(widget), "\n")
			if cell := highlight.FindString(card); cell == "" || !strings.Contains(card, cell+bodyColor) {
				t.Error("calendar did not restore the card colors after the highlighted cell")
			}

			style.width = 20
			compact := strings.Join(style.card(widget), "\n")
			if !highlight.MatchString(compact) || !strings.Contains(ansi.Strip(compact), "Today  "+tc.cell+" UTC") {
				t.Errorf("narrow calendar lost today's highlight: %q", compact)
			}

			style.width, style.color = 30, false
			plain := style.widget(widget)
			if strings.ContainsRune(plain, '\x1b') || !strings.Contains(plain, "Today  "+tc.today+" UTC") {
				t.Errorf("unexpected monochrome output: %q", plain)
			}
			style.color = true
			if colored := ansi.Strip(style.widget(widget)); colored != plain {
				t.Errorf("highlighting changed the dates or layout: %q", colored)
			}
		})
	}
}

func TestTerminalCalendarInvalidDate(t *testing.T) {
	style := terminalStyle{width: 40, color: true}
	widget := widgetData{Title: "Calendar", Data: dateData{Today: "2024-02-30\x1b[2J"}}
	body := style.widgetBody(widget, style.width, "")
	if body != "Calendar date unavailable." {
		t.Errorf("invalid date reached the terminal: %q", body)
	}
}

func TestTerminalCalendarWidgetFormats(t *testing.T) {
	store := terminalStore(t, "notes")
	d := store.Snapshot()
	d.Palette, d.Theme = "slate", "light"
	d.Pages[0].Widgets = []Widget{{ID: "month", Kind: "calendar", Title: "Calendar"}}
	if _, err := store.Save(d); err != nil {
		t.Fatal(err)
	}
	service := NewService(store, Config{})
	request := func(path string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, "http://localhost:8086"+path, nil)
		result := httptest.NewRecorder()
		service.ServeHTTP(result, req)
		return result
	}
	highlight := regexp.MustCompile(`\x1b\[[0-9;]*48;2;36;94;182m[ 0-9][0-9]\x1b\[m`)
	for _, path := range []string{"/terminal?format=ansi", "/terminal/widgets/month?format=ansi&width=20"} {
		result := request(path)
		if result.Code != http.StatusOK || !highlight.Match(result.Body.Bytes()) {
			t.Errorf("%s did not return the calendar in the saved colors: %d %q", path, result.Code, result.Body)
		}
	}
	text := request("/terminal/widgets/month?format=text")
	if text.Code != http.StatusOK || strings.ContainsRune(text.Body.String(), '\x1b') || !strings.Contains(text.Body.String(), calendarWeek) {
		t.Errorf("unexpected plain calendar: %d %q", text.Code, text.Body)
	}
	result := request("/terminal/widgets/month?format=json")
	var widget struct {
		ID   string   `json:"id"`
		Data dateData `json:"data"`
	}
	if result.Code != http.StatusOK || result.Header().Get("Content-Type") != "application/json" ||
		json.Unmarshal(result.Body.Bytes(), &widget) != nil || widget.ID != "month" || widget.Data.Date != "" || widget.Data.DaysRemaining != nil {
		t.Fatalf("unexpected calendar JSON: %d %q", result.Code, result.Body)
	}
	if _, err := time.Parse(time.DateOnly, widget.Data.Today); err != nil {
		t.Errorf("calendar JSON today is not an ISO date: %q", widget.Data.Today)
	}
}
