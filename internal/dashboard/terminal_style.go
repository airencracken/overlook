// SPDX-License-Identifier: AGPL-3.0-or-later

package dashboard

import (
	"fmt"
	"io/fs"
	"strings"
	"time"

	"charm.land/lipgloss/v2"
	"github.com/airencracken/comfylib/ui"
	"github.com/charmbracelet/x/ansi"
)

type terminalStyle struct {
	width          int
	color          bool
	palette, theme string
}

type terminalColors struct {
	text, raised, border, accent, accentText, muted string
}

var terminalPalettes = readTerminalPalettes()

// Read the fixed light-dark() tokens shipped by Comfylib. This keeps the RGB
// colors on the terminal aligned with the same palette in the browser.
func readTerminalPalettes() map[ui.Palette][2]terminalColors {
	css, _ := fs.ReadFile(ui.Assets(), "palettes.css")
	palettes := make(map[ui.Palette][2]terminalColors)
	for _, palette := range ui.Palettes() {
		_, after, _ := strings.Cut(string(css), fmt.Sprintf(":root[data-palette=%q] {", palette))
		block, _, _ := strings.Cut(after, "}")
		variants := [2]terminalColors{}
		for _, token := range []struct {
			name string
			set  func(*terminalColors, string)
		}{
			{"text", func(c *terminalColors, v string) { c.text = v }},
			{"raised", func(c *terminalColors, v string) { c.raised = v }},
			{"control-border", func(c *terminalColors, v string) { c.border = v }},
			{"accent", func(c *terminalColors, v string) { c.accent = v }},
			{"accent-text", func(c *terminalColors, v string) { c.accentText = v }},
			{"muted", func(c *terminalColors, v string) { c.muted = v }},
		} {
			_, colors, _ := strings.Cut(block, "--comfy-"+token.name+": light-dark(")
			pair, _, _ := strings.Cut(colors, ")")
			light, dark, _ := strings.Cut(pair, ",")
			token.set(&variants[0], strings.TrimSpace(light))
			token.set(&variants[1], strings.TrimSpace(dark))
		}
		palettes[palette] = variants
	}
	return palettes
}

func (style terminalStyle) colors() terminalColors {
	variants := terminalPalettes[ui.SiteDefault(style.palette, ui.Sage)]
	if style.theme == "light" {
		return variants[0]
	}
	return variants[1]
}

func (style terminalStyle) title(text string) string {
	wrapped := ansi.Hardwrap(terminalText(text, false), style.width, true)
	if !style.color {
		return wrapped
	}
	return lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color(style.colors().accent)).Render(wrapped)
}

func (style terminalStyle) widgetBody(widget widgetData, width int, afterHighlight string) string {
	date, ok := widget.Data.(dateData)
	if !style.color || !ok || date.DaysRemaining != nil || widget.Error != "" || width < len("Today  00 UTC") {
		return widgetText(widget)
	}
	colors := style.colors()
	highlight := lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color(colors.accentText)).Background(lipgloss.Color(colors.accent))
	return calendarLines(date.Today, width, func(day string) string {
		return highlight.Render(day) + afterHighlight
	})
}

func padTerminal(text string, width int) string {
	return text + strings.Repeat(" ", max(0, width-ansi.StringWidth(text)))
}

func (style terminalStyle) card(widget widgetData) []string {
	colors := style.colors()
	edge := lipgloss.NewStyle().Foreground(lipgloss.Color(colors.border))
	heading := lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color(colors.accent)).Background(lipgloss.Color(colors.raised))
	body := ansi.Style{}.ForegroundColor(lipgloss.Color(colors.text)).BackgroundColor(lipgloss.Color(colors.raised))
	side := edge.Render("│")
	rail := strings.Repeat("─", style.width-2)
	contentWidth := style.width - 4
	lines := []string{edge.Render("╭" + rail + "╮")}
	for _, line := range strings.Split(ansi.Hardwrap(terminalText(widget.Title, false), contentWidth, true), "\n") {
		lines = append(lines, side+heading.Render(" "+padTerminal(line, contentWidth)+" ")+side)
	}
	lines = append(lines, edge.Render("├"+rail+"┤"))
	// The highlighted day resets its colors, so restore the card colors for the rest of the row.
	text := style.widgetBody(widget, contentWidth, body.String())
	if weather, ok := widget.Data.(weatherData); ok && widget.Error == "" {
		text = terminalText(weatherCardText(weather, contentWidth), true)
	}
	for _, line := range strings.Split(ansi.Hardwrap(text, contentWidth, true), "\n") {
		lines = append(lines, side+body.Styled(" "+padTerminal(line, contentWidth)+" ")+side)
	}
	return append(lines, edge.Render("╰"+rail+"╯"))
}

