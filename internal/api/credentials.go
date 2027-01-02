package api

import (
	"errors"
	"net/http"

	"github.com/arthursyberg/OllinOne/internal/lifecycle"
)

// rotateCredentials gives an installed App new database passwords and a new
// sign-in secret, then answers the App's status.
func (s *server) rotateCredentials(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	err := s.Lifecycle.RotateCredentials(r.Context(), id)
	switch {
	case err == nil:
		s.appStatus(w, r)
	case errors.Is(err, lifecycle.ErrNotInstalled), errors.Is(err, lifecycle.ErrHeld):
		s.runningError(w, r, err)
	case errors.Is(err, lifecycle.ErrNoPackage):
		writeError(w, http.StatusConflict, "no_package",
			"an older Hub installed this App and kept no package of it; update the App, which gives it new passwords too")
	case errors.Is(err, lifecycle.ErrRotationUnfinished):
		s.logError("giving an App new credentials; retrying", id, err)
		writeError(w, http.StatusBadGateway, "rotation_unfinished",
			"the new passwords are not in place yet; the App stays shut, its App Data is safe, and the Hub keeps trying by itself")
	default:
		s.logError("giving an App new credentials", id, err)
		writeError(w, http.StatusBadGateway, "rotation_failed", err.Error())
	}
}
