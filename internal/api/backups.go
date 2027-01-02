package api

import (
	"errors"
	"net/http"
	"time"

	"github.com/arthursyberg/OllinOne/internal/backup"
	"github.com/arthursyberg/OllinOne/internal/lifecycle"
	"github.com/arthursyberg/OllinOne/internal/provisioner"
)

// Backups (Admin-only).
func (s *server) routesBackups(mux *http.ServeMux) {
	if s.Backup == nil {
		return
	}
	mux.HandleFunc("GET "+Prefix+"/backups", s.adminOnly(s.listBackups))
	mux.HandleFunc("POST "+Prefix+"/backups", s.adminOnly(s.takeBackup))
	mux.HandleFunc("POST "+Prefix+"/backups/{id}/restore", s.adminOnly(s.restoreBackup))
	mux.HandleFunc("GET "+Prefix+"/backups/retention", s.adminOnly(s.listRetention))
	mux.HandleFunc("PUT "+Prefix+"/backups/retention/{app}/{destination}", s.adminOnly(s.setRetention))
	mux.HandleFunc("GET "+Prefix+"/backups/destinations", s.adminOnly(s.listDestinations))
	mux.HandleFunc("PUT "+Prefix+"/backups/destinations/{name}", s.adminOnly(s.setDestination))
	mux.HandleFunc("DELETE "+Prefix+"/backups/destinations/{name}", s.adminOnly(s.removeDestination))
	mux.HandleFunc("POST "+Prefix+"/backups/test-restore", s.adminOnly(s.testRestore))
}

type backupJSON struct {
	ID      string    `json:"id"`
	TakenAt time.Time `json:"takenAt"`
	Kind    string    `json:"kind"`
	Apps    []string  `json:"apps"`
}

func toBackupJSON(b backup.Snapshot) backupJSON {
	apps := b.Apps
	if apps == nil {
		apps = []string{}
	}
	return backupJSON{ID: b.ID, TakenAt: b.TakenAt, Kind: b.Kind, Apps: apps}
}

// listBackups answers the backups on the Hub's disk, newest first, and
// how backing up has gone.
func (s *server) listBackups(w http.ResponseWriter, r *http.Request) {
	snaps, err := s.Backup.List(r.Context())
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	st, err := s.Backup.Status(r.Context())
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	out := make([]backupJSON, 0, len(snaps))
	for _, b := range snaps {
		out = append(out, toBackupJSON(b))
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"backups":       out,
		"lastSuccessAt": st.LastSuccessAt,
		"lastFailureAt": st.LastFailureAt,
		"lastError":     st.LastError,
	})
}

// takeBackup backs everything up now and answers the new backup.
func (s *server) takeBackup(w http.ResponseWriter, r *http.Request) {
	snap, err := s.Backup.Take(r.Context(), backup.OnDemand)
	if err != nil {
		// The Alerts list shows it too. The message is for the Admin: it
		// names what failed, not a secret.
		writeError(w, http.StatusBadGateway, "backup_failed", err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"backup": toBackupJSON(snap)})
}

// writeOmits answers what a backup leaves out, which the Admin must see
// before restoring from it: the request again with "withoutOmitted": true
// goes ahead.
func writeOmits(w http.ResponseWriter, e *backup.OmitsError) {
	var out struct {
		apiError
		Omitted []backup.Omission `json:"omitted"`
	}
	out.Error.Code = "backup_omits"
	out.Error.Message = "this backup does not hold everything: look at what it leaves out, then restore without that"
	out.Omitted = e.Omitted
	writeJSON(w, http.StatusConflict, out)
}

// listRetention answers how long each destination keeps the backups of each
// App.
func (s *server) listRetention(w http.ResponseWriter, r *http.Request) {
	list, err := s.Backup.Retention(r.Context())
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"retention": list})
}

// setRetention chooses how long a destination keeps an App's backups:
// {"data": "critical" or "standard", "media": either or "exclude"}, each
// empty to follow the App Package. data is for databases, configuration and
// data, and media for media and caches.
func (s *server) setRetention(w http.ResponseWriter, r *http.Request) {
	var in backup.Override
	if !readJSON(w, r, &in) {
		return
	}
	err := s.Backup.SetRetention(r.Context(), r.PathValue("app"), r.PathValue("destination"), in)
	var bad *backup.InvalidRetentionError
	switch {
	case err == nil:
		w.WriteHeader(http.StatusNoContent)
	case errors.As(err, &bad):
		writeError(w, http.StatusUnprocessableEntity, "invalid_retention", bad.Reason)
	case errors.Is(err, backup.ErrNoDestination):
		writeError(w, http.StatusNotFound, "no_destination", "no such backup destination was added")
	case errors.Is(err, backup.ErrNoAppData):
		writeError(w, http.StatusNotFound, "no_app_data", "the Hub has no data of this App")
	default:
		s.internalError(w, r, err)
	}
}