func weatherCardText(weather weatherData, width int) string {
	unit := "C"
	if weather.Units == "fahrenheit" {
		unit = "F"
	}
	condition := weatherCondition(weather.Code)
	current := fmt.Sprintf("%.0f°%s  %s", weather.Temperature, unit, condition)
	var out strings.Builder
	if width >= 28 {
		glyph := weatherGlyph(condition)
		readings := []string{weather.Place, current}
		for i, line := range readings {
			for j, segment := range strings.Split(ansi.Hardwrap(terminalText(line, false), width-9, true), "\n") {
				prefix := glyph[i]
				if j > 0 {
					prefix = ""
				}
				fmt.Fprintln(&out, padTerminal(prefix, 9)+segment)
			}
		}
		fmt.Fprintln(&out, glyph[2])
	} else {
		fmt.Fprintln(&out, weather.Place)
		fmt.Fprintln(&out, current)
	}
	if len(weather.Days) > 0 {
		out.WriteByte('\n')
	}
	for _, day := range weather.Days {
		label := day.Date
		if date, err := time.Parse(time.DateOnly, day.Date); err == nil {
			label = date.Format("Mon")
		}
		fmt.Fprintf(&out, "%s  %3.0f° / %3.0f°  %s\n", label, day.Low, day.High, weatherCondition(day.Code))
	}
	if weather.Warning != "" {
		fmt.Fprintf(&out, "\nCached %s\n%s", weather.UpdatedAt.UTC().Format(time.RFC3339), weather.Warning)
	}
	return strings.TrimRight(out.String(), "\n")
}

func weatherGlyph(condition string) [3]string {
	switch condition {
	case "Clear":
		return [3]string{" \\ | /", " - O -", " / | \\"}
	case "Rain", "Drizzle", "Showers":
		return [3]string{"  .--.", " (____)", "  ' ' '"}
	case "Snow", "Snow showers":
		return [3]string{"  .--.", " (____)", "  * * *"}
	case "Fog":
		return [3]string{"  ---", " ------", "   ---"}
	case "Thunderstorms":
		return [3]string{"  .--.", " (____)", "   /-"}
	default:
		return [3]string{"   .--.", " .(   )", "(_____)"}
	}
}

func (style terminalStyle) gridPage(page pageData) string {
	const gap, minCard = 2, 24
	columns := min(max(1, page.columns), max(1, (style.width+gap)/(minCard+gap)))
	cellWidth := (style.width - (columns-1)*gap) / columns
	remainder := (style.width - (columns-1)*gap) % columns

	var out strings.Builder
	colors := style.colors()
	banner := lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color(colors.accentText)).Background(lipgloss.Color(colors.accent))
	header := "Overlook  ·  " + terminalText(page.Title, false)
	for _, line := range strings.Split(ansi.Hardwrap(header, style.width-4, true), "\n") {
		fmt.Fprintln(&out, banner.Render("  "+padTerminal(line, style.width-4)+"  "))
	}
	if len(page.Widgets) == 0 {
		fmt.Fprintln(&out, "\nThis page has no widgets.")
	}

	var row [][]string
	var widths []int
	used := 0
	writeRow := func() {
		height := 0
		for _, card := range row {
			height = max(height, len(card))
		}
		if height == 0 {
			return
		}
		out.WriteByte('\n')
		for line := range height {
			for i, card := range row {
				if i != 0 {
					out.WriteString("  ")
				}
				if line < len(card) {
					out.WriteString(card[line])
				} else if i+1 < len(row) {
					out.WriteString(strings.Repeat(" ", widths[i]))
				}
			}
			out.WriteByte('\n')
		}
		row, widths, used = row[:0], widths[:0], 0
	}
	for _, widget := range page.Widgets {
		span := 1
		if widget.wide {
			span = min(2, columns)
		}
		if used+span > columns {
			writeRow()
		}
		cardStyle := style
		cardStyle.width = cellWidth*span + (span-1)*gap + min(remainder, used+span) - min(remainder, used)
		row = append(row, cardStyle.card(widget))
		widths = append(widths, cardStyle.width)
		used += span
	}
	writeRow()
	if len(page.Pages) > 1 {
		muted := lipgloss.NewStyle().Foreground(lipgloss.Color(colors.muted))
		fmt.Fprintln(&out, "\n"+muted.Render("Pages"))
		for _, p := range page.Pages {
			prefix := "  "
			if p.ID == page.ID {
				prefix = "> "
			}
			label := prefix + terminalText(p.Title, false) + " (" + p.ID + ")"
			fmt.Fprintln(&out, muted.Render(ansi.Hardwrap(label, style.width, true)))
		}
	}
	return out.String()
}
