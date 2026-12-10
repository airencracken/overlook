// SPDX-License-Identifier: AGPL-3.0-or-later

package dashboard

import (
	"context"
	"errors"
	"strings"
	"sync"
)

type digestHeadline struct {
	Headline
	Source string `json:"source"`
}

type headlinesData struct {
	Headlines   []digestHeadline `json:"headlines"`
	Unavailable []string         `json:"unavailable,omitempty"`
}

func validateHeadlines(sources []Link, limit int) error {
	if len(sources) < 1 || len(sources) > 6 {
		return errors.New("choose between one and six feeds")
	}
	if limit < 1 || limit > 12 {
		return errors.New("show between one and twelve headlines")
	}
	seen := make(map[string]bool, len(sources))
	for _, source := range sources {
		if err := checkText(source.Label, 80, false, false, "the feed name", "give each feed a name of up to 80 characters"); err != nil {
			return err
		}
		address, err := feedAddress(source.URL)
		if err != nil {
			return err
		}
		address.Fragment, address.RawFragment = "", ""
		address.Host = strings.ToLower(address.Host)
		key := address.String()
		if seen[key] {
			return errors.New("use each feed once per headlines card")
		}
		seen[key] = true
	}
	return nil
}

func (f *feeds) headlines(ctx context.Context, sources []Link, limit int) headlinesData {
	results := make([]feedResult, len(sources))
	var reads sync.WaitGroup
	for i, source := range sources {
		reads.Go(func() { results[i] = f.read(ctx, source.URL) })
	}
	reads.Wait()
	return mergeHeadlines(sources, results, limit)
}

func mergeHeadlines(sources []Link, results []feedResult, limit int) headlinesData {
	data := headlinesData{Headlines: make([]digestHeadline, 0, limit)}
	for i, result := range results {
		if result.Error != "" {
			data.Unavailable = append(data.Unavailable, sources[i].Label)
		}
	}
	seen := make(map[string]bool, limit)
	// Take one headline per publisher per pass, preserving its feed order.
	for row := 0; row < maxFeedHeadlines && len(data.Headlines) < limit; row++ {
		for i, result := range results {
			if row >= len(result.Headlines) {
				continue
			}
			headline := result.Headlines[row]
			key, _, _ := strings.Cut(headline.URL, "#")
			if seen[key] {
				continue
			}
			seen[key] = true
			data.Headlines = append(data.Headlines, digestHeadline{headline, sources[i].Label})
			if len(data.Headlines) == limit {
				break
			}
		}
	}
	return data
}
