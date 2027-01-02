package api

import (
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/arthursyberg/OllinOne/internal/alerts"
	"github.com/arthursyberg/OllinOne/internal/appupdates"
	"github.com/arthursyberg/OllinOne/internal/backup"
	"github.com/arthursyberg/OllinOne/internal/lifecycle"
	"github.com/arthursyberg/OllinOne/internal/provisioner"
	"github.com/arthursyberg/OllinOne/internal/sources"
	"github.com/arthursyberg/OllinOne/pkg/apppackage"
)

// New versions of installed Apps, applied by the Hub at night or when an
// Admin asks, and rolling one back (Admin-only).
func (s *server) routesAppUpdates(mux *http.ServeMux) {
	if s.AppUpdates == nil {
		return
	}
	mux.HandleFunc("GET "+Prefix+"/apps/updates", s.adminOnly(s.listAppUpdates))
	mux.HandleFunc("PUT "+Prefix+"/apps/updates/automatic", s.adminOnly(s.setAutomaticAppUpdates))
	mux.HandleFunc("POST "+Prefix+"/apps/{id}/update", s.adminOnly(s.updateApp))
	mux.HandleFunc("POST "+Prefix+"/apps/{id}/rollback", s.adminOnly(s.rollBackApp))
}

// appUpdateJSON is a new version on offer for an installed App.
type appUpdateJSON struct {
	AppID string `json:"appId"`
	Name  string `json:"name"`
	// From is the version installed; Version, the one on offer.
	From    string `json:"from"`
	Version string `json:"version"`
	Changes string `json:"changes"`
	Source  string `json:"source"`
	// Warning says what to expect when the App has so much App Data that
	// backing it up keeps it shut for long; empty otherwise.
	Warning string `json:"warning,omitempty"`
	// Waits says why the Hub does not install it by itself; empty when it
	// does, if automatic updates are on.
	Waits string `json:"waits,omitempty"`
}

func toAppUpdateJSON(o appupdates.Offer) appUpdateJSON {
	out := appUpdateJSON{AppID: o.AppID, Name: o.Name, From: o.From, Version: o.To, Changes: o.Changes, Source: string(o.Source), Waits: o.Waits}
	if o.Slow() {
		out.Warning = o.Name + " keeps " + alerts.Bytes(uint64(o.DataBytes)) +
			" of App Data, which the Hub backs up before updating it. Nobody can use it meanwhile, which may take a long time."
	}
	return out
}

// rollbackJSON is what rolling an App back returns it to.
type rollbackJSON struct {
	Version   string    `json:"version"`
	Backup    string    `json:"backup"`
	UpdatedAt time.Time `json:"updatedAt"`
}

func toRollbackJSON(p *appupdates.RollbackPoint) *rollbackJSON {
	if p == nil {
		return nil
	}
	return &rollbackJSON{Version: p.Version, Backup: p.BackupID, UpdatedAt: p.UpdatedAt}
}

// listAppUpdates answers the installed Apps whose Source lists a newer
// version, with what changed, and whether the Hub installs them by itself.
func (s *server) listAppUpdates(w http.ResponseWriter, r *http.Request) {
	offers, err := s.AppUpdates.Offers(r.Context())
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	automatic, err := s.AppUpdates.Automatic(r.Context())
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	out := make([]appUpdateJSON, 0, len(offers))
	for _, o := range offers {
		out = append(out, toAppUpdateJSON(o))
	}
	writeJSON(w, http.StatusOK, map[string]any{"updates": out, "automatic": automatic})
}

