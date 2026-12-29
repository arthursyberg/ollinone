package main

import (
	"archive/zip"
	"encoding/json"
	"fmt"
	"net/http"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/zitadel/oidc/v3/pkg/client/rp"
	"github.com/zitadel/oidc/v3/pkg/oidc"
)

// Keep personal data separate from the fixture's unauthenticated probes
// (/notes, /files, logs). The Hub also checks current Restrictions on
// userinfo, even for sessions established before a Restriction changed.
func (s *signIn) personalRoutes(mux *http.ServeMux, db *pgxpool.Pool) {
	personal := func(handle func(http.ResponseWriter, *http.Request, string)) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Cache-Control", "private, no-store")
			c, err := r.Cookie(sessionCookie)
			s.mu.Lock()
			sess, ok := s.sessions[valueOf(c, err)]
			party := s.party
			s.mu.Unlock()
			if !ok || sess.Subject == "" {
				http.Error(w, "sign in required", http.StatusUnauthorized)
				return
			}
			info, err := rp.Userinfo[*oidc.UserInfo](r.Context(), sess.access, oidc.BearerToken, sess.Subject, party)
			if err != nil || info.Claims["role"] != "user" {
				http.Error(w, "access denied", http.StatusForbidden)
				return
			}
			handle(w, r, sess.Subject)
		}
	}
	mux.HandleFunc("POST /personal/notes", personal(func(w http.ResponseWriter, r *http.Request, owner string) {
		var in struct {
			Text, Filename string
			Original       []byte
		}
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8<<20))
		dec.DisallowUnknownFields()
		if r.Header.Get("Content-Type") != "application/json" || dec.Decode(&in) != nil || (in.Original == nil) != (in.Filename == "") {
			http.Error(w, "invalid note", http.StatusBadRequest)
			return
		}
		_, err := db.Exec(r.Context(), `INSERT INTO personal_notes(owner,text,filename,original) VALUES ($1,$2,$3,$4)`, owner, in.Text, in.Filename, in.Original)
		if err != nil {
			http.Error(w, "cannot save note", http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusCreated)
	}))
	mux.HandleFunc("GET /export", personal(func(w http.ResponseWriter, r *http.Request, owner string) {
		if r.URL.RawQuery != "" {
			http.Error(w, "personal exports accept no selectors", http.StatusForbidden)
			return
		}
		rows, err := db.Query(r.Context(), `SELECT id,text,filename,original FROM personal_notes WHERE owner=$1 ORDER BY id`, owner)
		if err != nil {
			http.Error(w, "cannot export", http.StatusInternalServerError)
			return
		}
		defer rows.Close()
		w.Header().Set("Content-Type", "application/zip")
		w.Header().Set("Content-Disposition", `attachment; filename="notes.zip"`)
		z := zip.NewWriter(w)
		type note struct {
			ID       int64  `json:"id"`
			Text     string `json:"text"`
			Filename string `json:"filename,omitempty"`
			Original string `json:"original,omitempty"`
		}
		records := []note{}
		// On failure abort the stream without a ZIP central directory so a
		// partial download can never appear to be a complete export.
		for rows.Next() {
			var n note
			var data []byte
			if rows.Scan(&n.ID, &n.Text, &n.Filename, &data) != nil {
				panic(http.ErrAbortHandler)
			}
			if data != nil {
				n.Original = fmt.Sprintf("originals/%d", n.ID)
				file, err := z.Create(n.Original)
				if err != nil {
					panic(http.ErrAbortHandler)
				}
				if _, err := file.Write(data); err != nil {
					panic(http.ErrAbortHandler)
				}
			}
			records = append(records, n)
		}
		if rows.Err() != nil {
			panic(http.ErrAbortHandler)
		}
		index, err := z.Create("records.json")
		if err != nil || json.NewEncoder(index).Encode(records) != nil || z.Close() != nil {
			panic(http.ErrAbortHandler)
		}
	}))
}
