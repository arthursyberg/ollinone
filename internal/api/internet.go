package api

import (
	"net/http"
	"time"
)

// Whether the Hub reaches the internet. Everyone signed in may know: during
// an Internet Outage it is why the Hub cannot be reached from away.
func (s *server) routesInternet(mux *http.ServeMux) {
	mux.HandleFunc("GET "+Prefix+"/internet", s.signedIn(s.getInternet))
}

func (s *server) getInternet(w http.ResponseWriter, _ *http.Request) {
	st := s.Internet.State()
	writeJSON(w, http.StatusOK, struct {
		Online bool      `json:"online"`
		Since  time.Time `json:"since"`
	}{st.Online, st.Since})
}

// writeOffline answers what needs the internet during an Internet Outage.
func writeOffline(w http.ResponseWriter) {
	writeError(w, http.StatusServiceUnavailable, "offline",
		"The Hub has no internet connection right now. Installed Apps keep working. Try again once it is back.")
}
