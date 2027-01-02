package appupdates

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/arthursyberg/OllinOne/internal/alerts"
	"github.com/arthursyberg/OllinOne/internal/lifecycle"
	"github.com/arthursyberg/OllinOne/internal/store/storetest"
	"github.com/arthursyberg/OllinOne/pkg/apppackage"
)

const photos = "org.example.photos"

// interrupted is a Hub that stopped while it updated Photos, which keeps
// no App Data, from 1.1.0 to 1.2.0. Its update to 1.1.0 is on record.
type interrupted struct {
	household
	db *pgxpool.Pool
	// keptNoPackage: the Hub has no package of 1.1.0.
	keptNoPackage bool
	held          bool
	asked         chan struct{}
	replacing     chan struct{}
	goOn          chan struct{}
	ran           []string
}

func (h *interrupted) Unfinished(ctx context.Context) ([]lifecycle.App, error) { return h.List(ctx) }

func (h *interrupted) Recovery(context.Context, string) (*lifecycle.Recovery, error) {
	defer func() { h.asked <- struct{}{} }()
	if !h.held || h.keptNoPackage {
		return nil, nil
	}
	return &lifecycle.Recovery{Manifest: &apppackage.Manifest{ID: photos, Name: "Photos", Version: "1.1.0"}}, nil
}

func (h *interrupted) Replace(ctx context.Context, _ string, m *apppackage.Manifest, c lifecycle.Change) (bool, error) {
	h.replacing <- struct{}{}
	<-h.goOn
	h.ran = append(h.ran, m.Version)
	h.held = false
	return true, pgx.BeginFunc(ctx, h.db, func(tx pgx.Tx) error { return c.Done(ctx, tx) })
}

func newInterrupted(t *testing.T) (*interrupted, *Updates, *alerts.Alerts) {
	t.Helper()
	db := storetest.Start(t).Open(t, 4)
	for _, q := range []string{
		`INSERT INTO apps (id, source, version, name, host, upstream, state)
			VALUES ('org.example.photos', 'official', '1.2.0', 'Photos', 'photos.home', 'photos:80', 'installed')`,
		`INSERT INTO app_updates (app_id, previous_version, previous_manifest, backup_id)
			VALUES ('org.example.photos', '1.0.0', 'version: 1.0.0', '')`,
	} {
		if _, err := db.Exec(t.Context(), q); err != nil {
			t.Fatal(err)
		}
	}
	h := &interrupted{db: db, held: true, asked: make(chan struct{}, 10), replacing: make(chan struct{}, 10), goOn: make(chan struct{}, 10)}
	list := alerts.New(db)
	return h, New(db, h, h, nil, h, list, slog.New(slog.NewTextHandler(io.Discard, nil))), list
}

// A rollback asked for while the Hub is already doing that one must not go
// on to undo the update before it.
func TestARollbackNeverGoesFurtherBackThanTheAdminAsked(t *testing.T) {
	h, u, list := newInterrupted(t)
	recovered := make(chan struct{})
	go func() { defer close(recovered); u.Recover(t.Context()) }()
	<-h.asked
	<-h.replacing
	answer := make(chan error, 1)
	go func() {
		_, err := u.Rollback(t.Context(), photos)
		answer <- err
	}()
	<-h.asked // the rollback has seen that it would go back to 1.1.0
	h.goOn <- struct{}{}
	<-recovered
	if err := <-answer; !errors.Is(err, ErrRollbackChanged) {
		t.Errorf("the rollback that came second answered %v", err)
	}
	if len(h.ran) != 1 || h.ran[0] != "1.1.0" {
		t.Errorf("the App was moved to %v, want 1.1.0 alone", h.ran)
	}
	open, err := list.List(t.Context())
	if err != nil || len(open) != 1 || open[0].Kind != alerts.AppUpdateRolledBack || open[0].Severity != alerts.Critical || !strings.Contains(open[0].Message, "1.1.0") {
		t.Errorf("Alerts = %+v, %v", open, err)
	}

	// Asked for again, it is the earlier update that goes, once.
	h.goOn <- struct{}{}
	if _, err := u.Rollback(t.Context(), photos); err != nil {
		t.Fatal(err)
	}
	if _, err := u.Rollback(t.Context(), photos); !errors.Is(err, ErrNoRollback) {
		t.Errorf("rolling back once more answered %v", err)
	}
	if open, err := list.List(t.Context()); err != nil || len(open) != 0 {
		t.Errorf("after the Admin rolled back, Alerts = %+v, %v", open, err)
	}
}

func TestAnAppWithNothingToGoBackToStaysHeld(t *testing.T) {
	h, u, list := newInterrupted(t)
	h.keptNoPackage = true
	u.Recover(t.Context())
	if len(h.ran) != 0 || !h.held {
		t.Errorf("the App was moved to %v", h.ran)
	}
	open, err := list.List(t.Context())
	if err != nil || len(open) != 1 || open[0].Kind != alerts.AppRollbackFailed || open[0].Severity != alerts.Critical {
		t.Errorf("Alerts = %+v, %v; want a Critical one saying it is shut, and none that it was rolled back", open, err)
	}
}
