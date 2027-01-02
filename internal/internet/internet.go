// Package internet tells whether the Core reaches the internet, so that
// work that needs it pauses during an Internet Outage instead of failing
// with an Alert each time (docs/adr/0028).
package internet

import (
	"context"
	"net"
	"sync"
	"time"
)

// State is whether the internet is reachable, and since when.
type State struct {
	Online bool
	Since  time.Time
}

// Monitor looks whether any of a few addresses accepts a connection. It
// sends nothing to them.
type Monitor struct {
	addresses []string
	// dialTimeout bounds one look; looking up a name counts too.
	dialTimeout time.Duration
	// retryAfter is the pause before the second look that an outage needs,
	// so that one lost packet is none.
	retryAfter time.Duration

	// looking is held during a look; mu guards state and lookedAt.
	looking  sync.Mutex
	mu       sync.Mutex
	state    State
	lookedAt time.Time
}

// New returns a Monitor of addresses, as host:port. Without any, the
// internet always counts as reachable.
func New(addresses []string) *Monitor {
	return &Monitor{addresses: addresses, dialTimeout: 4 * time.Second, retryAfter: time.Second,
		state: State{Online: true, Since: time.Now()}}
}

// State returns what the last look found, without looking.
func (m *Monitor) State() State {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.state
}

// Online returns what the last look found. Only the first call looks, if
// nothing has yet.
func (m *Monitor) Online(ctx context.Context) bool {
	m.mu.Lock()
	looked := !m.lookedAt.IsZero()
	m.mu.Unlock()
	if looked {
		return m.State().Online
	}
	return m.Check(ctx)
}

// Check looks now and returns what it found. Calls made during a look
// share the next one.
func (m *Monitor) Check(ctx context.Context) bool {
	if len(m.addresses) == 0 {
		return true
	}
	asked := time.Now()
	m.looking.Lock()
	defer m.looking.Unlock()
	m.mu.Lock()
	last, state := m.lookedAt, m.state
	m.mu.Unlock()
	if last.After(asked) {
		return state.Online
	}
	began := time.Now()
	online := Reaches(ctx, m.dialTimeout, m.addresses...)
	if !online && state.Online {
		select {
		case <-ctx.Done():
		case <-time.After(m.retryAfter):
			online = Reaches(ctx, m.dialTimeout, m.addresses...)
		}
	}
	if !online && ctx.Err() != nil {
		return state.Online // cut short: it says nothing
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.lookedAt = began
	if online != m.state.Online {
		m.state = State{Online: online, Since: time.Now()}
	}
	return online
}

// Run looks every interval until ctx ends, and calls changed after each
// look that found the internet gone or back.
func (m *Monitor) Run(ctx context.Context, interval time.Duration, changed func(State)) {
	t := time.NewTicker(interval)
	defer t.Stop()
	told := true
	for {
		m.Check(ctx)
		if s := m.State(); s.Online != told && ctx.Err() == nil {
			told = s.Online
			changed(s)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// Reaches reports whether any of addresses accepts a TCP connection within
// timeout.
func Reaches(ctx context.Context, timeout time.Duration, addresses ...string) bool {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	answers := make(chan bool, len(addresses))
	for _, a := range addresses {
		go func() {
			conn, err := new(net.Dialer).DialContext(ctx, "tcp", a)
			if err == nil {
				conn.Close()
			}
			answers <- err == nil
		}()
	}
	for range addresses {
		if <-answers {
			return true
		}
	}
	return false
}
