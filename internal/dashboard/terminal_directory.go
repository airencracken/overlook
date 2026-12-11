// SPDX-License-Identifier: AGPL-3.0-or-later

package dashboard

import (
	"bytes"
	"fmt"

	"github.com/charmbracelet/x/ansi"
)

// Keep configuration, content and provider credentials out of discovery.
// Use the viewer's page order, including the shared page when available.
type directoryWidget struct {
	ID    string `json:"id"`
	Kind  string `json:"kind"`
	Title string `json:"title"`
}

type directoryPage struct {
	pageLink
	Widgets []directoryWidget `json:"widgets"`
}

type directory struct {
	Pages []directoryPage `json:"pages"`
}

func terminalDirectory(d Dashboard) directory {
	index := directory{Pages: make([]directoryPage, 0, len(d.Pages))}
	for _, p := range d.Pages {
		page := directoryPage{pageLink: pageLink{p.ID, p.Name, p.shared}, Widgets: make([]directoryWidget, 0, len(p.Widgets))}
		for _, w := range p.Widgets {
			page.Widgets = append(page.Widgets, directoryWidget{w.ID, w.Kind, w.Title})
		}
		index.Pages = append(index.Pages, page)
	}
	return index
}

func (style terminalStyle) writeDirectory(out *bytes.Buffer, index directory) {
	for i, p := range index.Pages {
		if i > 0 {
			out.WriteByte('\n')
		}
		fmt.Fprintln(out, style.title(pageLabel(p.pageLink)))
		if len(p.Widgets) == 0 {
			fmt.Fprintln(out, "  No widgets.")
		}
		for _, w := range p.Widgets {
			line := fmt.Sprintf("  %s  %s [%s]", w.ID, terminalText(w.Title, false), w.Kind)
			fmt.Fprintln(out, ansi.Hardwrap(line, style.width, true))
		}
	}
}
