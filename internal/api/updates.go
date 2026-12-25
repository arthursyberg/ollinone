package api

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/arthursyberg/OllinOne/internal/updates"
)

// Updates of the Core and Hub (Admin-only). Rolled-back updates show in the
// Alerts list, raised by updates.Watcher.
func (s *server) routesUpdates(mux *http.ServeMux) {
	mux.HandleFunc("GET "+Prefix+"/updates", s.adminOnly(s.getUpdates))
	mux.HandleFunc("POST "+Prefix+"/updates/check", s.adminOnly(s.checkForUpdates))
}

type updatesJSON struct {
	// Release is the running OllinOne Release; null until the Core first
	// updates (it runs what it was installed with).
	Release    *string          `json:"release"`
	CheckedAt  *time.Time       `json:"checkedAt"`
	CheckError string           `json:"checkError,omitempty"`
	History    []updates.Update `json:"history"`
	// CanCheckNow: the Core takes requests (POST /updates/check).
	CanCheckNow bool `json:"canCheckNow"`
	// Run is the check or update under way; null between runs.
	Run *updates.Run `json:"run"`
	// FinishedAt is when the last run ended.
	FinishedAt *time.Time `json:"finishedAt"`
}

func (s *server) getUpdates(w http.ResponseWriter, r *http.Request) {
	st, err := s.Updates.Status()
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	out := updatesJSON{CheckError: st.CheckError, History: st.History,
		CanCheckNow: s.UpdateRequests.Supported(), Run: st.UnderWay(time.Now())}
	if st.Release != "" {
		out.Release = &st.Release
	}
	if !st.CheckedAt.IsZero() {
		out.CheckedAt = &st.CheckedAt
	}
	if !st.FinishedAt.IsZero() {
		out.FinishedAt = &st.FinishedAt
	}
	writeJSON(w, http.StatusOK, out)
}

// checkForUpdates asks the Core to check for a Release and install it now.
// The body is ignored: which Release is the Core's to decide. The answer's
// requestedAt tells the run it started: that one is over once finishedAt
// is not earlier.
func (s *server) checkForUpdates(w http.ResponseWriter, r *http.Request) {
	// An Admin who leaves the page has still asked.
	at, err := s.UpdateRequests.Ask(context.WithoutCancel(r.Context()))
	switch {
	case err == nil:
		if s.Log != nil {
			s.Log.Info("asked the Core to update", "admin", currentUser(r).Username)
		}
		writeJSON(w, http.StatusAccepted, map[string]time.Time{"requestedAt": at})
	case errors.Is(err, updates.ErrUnsupported):
		writeError(w, http.StatusConflict, "update_requests_unsupported", err.Error())
	case errors.Is(err, updates.ErrUnderWay):
		writeError(w, http.StatusConflict, "update_under_way", err.Error())
	case errors.Is(err, updates.ErrTooSoon):
		w.Header().Set("Retry-After", strconv.Itoa(int(updates.RequestEvery.Seconds())))
		writeError(w, http.StatusTooManyRequests, "too_soon", err.Error())
	case errors.Is(err, updates.ErrNotTaken):
		writeError(w, http.StatusServiceUnavailable, "core_not_listening", err.Error())
	default:
		s.internalError(w, r, err)
	}
}
