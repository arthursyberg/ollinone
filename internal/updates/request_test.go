package updates

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// fakeCore stands in for ollinone-update-request.path: it removes each
// request and counts it.
func fakeCore(t *testing.T, dir string) (taken func() int) {
	t.Helper()
	done, stopped := make(chan struct{}), make(chan struct{})
	n := make(chan int, 1)
	n <- 0
	go func() {
		defer close(stopped)
		for {
			// Hold the count while removing: Ask returns as soon as the
			// request is gone, and the count is read right after.
			v := <-n
			if os.Remove(filepath.Join(dir, "request")) == nil {
				v++
			}
			n <- v
			select {
			case <-done:
				return
			case <-time.After(5 * time.Millisecond):
			}
		}
	}()
	t.Cleanup(func() { close(done); <-stopped })
	return func() int { v := <-n; n <- v; return v }
}

func newTestRequester(t *testing.T, status string) (*Requester, string) {
	t.Helper()
	dir := t.TempDir()
	statusFile := filepath.Join(t.TempDir(), "updates.json")
	if status != "" {
		if err := os.WriteFile(statusFile, []byte(status), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	r := NewRequester(dir, Reader{Path: statusFile})
	now := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	r.now = func() time.Time { return now }
	r.takeWithin = 200 * time.Millisecond
	return r, dir
}

func TestARequestIsTakenByTheCore(t *testing.T) {
	r, dir := newTestRequester(t, "")
	taken := fakeCore(t, dir)
	at, err := r.Ask(context.Background())
	if err != nil || !at.Equal(r.now()) {
		t.Fatalf("Ask = %v, %v; want %v", at, err, r.now())
	}
	if taken() != 1 {
		t.Errorf("the Core took %d requests, want 1", taken())
	}
}

func TestASecondRequestHasToWait(t *testing.T) {
	r, dir := newTestRequester(t, "")
	taken := fakeCore(t, dir)
	if _, err := r.Ask(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Ask(context.Background()); !errors.Is(err, ErrTooSoon) {
		t.Errorf("a second request at once: %v, want ErrTooSoon", err)
	}
	later := r.now().Add(RequestEvery)
	r.now = func() time.Time { return later }
	if _, err := r.Ask(context.Background()); err != nil {
		t.Errorf("a request a minute later: %v", err)
	}
	if taken() != 2 {
		t.Errorf("the Core took %d requests, want 2", taken())
	}
}

func TestAHubWithoutAListeningCoreRefusesAndLeavesNoRequest(t *testing.T) {
	if _, err := NewRequester("", Reader{}).Ask(context.Background()); !errors.Is(err, ErrUnsupported) {
		t.Errorf("without a request directory: %v, want ErrUnsupported", err)
	}
	r, dir := newTestRequester(t, "")
	for range 2 { // a request nobody took does not count towards the limit
		if _, err := r.Ask(context.Background()); !errors.Is(err, ErrNotTaken) {
			t.Fatalf("with nobody listening: %v, want ErrNotTaken", err)
		}
	}
	if left, _ := os.ReadDir(dir); len(left) != 0 {
		t.Errorf("left behind: %v", left)
	}
}

func TestARequestDuringARunIsRefusedUnlessTheRunWasCutShort(t *testing.T) {
	r, dir := newTestRequester(t, `{"run":{"startedAt":"2026-12-24T11:30:00Z","step":"downloading","release":"1.1.0"}}`)
	taken := fakeCore(t, dir)
	if _, err := r.Ask(context.Background()); !errors.Is(err, ErrUnderWay) {
		t.Errorf("during a run: %v, want ErrUnderWay", err)
	}
	if taken() != 0 {
		t.Error("the Core was asked during a run")
	}
	later := r.now().Add(time.Hour)
	r.now = func() time.Time { return later }
	if _, err := r.Ask(context.Background()); err != nil {
		t.Errorf("after a run that never ended: %v", err)
	}
}
