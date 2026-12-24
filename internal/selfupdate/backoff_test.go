// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package selfupdate

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// Each wait doubles and no wait is shorter than half its step, whatever the
// jitter draws.
func TestAssetBackoffDoublesWithinItsJitter(t *testing.T) {
	for attempt := range assetAttempts {
		step := assetRetryBase << attempt
		seen := map[time.Duration]bool{}
		for range 100 {
			d := assetBackoff(attempt)
			if d < step/2 || d > step {
				t.Fatalf("assetBackoff(%d) = %v, outside [%v, %v]", attempt, d, step/2, step)
			}
			seen[d] = true
		}
		if len(seen) < 2 {
			t.Errorf("assetBackoff(%d) waited %v every time; the jitter is not reaching the wait", attempt, seen)
		}
	}
}

// A dial that runs out of its own time matches context.DeadlineExceeded, the
// way a caller's deadline does, and is the failure a second attempt clears.
func TestGetAssetRetriesADialTimeout(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("asset"))
	}))
	defer ts.Close()
	var dials atomic.Int64
	old := client.Load()
	client.Store(&http.Client{Transport: &http.Transport{
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			var d net.Dialer
			if dials.Add(1) == 1 {
				d.Deadline = time.Now().Add(-time.Second)
			}
			return d.DialContext(ctx, network, addr)
		},
	}})
	t.Cleanup(func() { client.Store(old) })

	data, err := fetch(context.Background(), ts.URL, 1024)
	if err != nil || string(data) != "asset" {
		t.Fatalf("fetch = %q, %v, want the asset after one failed dial", data, err)
	}
	if got := dials.Load(); got != 2 {
		t.Fatalf("%d dials, want 2 (one retry)", got)
	}
}

// The timeout that bounds a whole attempt is not worth another one.
func TestGetAssetDoesNotRepeatAnAttemptThatRanOutOfTime(t *testing.T) {
	release := make(chan struct{})
	var hits atomic.Int64
	ts := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		hits.Add(1)
		<-release
	}))
	defer ts.Close()
	defer close(release)
	old := client.Load()
	client.Store(&http.Client{Timeout: 50 * time.Millisecond})
	t.Cleanup(func() { client.Store(old) })

	if _, err := fetch(context.Background(), ts.URL, 1024); err == nil {
		t.Fatal("fetch answered without a response")
	}
	if got := hits.Load(); got > 1 {
		t.Fatalf("server saw %d requests, want at most 1", got)
	}
}

// A release asset redirects to a signed URL. The error of a host that cannot
// be reached names the asset once and leaves the signature out.
func TestRequestErrorNamesTheAssetAndNotTheSignedURL(t *testing.T) {
	const asset = "https://github.com/o/r/releases/download/v1/checksums.txt"
	old := client.Load()
	client.Store(&http.Client{CheckRedirect: old.CheckRedirect, Transport: failAfterRedirect{}})
	t.Cleanup(func() { client.Store(old) })
	_, err := fetch(t.Context(), asset, 1<<10)
	if err == nil || strings.Count(err.Error(), asset) != 1 || strings.Contains(err.Error(), "sig=") ||
		!strings.Contains(err.Error(), "no route") {
		t.Fatalf("error = %v, want the asset URL once with the cause and no signature", err)
	}
}

type failAfterRedirect struct{}

func (failAfterRedirect) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.URL.Host != "github.com" {
		return nil, errors.New("no route")
	}
	return &http.Response{StatusCode: http.StatusFound, Body: http.NoBody, Request: req,
		Header: http.Header{"Location": {"https://objects.githubusercontent.com/a?sig=abc"}}}, nil
}
