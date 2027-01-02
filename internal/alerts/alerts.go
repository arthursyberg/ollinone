// Package alerts tracks the Hub’s open problems and recent recoveries.
package alerts

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Kind is what went wrong. Modules that raise Alerts add their kinds here.
type Kind string

const (
	// AppUnhealthy: an App that should be running keeps failing its
	// health check, or keeps crashing. Subject: the App's id.
	AppUnhealthy      Kind = "app_unhealthy"
	DriveFailing      Kind = "drive_failing"
	SourceUnreachable Kind = "source_unreachable"
	// AppUpdateRolledBack: an App's update failed, or the Hub stopped
	// during it, and the Hub went back to the earlier version by itself.
	// Subject: the App's id. A later update that works, or a rollback by
	// an Admin, clears it.
	AppUpdateRolledBack Kind = "app_update_rolled_back"
	// AppRollbackFailed: the Hub could not go back after such an update, so
	// the App is shut. Subject: the App's id. Clears once it is open again.
	AppRollbackFailed Kind = "app_rollback_failed"
	// DiskNearlyFull: the disk holding App Data is nearly full. Subject:
	// the disk.
	DiskNearlyFull Kind = "disk_nearly_full"
	// UpdateRolledBack: a Release failed to start and the Core went back
	// to the previous one. Subject: the failed Release's version.
	UpdateRolledBack Kind = "update_rolled_back"
	// UpdateRollbackFailed: a Release failed to start and the previous one
	// could not be started again. Subject: the failed Release's version.
	UpdateRollbackFailed Kind = "update_rollback_failed"
	// BackupFailed: the last backup to a Backup Destination failed.
	// Subject: the destination ("hub-disk", "external" or "bucket").
	BackupFailed Kind = "backup_failed"
	// BackupOverdue: no backup to a Backup Destination has succeeded for
	// over a day. Subject: the destination.
	BackupOverdue Kind = "backup_overdue"
	// BackupKeyPending: a Backup Destination still opens with an older
	// Recovery Kit, because the Hub could not reach it since the Kit was
	// replaced. Subject: the destination.
	BackupKeyPending Kind = "backup_key_pending"
	// TestRestoreFailed: the last integrity check of a Backup
	// Destination, or the test restore from it, failed. Subject: the
	// destination.
	TestRestoreFailed Kind = "test_restore_failed"
	// TestRestoreSkipped: the weekly test of a Backup Destination was put
	// off, because its scratch area has too little free space. Subject: the
	// destination. The next test that runs clears it.
	TestRestoreSkipped Kind = "test_restore_skipped"
	// RestoreFailed: restoring a whole Hub could not bring an App, or its
	// kept App Data, back. Subject: the App's id. A later restore of that
	// App clears it.
	RestoreFailed Kind = "restore_failed"
	// TunnelDown: the Tunnel has been disconnected from Cloudflare for
	// longer than Tunnel Repair waits, so nobody can reach the Hub from away.
	// Subject: "tunnel".
	TunnelDown Kind = "tunnel_down"
)

type Severity string

const (
	Info     Severity = "info"
	Warning  Severity = "warning"
	Critical Severity = "critical"
)

// Alert is an open problem or its resolution in History.
type Alert struct {
	Acknowledged bool
	SnoozedUntil *time.Time
	// ID survives repeated observations until severity changes or the problem clears.
	ID       int64
	Severity Severity
	Kind     Kind
	Subject  string
	// Message tells an Admin what is wrong, in plain words.
	Message string
	// RaisedAt is when the problem was first seen; UpdatedAt when it was
	// last observed or resolved.
	RaisedAt  time.Time
	UpdatedAt time.Time
}

// Alerts is the list, kept in the Hub's own database.
type Alerts struct {
	db     *pgxpool.Pool
	raised chan struct{}
}

// New returns the Alerts list kept in db.
func New(db *pgxpool.Pool) *Alerts { return &Alerts{db: db, raised: make(chan struct{}, 1)} }

