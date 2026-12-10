// SPDX-License-Identifier: AGPL-3.0-or-later

package dashboard

import (
	"context"
	"encoding/xml"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/airencracken/comfylib/plaintext"
	"golang.org/x/sync/singleflight"
)

type Headline struct {
	Title string `json:"title"`
	URL   string `json:"url"`
}

type feedResult struct {
	Headlines []Headline `json:"headlines"`
	Error     string     `json:"error,omitempty"`
}

type feeds struct {
	client  *http.Client
	cache   *ttlCache[string, feedResult]
	fetches singleflight.Group
	slots   chan struct{}
}

const (
	maxFeedHeadlines = 6
	// maxHeadlineRunes is the longest headline kept from a feed.
	maxHeadlineRunes = 240
	// maxCachedFeeds bounds the feed cache. A result holds at most six
	// headlines of 240 characters and a 2,048-byte address each, so the
	// cache stays under about 10 MiB even at that worst case. It used to
	// hold 64 feeds, which a household with a few hundred feeds outgrew:
	// every page load fetched most feeds again.
	maxCachedFeeds = 512
)

var restricted = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),
	netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("192.0.2.0/24"),
	netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("198.51.100.0/24"),
	netip.MustParsePrefix("203.0.113.0/24"),
	netip.MustParsePrefix("240.0.0.0/4"),
	netip.MustParsePrefix("64:ff9b::/96"),
	netip.MustParsePrefix("64:ff9b:1::/48"),
	netip.MustParsePrefix("2001:db8::/32"),
	netip.MustParsePrefix("2002::/16"),
}

func publicIP(ip netip.Addr) bool {
	ip = ip.Unmap()
	return ip.IsGlobalUnicast() && !ip.IsPrivate() &&
		!slices.ContainsFunc(restricted, func(block netip.Prefix) bool { return block.Contains(ip) })
}

func feedAddress(raw string) (*url.URL, error) {
	u, err := webURL(raw)
	if err != nil {
		return nil, err
	}
	port := u.Port()
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	if (port != "" && port != "80" && port != "443") || host == "localhost" || strings.HasSuffix(host, ".localhost") {
		return nil, errors.New("use the public HTTP or HTTPS address of the feed")
	}
	if ip, err := netip.ParseAddr(host); err == nil && !publicIP(ip) {
		return nil, errors.New("use the public HTTP or HTTPS address of the feed")
	}
	return u, nil
}

func dialFeed(ctx context.Context, network, address string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return nil, err
	}
	ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
	if err != nil {
		return nil, err
	}
	if len(ips) == 0 || slices.ContainsFunc(ips, func(ip netip.Addr) bool { return !publicIP(ip) }) {
		return nil, errors.New("the feed resolves to a private or reserved address")
	}
	dialer := net.Dialer{Timeout: 4 * time.Second}
	for _, ip := range ips {
		if conn, err := dialer.DialContext(ctx, network, net.JoinHostPort(ip.String(), port)); err == nil {
			return conn, nil
		}
	}
	return nil, errors.New("could not connect to the feed")
}

func publicFeedTransport() *http.Transport {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = nil
	transport.DialContext = dialFeed
	transport.MaxResponseHeaderBytes = 64 << 10
	return transport
}

func newFeeds() *feeds {
	return &feeds{
		cache: newTTLCache[string, feedResult](maxCachedFeeds),
		slots: make(chan struct{}, 8),
		client: &http.Client{
			Transport: publicFeedTransport(), Timeout: 8 * time.Second,
			CheckRedirect: func(r *http.Request, previous []*http.Request) error {
				if len(previous) >= 4 {
					return errors.New("too many redirects")
				}
				_, err := feedAddress(r.URL.String())
				return err
			},
		},
	}
}

func (f *feeds) read(ctx context.Context, raw string) feedResult {
	result, err := joinFetch(ctx, &f.fetches, raw, func(ctx context.Context) (feedResult, error) {
		return f.load(ctx, raw), nil
	})
	if err != nil {
		return feedResult{Error: "Could not load this feed. Check its address and try again."}
	}
	return result
}

func (f *feeds) load(ctx context.Context, raw string) feedResult {
	if result, ok := f.cache.get(raw); ok {
		return result
	}

	headlines, err := f.fetch(ctx, raw)
	result := feedResult{Headlines: headlines}
	ttl := 5 * time.Minute
	if err != nil {
		result.Error = "Could not load this feed. Check its address and try again."
		ttl = 30 * time.Second
		if ctx.Err() != nil {
			return result
		}
	}

	f.cache.put(raw, result, ttl)
	return result
}

func (f *feeds) fetch(ctx context.Context, raw string) ([]Headline, error) {
	select {
	case f.slots <- struct{}{}:
		defer func() { <-f.slots }()
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	u, err := feedAddress(raw)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "Overlook RSS")
	res, err := f.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, errors.New("publisher rejected feed request")
	}
	return parseFeed(res.Body, res.Request.URL)
}

type feedLink struct {
	Href string `xml:"href,attr"`
	Rel  string `xml:"rel,attr"`
	Text string `xml:",chardata"`
}

type feedItem struct {
	Title string     `xml:"title"`
	Links []feedLink `xml:"link"`
}

func parseFeed(r io.Reader, base *url.URL) ([]Headline, error) {
	const limit = 1 << 20
	raw, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil || len(raw) > limit {
		return nil, errors.New("feed exceeds size limit or could not be read")
	}
	var document struct {
		XMLName xml.Name
		RSS     []feedItem `xml:"channel>item"`
		RDF     []feedItem `xml:"item"`
		Atom    []feedItem `xml:"entry"`
	}
	if xml.Unmarshal(raw, &document) != nil {
		return nil, errors.New("invalid feed XML")
	}
	var items []feedItem
	switch document.XMLName.Local {
	case "rss":
		items = document.RSS
	case "RDF":
		items = document.RDF
	case "feed":
		items = document.Atom
	default:
		return nil, errors.New("expected an RSS or Atom feed")
	}
	headlines := make([]Headline, 0, maxFeedHeadlines)
	seen := map[string]bool{}
	for _, item := range items {
		title := plaintext.Line(item.Title, maxHeadlineRunes)
		if title == "" {
			continue
		}
		for _, link := range item.Links {
			if link.Rel != "" && link.Rel != "alternate" {
				continue
			}
			href := strings.TrimSpace(link.Href)
			if href == "" {
				href = strings.TrimSpace(link.Text)
			}
			if href == "" {
				continue
			}
			absolute, err := base.Parse(href)
			if err != nil || seen[absolute.String()] {
				continue
			}
			if _, err := webURL(absolute.String()); err != nil {
				continue
			}
			seen[absolute.String()] = true
			headlines = append(headlines, Headline{title, absolute.String()})
			break
		}
		if len(headlines) == maxFeedHeadlines {
			break
		}
	}
	return headlines, nil
}
