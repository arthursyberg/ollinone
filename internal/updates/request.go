package updates

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// Why a request to update now was refused.
var (
	// ErrUnsupported: this Hub is not on a Core that takes requests.
	ErrUnsupported = errors.New("this Core does not take update requests from the Hub: it checks for updates by itself every night")
	// ErrUnderWay: the Core is already checking or updating.
	ErrUnderWay = errors.New("the Core is already checking for updates")
	// ErrTooSoon: the last request was less than RequestEvery ago.
	ErrTooSoon = errors.New("the Core was asked to check for updates a moment ago: wait a minute and try again")
	// ErrNotTaken: the Core did not take the request, which was withdrawn.
	ErrNotTaken = errors.New("the Core did not answer the request to update: nothing was started, and it still checks by itself every night")
)

const (
	// RequestEvery is the shortest time between two requests.
	RequestEvery = time.Minute
	// takeWithin is how long the Core has to take a request, which it
	// normally does at once.
	takeWithin = 15 * time.Second
	// longestRun is longer than the Core lets a run last (TimeoutStartSec
	// of ollinone-update.service, one hour): a run older than this was cut
	// short, by a power cut say, before it could record its end.
	longestRun = 65 * time.Minute
	// requestFile is the file ollinone-update-request.path watches for.
	requestFile = "request"
)

// Requester asks the Core to check for a Release now instead of tonight.
//
// The Hub only asks (ADR 0015): it leaves an empty file in the one
// directory it shares with the Core for this, and the Core removes the file
// and starts the same ollinone-update that runs every night, which picks
// the Release and checks its signature. The request says nothing about what
// to install.
type Requester struct {
	dir    string
	status Reader

	mu   sync.Mutex
	last time.Time // when the Core last took a request

	// Tests shorten these.
	now        func() time.Time
	takeWithin time.Duration
}

// NewRequester leaves requests in dir, which only a Core that takes them
// sets; empty means requests are not supported.
func NewRequester(dir string, status Reader) *Requester {
	return &Requester{dir: dir, status: status, now: time.Now, takeWithin: takeWithin}
}

// Supported reports whether the Core takes requests.
func (r *Requester) Supported() bool { return r != nil && r.dir != "" }

// Ask leaves a request and waits for the Core to take it. It returns when
// the request was made: the run it started is over once Status.FinishedAt
// is not before that.
func (r *Requester) Ask(ctx context.Context) (time.Time, error) {
	if !r.Supported() {
		return time.Time{}, ErrUnsupported
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	at := r.now().UTC()
	s, err := r.status.Status()
	if err != nil {
		return time.Time{}, err
	}
	if s.UnderWay(at) != nil {
		return time.Time{}, ErrUnderWay
	}
	if !r.last.IsZero() && at.Sub(r.last) < RequestEvery {
		return time.Time{}, ErrTooSoon
	}

	path := filepath.Join(r.dir, requestFile)
	if err := os.WriteFile(path, nil, 0o644); err != nil {
		return time.Time{}, fmt.Errorf("updates: asking the Core: %w", err)
	}
	if !r.taken(ctx, path) {
		// Withdraw it, so it does not start an update at some later moment
		// nobody chose. If it is gone after all, the Core has just taken it.
		if err := os.Remove(path); err == nil {
			return time.Time{}, ErrNotTaken
		} else if !errors.Is(err, os.ErrNotExist) {
			return time.Time{}, fmt.Errorf("updates: withdrawing the request: %w", err)
		}
	}
	r.last = at
	return at, nil
}

// taken waits for the Core to remove the request at path.
func (r *Requester) taken(ctx context.Context, path string) bool {
	ctx, cancel := context.WithTimeout(ctx, r.takeWithin)
	defer cancel()
	tick := time.NewTicker(50 * time.Millisecond)
	defer tick.Stop()
	for {
		if _, err := os.Lstat(path); errors.Is(err, os.ErrNotExist) {
			return true
		}
		select {
		case <-ctx.Done():
			return false
		case <-tick.C:
		}
	}
}