// setAutomaticAppUpdates turns updating Apps at night on or off:
// {"automatic": false}. An Admin can update and roll back by hand either way.
func (s *server) setAutomaticAppUpdates(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Automatic *bool `json:"automatic"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	if in.Automatic == nil {
		writeError(w, http.StatusBadRequest, "bad_request", "automatic must be true or false")
		return
	}
	if err := s.AppUpdates.SetAutomatic(r.Context(), *in.Automatic); err != nil {
		s.internalError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"automatic": *in.Automatic})
}

// updateApp applies the version an Admin asks for: {"version": "1.1.0"}.
// It answers once the App runs it, or once a failed update was rolled
// back.
func (s *server) updateApp(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Version string `json:"version"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	appID := r.PathValue("id")
	app, snap, err := s.AppUpdates.Update(r.Context(), appID, in.Version)
	var refused *appupdates.RefusedError
	var failed *appupdates.FailedError
	var badSettings *lifecycle.SettingsError
	var tooNew *provisioner.DataTooNewError
	var noRoom *backup.NoRoomError
	var noWayBack *appupdates.NoWayBackError
	switch {
	case err == nil:
		writeJSON(w, http.StatusOK, map[string]any{"app": s.toAppJSON(app), "backup": snap.ID})
	case errors.As(err, &failed):
		// First: it wraps what failed, which may look like the refusals
		// below, but the update was applied and rolled back.
		s.logError("App update failed", appID, err)
		writeError(w, http.StatusBadGateway, "update_failed", err.Error())
	case errors.Is(err, sources.ErrOffline):
		writeOffline(w)
	case errors.Is(err, lifecycle.ErrNotInstalled):
		writeError(w, http.StatusNotFound, "not_installed", "no installed App has this id")
	case errors.Is(err, appupdates.ErrNoUpdate):
		writeError(w, http.StatusConflict, "no_update", "the App's Source lists no newer version of it")
	case errors.Is(err, appupdates.ErrVersionChanged):
		writeError(w, http.StatusConflict, "version_changed",
			"the App's Source now offers another version than the one approved; look at the updates again")
	case errors.As(err, &noWayBack):
		s.logError("App update refused", appID, err)
		message := fmt.Sprintf("nothing was changed: if this update failed, the Hub could not go back, because it has no package of %s %s. ", noWayBack.Name, noWayBack.Version)
		if errors.Is(err, sources.ErrNotListed) {
			message += "The App's Source no longer has it either. To move to the new version all the same, back up now, then Uninstall the App and install it again: it keeps its data, but cannot go back to this version."
		} else {
			message += "Getting it from the App's Source failed; try again later."
		}
		writeError(w, http.StatusConflict, "no_way_back", message)
	case errors.As(err, &noRoom):
		writeError(w, http.StatusInsufficientStorage, "no_room", "nothing was changed: "+noRoom.Error())
	case errors.Is(err, lifecycle.ErrHeld):
		writeError(w, http.StatusConflict, "updating", "an earlier update or restore of this App did not finish; roll it back, or restore the backup again, first")
	case errors.As(err, &refused):
		writeError(w, http.StatusUnprocessableEntity, "package_refused", err.Error())
	case errors.As(err, &tooNew):
		writeError(w, http.StatusConflict, "data_too_new", tooNew.Error())
	case errors.As(err, &badSettings):
		writeError(w, http.StatusUnprocessableEntity, "invalid_settings",
			"the new version needs a setting the App does not have:\n"+apppackage.FormatProblems(badSettings.Problems))
	case errors.Is(err, lifecycle.ErrAddressTaken):
		writeError(w, http.StatusConflict, "address_taken", "another installed App already has the new version's address")
	case errors.Is(err, provisioner.ErrUnsupported), errors.Is(err, provisioner.ErrFull):
		writeError(w, http.StatusUnprocessableEntity, "unsupported_need", err.Error())
	default:
		s.logError("App update failed before changing anything", appID, err)
		writeError(w, http.StatusBadGateway, "update_not_applied", "nothing was changed: "+err.Error())
	}
}

// rollBackApp undoes the App's last update by restoring the backup taken
// just before it, and answers the App as it runs after.
func (s *server) rollBackApp(w http.ResponseWriter, r *http.Request) {
	appID := r.PathValue("id")
	app, err := s.AppUpdates.Rollback(r.Context(), appID)
	switch {
	case err == nil:
		writeJSON(w, http.StatusOK, map[string]any{"app": s.toAppJSON(app)})
	case errors.Is(err, lifecycle.ErrNotInstalled):
		writeError(w, http.StatusNotFound, "not_installed", "no installed App has this id")
	case errors.Is(err, lifecycle.ErrHeld):
		writeError(w, http.StatusConflict, "updating", "a restore of this App's data did not finish; restore the backup again first")
	case errors.Is(err, appupdates.ErrNoRollback):
		writeError(w, http.StatusConflict, "no_rollback", "the App has no update to roll back")
	case errors.Is(err, appupdates.ErrRollbackChanged):
		writeError(w, http.StatusConflict, "rollback_changed",
			"the App was updated or rolled back meanwhile; look at it again")
	default:
		s.logError("rollback failed", appID, err)
		writeError(w, http.StatusBadGateway, "rollback_failed", err.Error())
	}
}
