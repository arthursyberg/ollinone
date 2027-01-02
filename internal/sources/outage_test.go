package sources

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
)

func TestTheShopPausesDuringAnInternetOutageAndCatchesUp(t *testing.T) {
	src := source(t, Official, app("org.a", "Alpha", "tools"))
	shop := New([]Source{src}, t.TempDir(), nil)
	var online atomic.Bool
	shop.PauseOffline(func(context.Context) bool { return online.Load() })
	ctx, stop := context.WithCancel(t.Context())
	defer stop()

	if _, err := shop.List(ctx); !errors.Is(err, ErrOffline) {
		t.Fatalf("listing a Shop never fetched, offline: %v", err)
	}
	fetched := make(chan struct{}, 10)
	go shop.Run(ctx, time.Hour, func(context.Context) { fetched <- struct{}{} })
	<-fetched
	online.Store(true)
	shop.Resume()
	<-fetched
	if l, err := shop.List(ctx); err != nil || len(l) != 1 {
		t.Fatalf("after the outage: %v, %v", l, err)
	}

	// The next outage keeps what was fetched, and what was published
	// during it arrives after it.
	online.Store(false)
	dir := filepath.Dir(src.URL)
	publish(t, dir, app("org.a", "Alpha", "tools"), app("org.b", "Beta", "tools"))
	trustedSource(t, dir, Official)
	if err := shop.Refresh(ctx); !errors.Is(err, ErrOffline) {
		t.Fatalf("refreshing offline: %v", err)
	}
	if l, err := shop.List(ctx); err != nil || len(l) != 1 {
		t.Fatalf("during the outage: %v, %v", l, err)
	}
	online.Store(true)
	shop.Resume()
	<-fetched
	if l, err := shop.List(ctx); err != nil || len(l) != 2 {
		t.Fatalf("after the second outage: %v, %v", l, err)
	}
}

// A Source that takes its time, as all do when a connection dies without a
// word, must not keep anyone waiting for what is already known.
func TestReadingTheShopNeverWaitsForAFetch(t *testing.T) {
	src := source(t, Official, app("org.a", "Alpha", "tools"))
	asked := make(chan struct{}, 1)
	release := make(chan struct{})
	silent := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		asked <- struct{}{}
		<-release
	}))
	defer silent.Close()
	defer close(release)
	shop := New([]Source{src}, t.TempDir(), nil)
	if err := shop.Refresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	shop.sources = append(shop.sources, Source{Name: Community, URL: silent.URL, Key: pub})
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	go shop.Refresh(ctx)
	<-asked
	done := make(chan error, 1)
	go func() {
		_, _, err := shop.Check(t.Context(), "org.a")
		if err == nil {
			_, err = shop.File(t.Context(), "org.a", "icon.png")
		}
		done <- err
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("reading the Shop waited for a Source that does not answer")
	}
}

func TestAHubThatStartsWithoutInternetKeepsTheShopItHad(t *testing.T) {
	src, cache := source(t, Official, app("org.a", "Alpha", "tools")), t.TempDir()
	both := []Source{src, source(t, Community, app("org.a", "Alpha", "tools"))}
	offline := func(context.Context) bool { return false }
	if err := New(both, cache, nil).Refresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	again := New(both, cache, nil)
	again.PauseOffline(offline)
	if l, err := again.List(t.Context()); err != nil || len(l) != 1 || l[0].Source != Official {
		t.Fatalf("after a restart offline: %v, %v", l, err)
	}
	if _, err := again.File(t.Context(), "org.a", "icon.png"); err != nil {
		t.Fatalf("the icon after a restart offline: %v", err)
	}
	// Another Source, or another signer, gets nothing from it.
	src.URL += "/"
	moved := New([]Source{src}, cache, nil)
	moved.PauseOffline(offline)
	if l, err := moved.List(t.Context()); !errors.Is(err, ErrOffline) {
		t.Fatalf("a different Source listed what the old one had: %v, %v", l, err)
	}
}
