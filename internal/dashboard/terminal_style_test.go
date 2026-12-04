// SPDX-License-Identifier: AGPL-3.0-or-later

package dashboard

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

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
		Pages:    []pageLink{{"home", "Dashboard"}, {"work", "A wide name " + strings.Repeat("界", 40)}},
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

func TestTerminalWeatherCardRendersConditionsAndDailyRange(t *testing.T) {
	widget := widgetData{Title: "Weather", Data: weatherData{
		Place: "Example", Units: "fahrenheit", forecast: forecast{
			Temperature: 61, Code: 0,
			Days: []forecastDay{{Date: "2026-12-04", High: 64, Low: 50, Code: 63}},
		},
	}}
	wide := ansi.Strip(strings.Join((terminalStyle{width: 48, color: true}).card(widget), "\n"))
	for _, want := range []string{"Example", "61°F  Clear", "- O -", "Fri", "50° /  64°  Rain"} {
		if !strings.Contains(wide, want) {
			t.Errorf("weather card is missing %q", want)
		}
	}
	narrow := ansi.Strip(strings.Join((terminalStyle{width: 20, color: true}).card(widget), "\n"))
	if strings.Contains(narrow, "- O -") || !strings.Contains(narrow, "61°F  Clear") {
		t.Fatalf("compact weather output is unreadable: %q", narrow)
	}
}