// restoreBackup restores one App to a backup: {"app": "<App id>"}. See
// writeOmits for a backup that leaves some of its files out.
func (s *server) restoreBackup(w http.ResponseWriter, r *http.Request) {
	var in struct {
		App            string `json:"app"`
		WithoutOmitted bool   `json:"withoutOmitted"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	err := s.Backup.Restore(r.Context(), r.PathValue("id"), in.App, in.WithoutOmitted)
	var omits *backup.OmitsError
	switch {
	case errors.As(err, &omits):
		writeOmits(w, omits)
	case err == nil:
		w.WriteHeader(http.StatusNoContent)
	case errors.Is(err, backup.ErrNoBackup):
		writeError(w, http.StatusNotFound, "no_backup", "there is no backup with this id")
	case errors.Is(err, backup.ErrAppNotInBackup):
		writeError(w, http.StatusUnprocessableEntity, "app_not_in_backup", "this backup holds no data of that App")
	case errors.Is(err, backup.ErrNoAppData):
		writeError(w, http.StatusConflict, "no_app_data",
			"the Hub has no data of this App to restore into: install it first, then restore")
	case errors.As(err, new(*provisioner.DataTooNewError)):
		writeError(w, http.StatusConflict, "data_too_new",
			"this backup holds data from a newer version of the App than the one installed, which cannot read it: "+err.Error())
	case errors.As(err, new(*provisioner.PostgresTooNewError)):
		writeError(w, http.StatusConflict, "postgres_too_new",
			"this backup was taken on a newer PostgreSQL than the version of the App installed runs on; update the App first: "+err.Error())
	case errors.Is(err, lifecycle.ErrRestoreUnfinished):
		s.logError("restore stopped halfway", in.App, err)
		writeError(w, http.StatusBadGateway, "restore_unfinished",
			"the App's data is only partly restored, so it stays shut. Restore this backup again, or an earlier one that holds all of the App's data: "+err.Error())
	case errors.Is(err, lifecycle.ErrHeld):
		writeError(w, http.StatusConflict, "updating", "an update of this App did not finish; roll it back first")
	case errors.Is(err, lifecycle.ErrUnsafeData):
		writeError(w, http.StatusConflict, "data_half_changed",
			"a change to this App's data did not finish, and this backup would not bring all of it back: choose the backup from just before that change, or an earlier one that holds everything the App has")
	case errors.Is(err, lifecycle.ErrInstalling):
		writeError(w, http.StatusConflict, "installing", "the App is being installed; restore it once that finishes")
	default:
		s.logError("restore failed", in.App, err)
		writeError(w, http.StatusBadGateway, "restore_failed", err.Error())
	}
}

type destinationJSON struct {
	Name string `json:"name"`
	backup.DestinationSettings
	Description string `json:"description"`
	// HasSecret says a password or secret key is kept; it is never shown.
	HasSecret      bool       `json:"hasSecret"`
	AddedAt        *time.Time `json:"addedAt"`
	LastSuccessAt  *time.Time `json:"lastSuccessAt"`
	LastSnapshotID string     `json:"lastSnapshotId"`
	LastSnapshotAt *time.Time `json:"lastSnapshotAt"`
	LastFailureAt  *time.Time `json:"lastFailureAt"`
	LastError      string     `json:"lastError"`
	LastTestAt     *time.Time `json:"lastTestAt"`
	LastTestApp    string     `json:"lastTestApp"`
	LastTestError  string     `json:"lastTestError"`
	// LastTestSkippedAt is when a test was put off, if none ran since, and
	// LastTestSkipped why. lastTest* still tell of the last that ran.
	LastTestSkippedAt *time.Time `json:"lastTestSkippedAt"`
	LastTestSkipped   string     `json:"lastTestSkipped"`
	// PausedSince is when the next backup began to wait for the internet.
	PausedSince *time.Time `json:"pausedSince"`
	// OlderKits are the Recovery Kits it may still need, until it is
	// synchronized with the one in force.
	OlderKits []backup.OlderKit `json:"olderKits,omitempty"`
}

// listDestinations answers where backups go (the Hub's disk first) and how
// backing up to each, and test-restoring from it, went. Secrets are left
// out.
func (s *server) listDestinations(w http.ResponseWriter, r *http.Request) {
	ds, err := s.Backup.Destinations(r.Context())
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	out := make([]destinationJSON, 0, len(ds))
	for _, d := range ds {
		out = append(out, destinationJSON{Name: d.Name, DestinationSettings: d.Settings, Description: d.Settings.Describe(),
			HasSecret: d.HasSecret, AddedAt: d.AddedAt,
			LastSnapshotID: d.Status.LastSnapshotID, LastSnapshotAt: d.Status.LastSnapshotAt,
			LastSuccessAt: d.Status.LastSuccessAt, LastFailureAt: d.Status.LastFailureAt, LastError: d.Status.LastError,
			LastTestAt: d.Status.LastTestAt, LastTestApp: d.Status.LastTestApp, LastTestError: d.Status.LastTestError,
			LastTestSkippedAt: d.Status.LastTestSkippedAt, LastTestSkipped: d.Status.LastTestSkipped,
			PausedSince: d.Status.PausedSince, OlderKits: d.OlderKits})
	}
	writeJSON(w, http.StatusOK, map[string]any{"destinations": out, "filesystems": backup.Filesystems})
}

// setDestination tests a destination and saves it if it works: name is
// "external" (kind folder, drive, nfs or smb) or "bucket" (kind s3). The
// SMB password goes in "password" and the bucket's secret key in
// "secretAccessKey"; left empty, the saved one is kept.
func (s *server) setDestination(w http.ResponseWriter, r *http.Request) {
	var in struct {
		backup.DestinationSettings
		Password        string `json:"password"`
		SecretAccessKey string `json:"secretAccessKey"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	secret := in.Password
	if in.Kind == backup.KindS3 {
		secret = in.SecretAccessKey
	}
	err := s.Backup.SetDestination(r.Context(), r.PathValue("name"), in.DestinationSettings, secret)
	var bad *backup.InvalidDestinationError
	var failed *backup.DestinationTestError
	switch {
	case err == nil:
		w.WriteHeader(http.StatusNoContent)
	case errors.Is(err, backup.ErrNoDestination):
		writeError(w, http.StatusNotFound, "no_destination", "backups can go to \"external\" (a drive or share) and \"bucket\"")
	case errors.As(err, &bad):
		writeError(w, http.StatusUnprocessableEntity, "invalid_destination", bad.Reason)
	case errors.As(err, &failed):
		// Not saved. The message is for the Admin: what restic said.
		writeError(w, http.StatusUnprocessableEntity, "destination_test_failed", failed.Error())
	default:
		s.internalError(w, r, err)
	}
}

// removeDestination stops backing up to a destination; its backups stay
// where they are.
func (s *server) removeDestination(w http.ResponseWriter, r *http.Request) {
	err := s.Backup.RemoveDestination(r.Context(), r.PathValue("name"))
	switch {
	case err == nil:
		w.WriteHeader(http.StatusNoContent)
	case errors.Is(err, backup.ErrNoDestination):
		writeError(w, http.StatusNotFound, "no_destination", "no such backup destination was added")
	default:
		s.internalError(w, r, err)
	}
}

// testRestore checks every destination and test-restores a sampled App
// from each now, as the weekly test does, and answers how each went.
func (s *server) testRestore(w http.ResponseWriter, r *http.Request) {
	results, err := s.Backup.TestRestore(r.Context())
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	type resultJSON struct {
		Destination string `json:"destination"`
		App         string `json:"app"`
		OK          bool   `json:"ok"`
		Error       string `json:"error,omitempty"`
		// Paused says it was not tested, for want of the internet.
		Paused bool `json:"paused,omitempty"`
		// Skipped says why it was not tested, and SampleBytes and FreeBytes
		// how large the sample is and how much was free.
		Skipped     string `json:"skipped,omitempty"`
		SampleBytes int64  `json:"sampleBytes,omitempty"`
		FreeBytes   int64  `json:"freeBytes,omitempty"`
	}
	out := make([]resultJSON, 0, len(results))
	for _, x := range results {
		res := resultJSON{Destination: x.Destination, App: x.App, OK: x.Passed(), Paused: x.Paused,
			Skipped: x.Skipped, SampleBytes: x.SampleBytes, FreeBytes: x.FreeBytes}
		if x.Err != nil {
			res.Error = x.Err.Error()
		}
		out = append(out, res)
	}
	writeJSON(w, http.StatusOK, map[string]any{"results": out})
}