// Raised receives after an Alert was raised or observed again, for the one
// reader that pages the Admin. Raising never waits for that reader.
func (a *Alerts) Raised() <-chan struct{} { return a.raised }

// Raise opens an Alert, or updates the message of the open one with the
// same kind and subject.
func (a *Alerts) Raise(ctx context.Context, kind Kind, subject, message string) error {
	severity := Warning
	switch kind {
	case AppUpdateRolledBack, AppRollbackFailed, DriveFailing, TestRestoreFailed, TunnelDown, UpdateRolledBack, UpdateRollbackFailed:
		severity = Critical
	}
	return a.raise(ctx, kind, subject, message, severity)
}

func (a *Alerts) raise(ctx context.Context, kind Kind, subject, message string, severity Severity) error {
	_, err := a.db.Exec(ctx, `INSERT INTO alerts (kind, subject, message, severity) VALUES ($1, $2, $3, $4)
		ON CONFLICT (kind, subject) DO UPDATE SET
			occurrences = alerts.occurrences + 1,
			severity = CASE WHEN alerts.kind = 'backup_failed' AND alerts.occurrences >= 2
			                 THEN 'critical' ELSE EXCLUDED.severity END,
			message = EXCLUDED.message, updated_at = now()`,
		kind, subject, message, severity)
	if err == nil {
		select {
		case a.raised <- struct{}{}:
		default:
		}
	}
	return err
}

// Clear closes the Alert of this kind and subject, if one is open.
func (a *Alerts) Clear(ctx context.Context, kind Kind, subject string) error {
	_, err := a.db.Exec(ctx, `DELETE FROM alerts WHERE kind = $1 AND subject = $2`, kind, subject)
	return err
}

// ClearAllBut closes every Alert of this kind whose subject is not in
// keep: for a module that checks all its subjects at once.
func (a *Alerts) ClearAllBut(ctx context.Context, kind Kind, keep []string) error {
	if keep == nil {
		keep = []string{}
	}
	_, err := a.db.Exec(ctx, `DELETE FROM alerts WHERE kind = $1 AND NOT subject = ANY($2)`, kind, keep)
	return err
}

// List returns the open Alerts, oldest first.
func (a *Alerts) List(ctx context.Context) ([]Alert, error) {
	rows, err := a.db.Query(ctx, `SELECT acknowledged, CASE WHEN snoozed_until > now() THEN snoozed_until END,
		id, severity, kind, subject, message, raised_at, updated_at FROM alerts
		ORDER BY raised_at, kind, subject`)
	if err != nil {
		return nil, err
	}
	return collect(rows)
}

// History lists recent recoveries without interrupting the Admin.
func (a *Alerts) History(ctx context.Context) ([]Alert, error) {
	rows, err := a.db.Query(ctx, `SELECT false, NULL::timestamptz, id, 'info', kind, subject, message, raised_at, resolved_at
		FROM alert_history ORDER BY resolved_at DESC, id DESC LIMIT 100`)
	if err != nil {
		return nil, err
	}
	return collect(rows)
}

func collect(rows pgx.Rows) ([]Alert, error) {
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (Alert, error) {
		var x Alert
		return x, r.Scan(&x.Acknowledged, &x.SnoozedUntil, &x.ID, &x.Severity, &x.Kind, &x.Subject, &x.Message, &x.RaisedAt, &x.UpdatedAt)
	})
}

// Respond records an Admin action on this occurrence only.
func (a *Alerts) Respond(ctx context.Context, id int64, snooze bool) (bool, error) {
	query := `UPDATE alerts SET acknowledged=true, snoozed_until=NULL WHERE id=$1`
	if snooze {
		query = `UPDATE alerts SET snoozed_until=now()+interval '1 hour'
			WHERE id=$1 AND severity='warning' AND NOT acknowledged`
	}
	result, err := a.db.Exec(ctx, query, id)
	return result.RowsAffected() == 1, err
}
