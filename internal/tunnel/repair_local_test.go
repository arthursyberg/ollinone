package tunnel

import (
	"context"
	"errors"
	"log/slog"
	"testing"

	"github.com/arthursyberg/OllinOne/internal/secrets"
	"github.com/arthursyberg/OllinOne/internal/store/storetest"
)

// downConnector is a cloudflared that never connects.
type downConnector struct{}

func (downConnector) Start(context.Context, string) error           { return nil }
func (downConnector) Running(context.Context, string) (bool, error) { return true, nil }
func (downConnector) Ready(context.Context) bool                    { return false }
func (downConnector) Logs(context.Context, int) []string            { return nil }
func (downConnector) Stop(context.Context) error                    { return nil }

func TestLocalAccessThatDoesNotWorkIsNotKept(t *testing.T) {
	ctx := t.Context()
	box, err := secrets.LoadOrCreateKey(t.TempDir() + "/key")
	if err != nil {
		t.Fatal(err)
	}
	var s *Service
	broken := errors.New("no certificate")
	var served []bool
	s = New(Config{DB: storetest.Start(t).Open(t, 4), Box: box, Connector: downConnector{}, Log: slog.New(slog.DiscardHandler),
		ServeLocal: func(ctx context.Context) error {
			on, err := s.LocalAccess(ctx)
			if err != nil {
				return err
			}
			served = append(served, on)
			if on {
				return broken
			}
			return nil
		}})
	if _, err := s.RepairLocal(ctx); !errors.Is(err, ErrNotSetUp) {
		t.Fatalf("before setup: %v", err)
	}
	token := "eyJhIjoiYSIsInQiOiI2ZmY0MmFlMi03NjVkLTRhZGYtODExMi0zMWM1NWMxNTUxZWYiLCJzIjoiYzNNPSJ9"
	if err := s.Adopt(ctx, Settings{Token: token, Domain: "example.com"}); err != nil {
		t.Fatal(err)
	}

	if _, err := s.RepairLocal(ctx); !errors.Is(err, ErrLocalNotServed) {
		t.Fatalf("a repair that did not work: %v", err)
	}
	if on, err := s.LocalAccess(ctx); err != nil || on {
		t.Fatalf("Local access after a repair that did not work = %v, %v", on, err)
	}
	if len(served) != 2 || served[1] {
		t.Fatalf("the front door was left serving %v", served)
	}

	broken = nil
	st, err := s.RepairLocal(ctx)
	if err != nil || !st.Local || st.Domain != "example.com" {
		t.Fatalf("a repair that works = %+v, %v", st, err)
	}
	// What is on already stays on, even if starting it afresh fails.
	broken = errors.New("no certificate")
	if _, err := s.RepairLocal(ctx); !errors.Is(err, ErrLocalNotServed) {
		t.Fatalf("repairing Local access that is on: %v", err)
	}
	if on, err := s.LocalAccess(ctx); err != nil || !on {
		t.Fatalf("Local access that was on = %v, %v", on, err)
	}
}
