// SPDX-License-Identifier: AGPL-3.0-or-later

package dashboard

import "time"

func validPageTimeZone(zone string) bool {
	if zone == "Local" || zone == "local" || !textOK(zone, 80, false, false) {
		return false
	}
	_, err := time.LoadLocation(zone)
	return err == nil
}

// Resolve defaults on a copy so explicit widget settings and the stored
// dashboard stay independent of the page currently being rendered.
func pageWidget(page Page, widget Widget) Widget {
	if widget.UsePagePlace {
		widget.Place = page.Place
	}
	if widget.TimeZone == "" && len(widget.Zones) == 0 && (widget.Kind == "clock" || widget.Kind == "agenda") {
		widget.TimeZone = page.TimeZone
	}
	return widget
}

func pageDay(page Page, now time.Time) time.Time {
	zone, err := time.LoadLocation(page.TimeZone)
	if err != nil {
		zone = time.UTC
	}
	year, month, day := now.In(zone).Date()
	return time.Date(year, month, day, 0, 0, 0, 0, time.UTC)
}
