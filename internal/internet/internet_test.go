package internet

import (
	"context"
	"net"
	"testing"
	"time"
)

func listen(t *testing.T, addr string) net.Listener {
	t.Helper()
	l, err := net.Listen("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	return l
}

func TestOneReachableAddressMeansTheInternetIsThere(t *testing.T) {
	gone := listen(t, "127.0.0.1:0")
	gone.Close()
	m := New([]string{gone.Addr().String(), listen(t, "127.0.0.1:0").Addr().String()})
	if !m.Check(t.Context()) || !m.Online(t.Context()) {
		t.Fatal("offline with one address reachable")
	}
}

func TestAnOutageStartsOnceAndEnds(t *testing.T) {
	l := listen(t, "127.0.0.1:0")
	addr := l.Addr().String()
	m := New([]string{addr})
	m.retryAfter = time.Millisecond
	if !m.Online(t.Context()) {
		t.Fatal("the first answer did not look")
	}
	l.Close()
	if !m.Online(t.Context()) {
		t.Fatal("Online looked again instead of giving the last answer")
	}
	if m.Check(t.Context()) {
		t.Fatal("online with nothing reachable")
	}
	began := m.State()
	if began.Online || began.Since.IsZero() {
		t.Fatalf("state = %+v", began)
	}
	m.Check(t.Context())
	if got := m.State(); got != began {
		t.Fatalf("looking again moved the start of the outage: %+v, then %+v", began, got)
	}
	listen(t, addr)
	if !m.Check(t.Context()) || !m.State().Since.After(began.Since) {
		t.Fatalf("still offline after the address answers: %+v", m.State())
	}
}

func TestACancelledLookIsNoOutage(t *testing.T) {
	m := New([]string{listen(t, "127.0.0.1:0").Addr().String()})
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if !m.Check(ctx) || !m.State().Online {
		t.Fatal("a cancelled look counted as an outage")
	}
}

func TestWithoutAddressesTheInternetIsAssumed(t *testing.T) {
	if m := New(nil); !m.Online(t.Context()) || !m.Check(t.Context()) || !m.State().Online {
		t.Fatal("offline without looking anywhere")
	}
}
