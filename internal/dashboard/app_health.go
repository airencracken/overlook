// SPDX-License-Identifier: AGPL-3.0-or-later

package dashboard

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/airencracken/comfylib/health"
	"github.com/airencracken/comfylib/suite"
)

// The App health widget checks the Comfyware apps in OVERLOOK_APPS. Only
// those operator-configured origins are contacted, at /healthz, and one
// cached result is shared by every account. Nothing is stored or kept past
// the cache lifetime. comfylib's health client does the request: it never
// uses a proxy, follows at most three redirects within the same origin, as
// the README promises, and reads at most 64 bytes of body.
const (
	healthTTL     = 60 * time.Second
	healthTimeout = 3 * time.Second
)

type appHealth struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	URL        string `json:"url"`
	Up         bool   `json:"up"`
	ResponseMS int64  `json:"responseMs,omitempty"`
	Version    string `json:"version,omitempty"`
	Reason     string `json:"reason,omitempty"`
}

type appHealthData struct {
	CheckedAt time.Time   `json:"checkedAt"`
	Apps      []appHealth `json:"apps"`
}

type healthChecker struct {
	apps    []suite.App
	client  *health.Client
	now     func() time.Time
	ttl     time.Duration
	timeout time.Duration

	mu      sync.Mutex
	cached  *appHealthData
	pending chan struct{}
	up      map[string]bool
}

func newHealthChecker(apps []suite.App) *healthChecker {
	h := &healthChecker{apps: apps, now: time.Now, ttl: healthTTL, up: map[string]bool{}}
	h.setTimeout(healthTimeout)
	return h
}

// setTimeout bounds each check, including redirects and the body.
func (h *healthChecker) setTimeout(timeout time.Duration) {
	h.timeout = timeout
	h.client = health.NewClient(health.ClientOptions{Timeout: timeout, UserAgent: "Overlook health check"})
}

// read returns a result no older than the cache lifetime. Concurrent readers
// share one round of checks. A reader that gives up waiting does not cancel
// the checks for the others.
func (h *healthChecker) read(ctx context.Context) (appHealthData, error) {
	for {
		h.mu.Lock()
		if h.cached != nil && h.now().Before(h.cached.CheckedAt.Add(h.ttl)) {
			data := copyHealth(*h.cached)
			h.mu.Unlock()
			return data, nil
		}
		wait := h.pending
		if wait == nil {
			done := make(chan struct{})
			h.pending = done
			h.mu.Unlock()
			data := h.checkAll(context.WithoutCancel(ctx))
			h.mu.Lock()
			h.cached, h.pending = &data, nil
			close(done)
			h.mu.Unlock()
			return copyHealth(data), nil
		}
		h.mu.Unlock()
		select {
		case <-wait:
		case <-ctx.Done():
			return appHealthData{}, ctx.Err()
		}
	}
}

func copyHealth(data appHealthData) appHealthData {
	data.Apps = append([]appHealth{}, data.Apps...)
	return data
}

func (h *healthChecker) checkAll(ctx context.Context) appHealthData {
	data := appHealthData{CheckedAt: h.now().UTC(), Apps: make([]appHealth, len(h.apps))}
	var wg sync.WaitGroup
	for i, app := range h.apps {
		wg.Go(func() { data.Apps[i] = h.check(ctx, app) })
	}
	wg.Wait()
	h.logChanges(data.Apps)
	return data
}

func (h *healthChecker) check(ctx context.Context, app suite.App) appHealth {
	result := appHealth{ID: app.ID, Name: app.Name(), URL: app.URL}
	answer, err := h.client.Check(ctx, app.URL)
	if err != nil {
		result.Reason = h.failure(err)
		return result
	}
	result.Up = true
	result.ResponseMS = max(1, answer.Elapsed.Milliseconds())
	result.Version = answer.Version
	return result
}

// failure gives a plain reason without echoing addresses or response data.
func (h *healthChecker) failure(err error) string {
	var status *health.StatusError
	var certificate *tls.CertificateVerificationError
	var unknown x509.UnknownAuthorityError
	var hostname x509.HostnameError
	var timeout interface{ Timeout() bool }
	switch {
	case errors.Is(err, health.ErrOrigin):
		return "The configured address is invalid."
	case errors.Is(err, health.ErrOffOrigin):
		return "The health check was redirected to another address, so Overlook stopped."
	case errors.Is(err, health.ErrTooManyRedirects):
		return "The health check was redirected too many times."
	case errors.Is(err, health.ErrBodyTooLarge):
		return "The health response was larger than expected."
	case errors.Is(err, health.ErrUnexpectedBody):
		return "The health endpoint gave an unexpected answer."
	case errors.As(err, &status):
		return fmt.Sprintf("The app answered with HTTP %d.", status.Code)
	case errors.Is(err, context.DeadlineExceeded), errors.As(err, &timeout) && timeout.Timeout():
		return fmt.Sprintf("No answer within %s.", plainSeconds(h.timeout))
	case errors.As(err, &certificate), errors.As(err, &unknown), errors.As(err, &hostname):
		return "The app’s certificate could not be verified."
	default:
		return "Could not connect to the app."
	}
}

func plainSeconds(d time.Duration) string {
	if d < time.Second {
		return fmt.Sprintf("%d milliseconds", d.Milliseconds())
	}
	if d == time.Second {
		return "1 second"
	}
	return fmt.Sprintf("%d seconds", int(d.Seconds()))
}

// logChanges reports an app going down or coming back once, by its
// configured ID, so a long outage does not repeat a line every minute.
func (h *healthChecker) logChanges(apps []appHealth) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, app := range apps {
		previous, seen := h.up[app.ID]
		h.up[app.ID] = app.Up
		switch {
		case !app.Up && (!seen || previous):
			slog.Warn("Comfyware app health check failed", "app", app.ID, "reason", app.Reason)
		case app.Up && seen && !previous:
			slog.Info("Comfyware app is healthy again", "app", app.ID)
		case !app.Up:
			slog.Debug("Comfyware app is still unhealthy", "app", app.ID)
		}
	}
}

func appHealthLines(data appHealthData) string {
	if len(data.Apps) == 0 {
		return "Configure app addresses with OVERLOOK_APPS."
	}
	width := 0
	for _, app := range data.Apps {
		width = max(width, len(app.Name))
	}
	var b strings.Builder
	for _, app := range data.Apps {
		name := app.Name + strings.Repeat(" ", width-len(app.Name))
		if app.Up {
			fmt.Fprintf(&b, "%s  Up    %d ms", name, app.ResponseMS)
			if app.Version != "" {
				fmt.Fprintf(&b, "  %s", app.Version)
			}
		} else {
			fmt.Fprintf(&b, "%s  Down  %s", name, app.Reason)
		}
		b.WriteByte('\n')
	}
	fmt.Fprintf(&b, "Checked %s UTC", data.CheckedAt.UTC().Format("2006-01-02 15:04"))
	return b.String()
}
