package api

import (
	"context"
	"errors"
	"net/http"
	"os"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/arthursyberg/OllinOne/internal/backup"
	"github.com/arthursyberg/OllinOne/internal/identity"
	"github.com/arthursyberg/OllinOne/internal/tunnel"
)

// The Recovery Kit: recovering the sole Admin with the printed page alone,
// and, for the signed-in Admin, making a new one.
//
//	POST /recovery                  {"recoveryCode", "password"}: answers a token and the
//	                                new recovery code; nothing changes yet
//	POST /recovery/complete         {"recoveryToken", "recoveryCode"}: the new code typed
//	                                back, so the Admin is reset and signed in
//	GET  /recovery-kit              (Admin) whether the backup key was saved
//	POST /recovery-kit/saved        (Admin) {"backupKey"}: it was
//	POST /recovery-kit/new          (Admin) {"password"}: answers a token and a whole new
//	                                Kit, backup key included; the one before still works
//	POST /recovery-kit/new/complete (Admin) {"kitToken", "recoveryCode"}: the new code
//	                                typed back, so the code before stops working, and each
//	                                Backup Destination is given the new backup key from now
//	                                on: GET /backups/destinations says which still wait
func (s *server) routesRecoveryKit(mux *http.ServeMux) {
	mux.HandleFunc("POST "+Prefix+"/recovery", s.startRecovery)
	mux.HandleFunc("POST "+Prefix+"/recovery/complete", s.completeRecovery)
	mux.HandleFunc("POST "+Prefix+"/recovery-kit/new", s.adminOnly(s.startNewKit))
	mux.HandleFunc("POST "+Prefix+"/recovery-kit/new/complete", s.adminOnly(s.completeNewKit))
	if s.Backup == nil {
		return
	}
	mux.HandleFunc("GET "+Prefix+"/recovery-kit", s.adminOnly(s.getRecoveryKit))
	mux.HandleFunc("POST "+Prefix+"/recovery-kit/saved", s.adminOnly(s.recoveryKitSaved))
}

// recoveryKitJSON is what a Recovery Kit's page prints: the keys, and what
// someone who never ran the Hub needs to use them.
type recoveryKitJSON struct {
	AdminUsername string `json:"adminUsername"`
	// HubURLs are the Hub's addresses: on the home network, through the
	// Tunnel, or both.
	HubURLs         []string `json:"hubUrls,omitempty"`
	RecoveryCode    string   `json:"recoveryCode"`
	BackupKey       string   `json:"backupKey,omitempty"`
	DiskRecoveryKey string   `json:"diskRecoveryKey,omitempty"`
}

// codeOnlyKit is the Kit's page when only its recovery code is new.
func (s *server) codeOnlyKit(r *http.Request, username, code string) recoveryKitJSON {
	kit := recoveryKitJSON{AdminUsername: username, RecoveryCode: code}
	// A page without addresses still recovers the Hub, and by now the code
	// before this one may be gone, so failing here would lock it.
	st, err := s.Tunnel.Status(r.Context())
	if err != nil {
		if s.Log != nil {
			s.Log.Error("reading the Hub's addresses for the Recovery Kit", "err", err)
		}
		return kit
	}
	if st.Domain != "" {
		kit.HubURLs = append(kit.HubURLs, tunnel.HubURL(st.Domain))
	}
	if st.Local && s.LocalURL != "" {
		kit.HubURLs = append(kit.HubURLs, s.LocalURL)
	}
	return kit
}

// fullKit is the whole Kit, with the keys this Hub has.
func (s *server) fullKit(r *http.Request, username, code string) recoveryKitJSON {
	kit := s.codeOnlyKit(r, username, code)
	kit.DiskRecoveryKey = s.diskRecoveryKey()
	if s.Backup != nil {
		kit.BackupKey = s.Backup.Key()
	}
	return kit
}

// diskRecoveryKey is the data disk's recovery key the Core installer left
// for the Recovery Kit, or "" when the Core does not manage disk
// encryption or there is none (the Hub is not running on a Core).
func (s *server) diskRecoveryKey() string {
	if !s.CoreManagesDisk || s.DiskRecoveryKeyFile == "" {
		return ""
	}
	b, err := os.ReadFile(s.DiskRecoveryKeyFile)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) && s.Log != nil {
			s.Log.Error("reading the disk recovery key", "path", s.DiskRecoveryKeyFile, "err", err)
		}
		return ""
	}
	return strings.TrimSpace(string(b))
}

