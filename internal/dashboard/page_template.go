// SPDX-License-Identifier: AGPL-3.0-or-later

package dashboard

import "net/http"

type templateWidget struct {
	Kind string `json:"kind"`
	Wide bool   `json:"wide,omitempty"`
}

type pageTemplate struct {
	Version int              `json:"version"`
	Columns int              `json:"columns"`
	Widgets []templateWidget `json:"widgets"`
}

func sharePageTemplate(p Page) pageTemplate {
	t := pageTemplate{Version: 1, Columns: p.Columns, Widgets: make([]templateWidget, 0, len(p.Widgets))}
	for _, w := range p.Widgets {
		t.Widgets = append(t.Widgets, templateWidget{Kind: w.Kind, Wide: w.Wide})
	}
	return t
}

func (s *Service) exportPageTemplate(w http.ResponseWriter, r *http.Request) {
	for _, page := range currentViewer(r).Store.current().Pages {
		if page.ID == r.PathValue("page") {
			w.Header().Set("Content-Disposition", `attachment; filename="overlook-page.json"`)
			sendJSON(w, http.StatusOK, sharePageTemplate(page))
			return
		}
	}
	sendJSON(w, http.StatusNotFound, map[string]string{"error": "Dashboard page not found."})
}

func widgetCanAwaitSetup(kind string) bool {
	switch kind {
	case "feed", "headlines", "tidings", "imvault", "folkweave", "songstead", "witmoot", "photo", "countdown", "weather", "map", "route", "task-list":
		return true
	}
	return false
}
