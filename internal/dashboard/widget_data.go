// SPDX-License-Identifier: AGPL-3.0-or-later

package dashboard

import (
	"context"
	"math"
	"net/http"
	"time"
)

type widgetData struct {
	ID    string `json:"id"`
	Kind  string `json:"kind"`
	Title string `json:"title"`
	Data  any    `json:"data,omitempty"`
	Error string `json:"error,omitempty"`
	// Changed shows who last edited a shared page widget, and when.
	Changed *widgetChange `json:"changed,omitempty"`
	status  int
	wide    bool
}

type weatherData struct {
	Place string `json:"place"`
	Units string `json:"units"`
	forecast
}

type clockReading struct {
	Zone string    `json:"zone"`
	Time time.Time `json:"time"`
}

type clockData struct {
	Format string         `json:"format"`
	Clocks []clockReading `json:"clocks"`
}

type noteData struct {
	Text string `json:"text"`
}

type dateData struct {
	Today         string `json:"today"`
	Date          string `json:"date,omitempty"`
	DaysRemaining *int   `json:"daysRemaining,omitempty"`
}

type placeData struct {
	Place  *Place `json:"place"`
	Origin *Place `json:"origin,omitempty"`
	Mode   string `json:"mode,omitempty"`
}

// readWidget takes a snapshot already selected for the authenticated viewer.
// Web JSON, static output, and the SSH dashboard share these provider calls.
func (s *Service) readWidget(ctx context.Context, v viewer, d Dashboard, page Page, widget Widget, now time.Time) widgetData {
	result := widgetData{ID: widget.ID, Kind: widget.Kind, Title: widget.Title, Changed: widget.changed, status: http.StatusOK, wide: widget.Wide}
	if page.shared && !sharedWidgetKind(widget.Kind) {
		// Shared widgets never read one account's private connectors.
		result.status, result.Error = http.StatusForbidden, "This widget stays on personal pages."
		return result
	}
	if widget.NeedsSetup {
		result.status, result.Error = http.StatusUnprocessableEntity, "Open this widget in the dashboard to set it up."
		return result
	}
	widget = pageWidget(page, widget)
	if widget.UsePagePlace && widget.Place == nil {
		result.status, result.Error = http.StatusUnprocessableEntity, "Choose a location in Page settings."
		return result
	}
	if widget.Kind == "map" && math.Abs(widget.Place.Latitude) > 85 {
		result.status, result.Error = http.StatusUnprocessableEntity, "Choose a map latitude between -85 and 85."
		return result
	}
	switch widget.Kind {
	case "weather":
		provider := s.connectors.provider(d.Providers.Weather)
		if provider.ForecastURL == "" {
			result.status, result.Error = http.StatusServiceUnavailable, "Choose an available weather provider in Settings."
			break
		}
		data, err := s.connectors.weather(ctx, provider, *widget.Place, widget.Units)
		if err != nil {
			result.status, result.Error = forecastFailure(provider.Name, err)
			break
		}
		result.Data = weatherData{widget.Place.Label, widget.Units, data}
	case "feed":
		result.Data = s.feeds.read(ctx, widget.FeedURL)
	case "headlines":
		result.Data = s.feeds.headlines(ctx, widget.Links, widget.Limit)
	case "tidings":
		result.Data, result.status, result.Error = s.readTidings(ctx, v, widget)
	case "imvault":
		result.Data, result.status, result.Error = s.readImvault(ctx, v, widget)
	case "folkweave":
		result.Data, result.status, result.Error = s.readFolkweave(ctx, v, widget)
	case "songstead":
		result.Data, result.status, result.Error = s.readSongstead(ctx, v, widget)
	case "witmoot":
		result.Data, result.status, result.Error = s.readWitmoot(ctx, v, widget)
	case "agenda":
		result.Data = s.readUpcomingDates(ctx, v, widget, now)
	case "timer":
		result.Data = readTimer(*widget.Timer, now)
	case "photo":
		result.Data = *widget.Photo
	case "task-list":
		result.Data, result.status, result.Error = s.readTasks(v, widget.Provider)
	case "links":
		result.Data = append([]Link{}, widget.Links...)
	case "notes":
		result.Data = noteData{widget.Text}
	case "tasks":
		result.Data = append([]Task{}, widget.Tasks...)
	case "clock":
		result.Data = readClocks(widget, now)
	case "calendar":
		result.Data = dateData{Today: pageDay(page, now).Format(time.DateOnly)}
	case "countdown":
		today := pageDay(page, now)
		date, _ := time.Parse(time.DateOnly, widget.Date)
		days := int((date.Unix() - today.Unix()) / 86400)
		result.Data = dateData{Today: today.Format(time.DateOnly), Date: widget.Date, DaysRemaining: &days}
	case "map", "route":
		result.Data = placeData{Place: widget.Place, Origin: widget.Origin, Mode: widget.Mode}
	case "app-health":
		data, err := s.apps().health.read(ctx)
		if err != nil {
			result.status, result.Error = http.StatusServiceUnavailable, "The app health check is still running. Try again shortly."
			break
		}
		result.Data = data
	case "apps":
		links := make([]Link, 0, len(s.apps().apps))
		for _, app := range s.apps().apps {
			links = append(links, Link{app.Name(), app.URL})
		}
		result.Data = links
	}
	return result
}

func readClocks(widget Widget, now time.Time) clockData {
	zones := widget.Zones
	if len(zones) == 0 {
		zone := widget.TimeZone
		if zone == "" {
			zone = "local"
		}
		zones = []string{zone}
	}
	data := clockData{Format: widget.TimeFormat, Clocks: make([]clockReading, 0, len(zones))}
	for _, zone := range zones {
		if zone == "local" {
			zone = "UTC"
		}
		if location, err := time.LoadLocation(zone); err == nil {
			data.Clocks = append(data.Clocks, clockReading{Zone: zone, Time: now.In(location)})
		}
	}
	return data
}

func (s *Service) readTasks(v viewer, id string) (any, int, string) {
	for _, source := range s.allowedTaskSources(v) {
		if source.ID == id {
			tasks, err := source.tasks()
			if err != nil {
				return nil, http.StatusServiceUnavailable, "The task export is unavailable. Try refreshing after it updates."
			}
			return tasks, http.StatusOK, ""
		}
	}
	return nil, http.StatusNotFound, "This task list’s source is unavailable."
}

func (s *Service) widgetJSON(w http.ResponseWriter, r *http.Request, kind string) {
	v := currentViewer(r)
	d := s.viewDashboard(v)
	page, widget, ok := viewWidget(d, r.PathValue("id"), kind)
	if !ok {
		message := map[string]string{
			"weather": "Weather widget not found", "feed": "Feed widget not found",
			"task-list": "This task list’s source is unavailable.", "headlines": "Headlines widget not found",
			"agenda": "Upcoming dates widget not found", "tidings": "Tidings widget not found",
			"app-health": "App health widget not found", "imvault": "Imvault widget not found",
			"folkweave": "Folkweave widget not found", "songstead": "Songstead widget not found",
			"witmoot": "Witmoot widget not found",
		}
		sendJSON(w, http.StatusNotFound, map[string]string{"error": message[kind]})
		return
	}
	result := s.readWidget(r.Context(), v, d, page, widget, time.Now())
	if result.Error != "" {
		sendJSON(w, result.status, map[string]string{"error": result.Error})
		return
	}
	if weather, ok := result.Data.(weatherData); ok {
		result.Data = weather.forecast
	}
	sendJSON(w, http.StatusOK, result.Data)
}
