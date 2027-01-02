package api

import (
	"errors"
	"net/http"

	"github.com/arthursyberg/OllinOne/internal/backup"
	"github.com/arthursyberg/OllinOne/internal/tunnel"
)

// canRestoreHub reports whether first-run setup can offer to restore a
// whole Hub from a backup.
func (s *server) canRestoreHub() bool { return s.Backup != nil && s.Restart != nil }

// restoreHub restores a whole Hub from a backup, in place of first-run
// setup: {"backupKey": "...", "backup": "<id, or empty for the latest>",
// "replaceIngress": false, and the destination the backups are at, as for
// setDestination}. Only a fresh Hub, with no Admin yet, takes it. A 409
// restore_review lists the accounts requiring explicit "keep" or "erase"
// decisions. Resubmit the full backup ID and a review object keyed by
// username. On acceptance it answers 202 with the backup it restores, then
// restarts the Hub, which restores it as it starts; GET /setup tells how
// the restore goes. By default the restored Hub keeps the backup's saved
// Ingress; set replaceIngress to true to explicitly replace it with the
// access settings just verified in setup. See writeOmits for a backup that
// leaves something out.
func (s *server) restoreHub(w http.ResponseWriter, r *http.Request) {
	if !s.canRestoreHub() {
		writeError(w, http.StatusNotFound, "not_found", "this Hub cannot restore a backup")
		return
	}
	var in struct {
		backup.DestinationSettings
		Review          map[string]string `json:"review"`
		Password        string            `json:"password"`
		SecretAccessKey string            `json:"secretAccessKey"`
		BackupKey       string            `json:"backupKey"`
		Backup          string            `json:"backup"`
		WithoutOmitted  bool              `json:"withoutOmitted"`
		ReplaceIngress  bool              `json:"replaceIngress"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	open, err := s.Identity.SetupOpen(r.Context())
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	if !open {
		writeError(w, http.StatusConflict, "setup_completed", "this Hub is already set up; only a fresh Hub can be restored from a backup")
		return
	}
	var replaceIngress *tunnel.Settings
	if in.ReplaceIngress {
		keep, err := s.Tunnel.Settings(r.Context())
		if err != nil {
			s.tunnelError(w, r, err)
			return
		}
		replaceIngress = &keep
	}
	secret := in.Password
	if in.Kind == backup.KindS3 {
		secret = in.SecretAccessKey
	}
	snap, err := s.Backup.StartHubRestore(r.Context(), in.DestinationSettings, secret, in.BackupKey, in.Backup, in.WithoutOmitted, replaceIngress, in.Review)
	var review *backup.RestoreReview
	var bad *backup.InvalidDestinationError
	var unreachable *backup.DestinationTestError
	var omits *backup.OmitsError
	switch {
	case errors.As(err, &omits):
		writeOmits(w, omits)
	case err == nil:
		writeJSON(w, http.StatusAccepted, map[string]any{"backup": toBackupJSON(snap)})
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		s.Restart()
	case errors.As(err, &review):
		writeJSON(w, http.StatusConflict, map[string]any{
			"error":  map[string]string{"code": "restore_review", "message": review.Error()},
			"backup": review.Snapshot.ID, "backupTakenAt": review.Snapshot.TakenAt, "historyAt": review.HistoryAt, "users": review.Users,
		})
	case errors.Is(err, backup.ErrWrongKey):
		writeError(w, http.StatusUnprocessableEntity, "wrong_backup_key",
			"that backup key does not open the backups there: type it as your Recovery Kit shows it")
	case errors.As(err, &bad):
		writeError(w, http.StatusUnprocessableEntity, "invalid_destination", bad.Reason)
	case errors.As(err, &unreachable):
		writeError(w, http.StatusUnprocessableEntity, "destination_unreachable", unreachable.Error())
	case errors.Is(err, backup.ErrNoHubBackup):
		writeError(w, http.StatusNotFound, "no_backup", "there is no backup of a Hub there")
	case errors.Is(err, backup.ErrNoBackup):
		writeError(w, http.StatusNotFound, "no_backup", "there is no backup with this id there")
	case errors.Is(err, backup.ErrRestoring):
		writeError(w, http.StatusConflict, "restoring", "the Hub is already being restored from a backup")
	default:
		s.internalError(w, r, err)
	}
}