func (s *server) startRecovery(w http.ResponseWriter, r *http.Request) {
	var in struct {
		RecoveryCode string `json:"recoveryCode"`
		Password     string `json:"password"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	p, err := s.Identity.StartRecovery(r.Context(), in.RecoveryCode, in.Password)
	if err != nil {
		s.identityError(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"recoveryToken": p.Token,
		"recoveryKit":   s.codeOnlyKit(r, p.Username, p.RecoveryCode),
	})
}

func (s *server) completeRecovery(w http.ResponseWriter, r *http.Request) {
	var in struct {
		RecoveryToken string `json:"recoveryToken"`
		RecoveryCode  string `json:"recoveryCode"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	session, err := s.Identity.CompleteRecovery(r.Context(), in.RecoveryToken, in.RecoveryCode, r.UserAgent(), s.OIDC.RevokeUser)
	if err != nil {
		s.identityError(w, r, err)
		return
	}
	setSessionCookie(w, session)
	writeJSON(w, http.StatusOK, toSessionJSON(session.User))
}

func (s *server) startNewKit(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Password string `json:"password"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	var p identity.PendingKit
	var backupKey string
	begin := func(keyHash []byte) (err error) {
		p, err = s.Identity.StartNewKit(r.Context(), currentUser(r), in.Password, keyHash)
		return err
	}
	var err error
	if s.Backup == nil {
		err = begin(nil)
	} else {
		backupKey, err = s.Backup.ProposeKey(r.Context(), begin)
	}
	if errors.Is(err, backup.ErrKeyChanging) {
		writeError(w, http.StatusConflict, "kit_in_progress",
			"the Hub is still putting your last new Recovery Kit in force; try again in a few minutes")
		return
	}
	if err != nil {
		s.identityError(w, r, err)
		return
	}
	kit := s.fullKit(r, p.Username, p.RecoveryCode)
	kit.BackupKey = backupKey
	writeJSON(w, http.StatusCreated, map[string]any{"kitToken": p.Token, "recoveryKit": kit})
}

func (s *server) completeNewKit(w http.ResponseWriter, r *http.Request) {
	var in struct {
		KitToken     string `json:"kitToken"`
		RecoveryCode string `json:"recoveryCode"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	if err := s.Identity.CompleteNewKit(r.Context(), currentUser(r), in.KitToken, in.RecoveryCode, s.adoptKey); err != nil {
		s.identityError(w, r, err)
		return
	}
	if s.Backup != nil {
		s.Backup.SynchronizeKeys()
	}
	w.WriteHeader(http.StatusNoContent)
}

// adoptKey puts a new Kit's backup key in force with its code.
func (s *server) adoptKey(ctx context.Context, tx pgx.Tx, keyHash []byte) error {
	if s.Backup == nil {
		return identity.ErrRecoveryNotStarted
	}
	err := s.Backup.AdoptKey(ctx, tx, keyHash)
	if errors.Is(err, backup.ErrNoNewKey) {
		return identity.ErrRecoveryNotStarted
	}
	return err
}

// markKeySaved records that the Admin confirmed saving a whole Kit, backup
// key included.
func (s *server) markKeySaved(r *http.Request) {
	if s.Backup == nil {
		return
	}
	if err := s.Backup.MarkKeySaved(r.Context()); err != nil && s.Log != nil {
		s.Log.Error("recording the saved backup key", "err", err)
	}
}

// getRecoveryKit answers whether the Recovery Kit needs updating: until an
// Admin confirms saving the backup encryption key, it answers that key, so
// it can be saved.
func (s *server) getRecoveryKit(w http.ResponseWriter, r *http.Request) {
	saved, err := s.Backup.KeySaved(r.Context())
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	out := map[string]any{"backupKeySaved": saved}
	if !saved {
		// Only the part of the Kit that is new; the rest was shown once,
		// at setup.
		out["backupKey"] = s.Backup.Key()
	}
	writeJSON(w, http.StatusOK, out)
}

// recoveryKitSaved records that an Admin saved the backup key, which they
// type back: {"backupKey": "..."}.
func (s *server) recoveryKitSaved(w http.ResponseWriter, r *http.Request) {
	var in struct {
		BackupKey string `json:"backupKey"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	err := s.Backup.ConfirmKeySaved(r.Context(), in.BackupKey)
	if errors.Is(err, backup.ErrWrongKey) {
		writeError(w, http.StatusUnprocessableEntity, "wrong_backup_key",
			"that is not the backup key: type it as your Recovery Kit shows it")
		return
	}
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"backupKeySaved": true})
}
