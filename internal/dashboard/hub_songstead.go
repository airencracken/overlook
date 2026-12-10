// SPDX-License-Identifier: AGPL-3.0-or-later

package dashboard

import (
	"context"
	"fmt"
	"net/url"
	"strconv"
	"strings"
)

// The Songstead widget shows the start of the member's listening queue from
// GET /api/v1/queue. Song links lead to the music services Songstead names,
// so each one must be a plain HTTP or HTTPS address.

const songsteadMaxItems = 20

// Songstead stores song titles and artists of up to 500 characters, links of
// up to 4096 bytes, and names an unknown service by its host name, up to 253
// characters. Overlook accepts songs within those limits and cuts the text it
// shows.
const (
	songsteadTextMax        = 500
	songsteadLinkMax        = 4096
	songsteadServiceNameMax = 253
)

var (
	songsteadServices = map[string]bool{"youtube": true, "spotify": true, "apple": true, "bandcamp": true,
		"soundcloud": true, "pandora": true, "other": true}
	songsteadStatuses = map[string]string{"saved": "Listen later", "revisit": "Listen again"}
)

// songsteadReply is GET /api/v1/queue as Songstead documents it.
type songsteadReply struct {
	Items []struct {
		Position    int    `json:"position"`
		Title       string `json:"title"`
		Artist      string `json:"artist"`
		Service     string `json:"service"`
		ServiceName string `json:"service_name"`
		Link        string `json:"link"`
		Status      string `json:"status"`
	} `json:"items"`
	Total  *int    `json:"total"`
	Offset *int    `json:"offset"`
	Limit  *int    `json:"limit"`
	Next   *string `json:"next"`
}

// songsteadQueue is what the widget shows.
type songsteadQueue struct {
	Total int             `json:"total"`
	URL   string          `json:"url"`
	Items []songsteadSong `json:"items"`
}

type songsteadSong struct {
	Position    int    `json:"position"`
	Title       string `json:"title"`
	Artist      string `json:"artist,omitempty"`
	Service     string `json:"service"`
	ServiceName string `json:"serviceName"`
	Link        string `json:"link"`
	Status      string `json:"status"`
	StatusName  string `json:"statusName"`
}

// queue reads the first limit songs with the member's key.
func (c *hubClient) queue(ctx context.Context, key string, limit int) (songsteadQueue, error) {
	return hubRead(ctx, c, key, "queue\n"+strconv.Itoa(limit), func(ctx context.Context) (songsteadQueue, error) {
		address := c.base.JoinPath("api", "v1", "queue")
		address.RawQuery = url.Values{"limit": {strconv.Itoa(limit)}}.Encode()
		var reply songsteadReply
		if err := c.getJSON(ctx, key, address, &reply); err != nil {
			return songsteadQueue{}, err
		}
		return c.checkQueue(reply, limit)
	})
}

// checkQueue accepts only the documented shape for the first page. A song
// Overlook cannot show is left out on its own.
func (c *hubClient) checkQueue(reply songsteadReply, limit int) (songsteadQueue, error) {
	if reply.Items == nil || reply.Total == nil || reply.Offset == nil || reply.Limit == nil ||
		*reply.Offset != 0 || *reply.Limit != limit || len(reply.Items) > limit ||
		*reply.Total < len(reply.Items) || *reply.Total > 10_000_000 ||
		(reply.Next != nil && !strings.HasPrefix(*reply.Next, "/api/v1/queue?")) ||
		(reply.Next == nil) != (*reply.Total == len(reply.Items)) {
		return songsteadQueue{}, errHubReply
	}
	queue := songsteadQueue{Total: *reply.Total, URL: c.base.JoinPath("queue").String(), Items: make([]songsteadSong, 0, len(reply.Items))}
	for i, raw := range reply.Items {
		if raw.Position != i+1 {
			return songsteadQueue{}, errHubReply
		}
		status, known := songsteadStatuses[raw.Status]
		link, err := webURLWithin(raw.Link, songsteadLinkMax)
		title, titleOK := itemText(raw.Title, songsteadTextMax, 300, false)
		artist, artistOK := itemText(raw.Artist, songsteadTextMax, 300, true)
		serviceName, serviceNameOK := itemText(raw.ServiceName, songsteadServiceNameMax, 100, false)
		if !titleOK || !artistOK || !songsteadServices[raw.Service] || !serviceNameOK || !known || err != nil {
			continue // leave out this song; the rest of the queue still shows
		}
		queue.Items = append(queue.Items, songsteadSong{
			Position: raw.Position, Title: title, Artist: artist, Service: raw.Service,
			ServiceName: serviceName, Link: link.String(), Status: raw.Status, StatusName: status,
		})
	}
	return queue, nil
}

// songsteadLines describes a queue for curl, SSH, and the command line.
func songsteadLines(q songsteadQueue) string {
	var b strings.Builder
	switch q.Total {
	case 0:
		b.WriteString("Your listening queue is empty.\n")
	case 1:
		b.WriteString("1 song in your listening queue\n")
	default:
		fmt.Fprintf(&b, "%d songs in your listening queue\n", q.Total)
	}
	for _, song := range q.Items {
		title := terminalText(song.Title, false)
		if song.Artist != "" {
			title += " – " + terminalText(song.Artist, false)
		}
		fmt.Fprintf(&b, "%d. %s (%s) [%s]\n   %s\n", song.Position, title, terminalText(song.ServiceName, false), song.StatusName,
			terminalText(song.Link, false))
	}
	if more := q.Total - len(q.Items); more > 0 {
		fmt.Fprintf(&b, "%d more in Songstead\n", more)
	}
	b.WriteString(terminalText(q.URL, false))
	return b.String()
}
