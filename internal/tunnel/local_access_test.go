package tunnel

import (
	"context"
	"errors"
	"log/slog"
	"testing"

	"github.com/arthursyberg/OllinOne/internal/secrets"
	"github.com/arthursyberg/OllinOne/internal/store/storetest"
)

func TestSetLocalAccess(t *testing.T) {
	ctx := t.Context()
	box, err := secrets.LoadOrCreateKey(t.TempDir() + "/key")
	if err != nil {
		t.Fatal(err)
	}
	var s *Service
	var serveErr error
	var served []bool
	s = New(Config{
		DB:        storetest.Start(t).Open(t, 4),
		Box:       box,
		Connector: downConnector{},
		Log:       slog.New(slog.DiscardHandler),
		ServeLocal: func(ctx context.Context) error {
			on, err := s.LocalAccess(ctx)
			if err != nil {
				return err
			}
			served = append(served, on)
			if on && serveErr != nil {
				return serveErr
			}
			return nil
		},
	})

	if _, err := s.SetLocalAccess(ctx, true); !errors.Is(err, ErrNotSetUp) {
		t.Fatalf("before setup: %v, want ErrNotSetUp", err)
	}

	// Local-only mode cannot turn off Local access.
	if _, err := s.StartLocal(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetLocalAccess(ctx, false); !errors.Is(err, ErrLocalOnly) {
		t.Fatalf("turning off local-only access: %v, want ErrLocalOnly", err)
	}
	if on, err := s.LocalAccess(ctx); err != nil || !on {
		t.Fatalf("LocalAccess after refused disable = %v, %v", on, err)
	}

	// With a Tunnel, Local access can be turned on and off; a failed start rolls back.
	token := "eyJhIjoiYSIsInQiOiI2ZmY0MmFlMi03NjVkLTRhZGYtODExMi0zMWM1NWMxNTUxZWYiLCJzIjoiYzNNPSJ9"
	if err := s.Adopt(ctx, Settings{Local: false, Token: token, Domain: "example.com"}); err != nil {
		t.Fatal(err)
	}

	serveErr = errors.New("caddy failed")
	if _, err := s.SetLocalAccess(ctx, true); !errors.Is(err, ErrLocalNotServed) {
		t.Fatalf("failed enable: %v, want ErrLocalNotServed", err)
	}
	if on, err := s.LocalAccess(ctx); err != nil || on {
		t.Fatalf("LocalAccess after failed enable = %v, %v", on, err)
	}

	serveErr = nil
	st, err := s.SetLocalAccess(ctx, true)
	if err != nil || !st.Local || st.Domain != "example.com" {
		t.Fatalf("enable: %+v, %v", st, err)
	}
	st, err = s.SetLocalAccess(ctx, false)
	if err != nil || st.Local {
		t.Fatalf("disable: %+v, %v", st, err)
	}
	if on, err := s.LocalAccess(ctx); err != nil || on {
		t.Fatalf("LocalAccess after disable = %v, %v", on, err)
	}
}
