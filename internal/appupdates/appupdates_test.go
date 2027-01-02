package appupdates

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"testing"

	"github.com/arthursyberg/OllinOne/internal/lifecycle"
	"github.com/arthursyberg/OllinOne/internal/sources"
	"github.com/arthursyberg/OllinOne/internal/store/storetest"
	"github.com/arthursyberg/OllinOne/pkg/apppackage"
)

// An installed App with a newer version in its Source, and App Data of
// this size.
type household struct {
	Apps
	Shop
	size int64
	err  error
}

func (household) List(context.Context) ([]lifecycle.App, error) {
	return []lifecycle.App{{ID: "org.example.photos", Name: "Photos", Version: "1.0.0"}}, nil
}

func (household) CheckIn(context.Context, string, sources.Name) (sources.Listing, []apppackage.Problem, error) {
	return sources.Listing{Manifest: &apppackage.Manifest{ID: "org.example.photos", Name: "Photos", Version: "1.1.0"}}, nil, nil
}

func (household) Manifest(context.Context, string) (*apppackage.Manifest, error) { return nil, nil }

func (household) CheckDataVersion(context.Context, string, apppackage.DataVersion) error { return nil }

func (h household) DataBytes(context.Context, string) (int64, error) { return h.size, h.err }

func TestAnOfferWarnsWhenTheRecoveryPointIsExpensive(t *testing.T) {
	db := storetest.Start(t).Open(t, 4)
	for _, c := range []struct {
		name string
		h    household
		slow bool
	}{
		{"a few notes", household{size: 20_000_000}, false},
		{"just under", household{size: 4_999_999_999}, false},
		{"a photo library", household{size: 5_000_000_000}, true},
		{"unmeasured", household{err: errors.New("docker is busy")}, false},
	} {
		u := New(db, c.h, c.h, nil, c.h, nil, slog.New(slog.NewTextHandler(io.Discard, nil)))
		offers, err := u.Offers(t.Context())
		if err != nil || len(offers) != 1 {
			t.Fatalf("%s: offers = %+v, %v", c.name, offers, err)
		}
		if got := offers[0].Slow(); got != c.slow {
			t.Errorf("%s: Slow = %v, want %v", c.name, got, c.slow)
		}
	}
}
