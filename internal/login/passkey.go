package login

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/go-webauthn/webauthn/protocol"
	"github.com/go-webauthn/webauthn/webauthn"
)

const ceremonyCookie = "gw_webauthn"

// waUser adapts a User and their passkeys to webauthn.User. The WebAuthn user
// handle is the user's random handle, never their ID or email.
type waUser struct {
	u     *User
	creds []webauthn.Credential
}

func (w *waUser) WebAuthnID() []byte                         { return w.u.Handle }
func (w *waUser) WebAuthnName() string                       { return w.u.Email }
func (w *waUser) WebAuthnDisplayName() string                { return w.u.Email }
func (w *waUser) WebAuthnCredentials() []webauthn.Credential { return w.creds }

type ceremony struct {
	data    webauthn.SessionData
	expires time.Time
}

type Passkey struct {
	ID       string
	Name     string
	Created  time.Time
	LastUsed time.Time
}

func (s *Server) waUser(u *User) (*waUser, error) {
	rows, err := s.db.Query(`SELECT credential FROM passkeys WHERE user_id = ?`, u.ID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	o := &waUser{u: u}
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		var c webauthn.Credential
		if err := json.Unmarshal([]byte(raw), &c); err != nil {
			return nil, err
		}
		o.creds = append(o.creds, c)
	}
	return o, rows.Err()
}

func (s *Server) passkeyCount() (int, error) {
	var n int
	err := s.db.QueryRow(`SELECT COUNT(*) FROM passkeys`).Scan(&n)
	return n, err
}

func (s *Server) Passkeys(userID string) ([]Passkey, error) {
	rows, err := s.db.Query(`SELECT id, name, created_at, last_used_at FROM passkeys WHERE user_id = ? ORDER BY created_at`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Passkey
	for rows.Next() {
		var p Passkey
		var created, used int64
		if err := rows.Scan(&p.ID, &p.Name, &created, &used); err != nil {
			return nil, err
		}
		p.Created = time.Unix(created, 0)
		if used > 0 {
			p.LastUsed = time.Unix(used, 0)
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func credID(c *webauthn.Credential) string { return base64.RawURLEncoding.EncodeToString(c.ID) }

// ---- WebAuthn challenge bookkeeping ----

// maxCeremonies bounds the challenges held in memory, since anyone can start
// a passkey sign-in.
const maxCeremonies = 1000

var errBusy = errors.New("too many passkey requests in progress; try again in a few minutes")

func (s *Server) holdCeremony(w http.ResponseWriter, data *webauthn.SessionData) error {
	id := randToken()
	s.mu.Lock()
	now := time.Now()
	for k, c := range s.ceremonies {
		if now.After(c.expires) {
			delete(s.ceremonies, k)
		}
	}
	if len(s.ceremonies) >= maxCeremonies {
		s.mu.Unlock()
		return errBusy
	}
	s.ceremonies[id] = ceremony{data: *data, expires: now.Add(ceremonyTTL)}
	s.mu.Unlock()
	http.SetCookie(w, &http.Cookie{Name: ceremonyCookie, Value: id, Path: "/", MaxAge: int(ceremonyTTL.Seconds()),
		HttpOnly: true, Secure: s.secure, SameSite: http.SameSiteStrictMode})
	return nil
}

// takeCeremony returns the challenge issued to this browser, once.
func (s *Server) takeCeremony(r *http.Request) (*webauthn.SessionData, error) {
	c, err := r.Cookie(ceremonyCookie)
	if err != nil {
		return nil, errors.New("no passkey request in progress; try again")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	cer, ok := s.ceremonies[c.Value]
	delete(s.ceremonies, c.Value)
	if !ok || time.Now().After(cer.expires) {
		return nil, errors.New("passkey request expired; try again")
	}
	return &cer.data, nil
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func jsonErr(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

// ---- Sign in ----

func (s *Server) passkeyLoginBegin(w http.ResponseWriter, r *http.Request) {
	if !s.sameOrigin(r) {
		jsonErr(w, http.StatusForbidden, "cross-origin request refused")
		return
	}
	opts, data, err := s.wa.BeginDiscoverableLogin(webauthn.WithUserVerification(protocol.VerificationRequired))
	if err != nil {
		jsonErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if err := s.holdCeremony(w, data); err != nil {
		jsonErr(w, http.StatusTooManyRequests, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, opts)
}

func (s *Server) passkeyLoginFinish(w http.ResponseWriter, r *http.Request) {
	if !s.sameOrigin(r) {
		jsonErr(w, http.StatusForbidden, "cross-origin request refused")
		return
	}
	data, err := s.takeCeremony(r)
	if err != nil {
		jsonErr(w, http.StatusBadRequest, err.Error())
		return
	}
	var who *User
	handler := func(rawID, userHandle []byte) (webauthn.User, error) {
		u, err := s.userByHandle(userHandle)
		if err != nil {
			return nil, errors.New("passkey is not for an account on this gateway")
		}
		who = u
		return s.waUser(u)
	}
	_, cred, err := s.wa.FinishPasskeyLogin(handler, *data, r)
	if err != nil || who == nil {
		jsonErr(w, http.StatusUnauthorized, "passkey not accepted")
		return
	}
	// Keep the sign counter current so a cloned authenticator shows up.
	if raw, err := json.Marshal(cred); err == nil {
		_, _ = s.db.Exec(`UPDATE passkeys SET credential = ?, last_used_at = ? WHERE id = ? AND user_id = ?`, string(raw), time.Now().Unix(), credID(cred), who.ID)
	}
	if err := s.startSession(w, who.ID, "passkey"); err != nil {
		jsonErr(w, http.StatusInternalServerError, "server error")
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"ok": "signed in"})
}

// ---- Manage passkeys (needs an existing sign-in) ----

func (s *Server) registerBegin(w http.ResponseWriter, r *http.Request) {
	if !s.sameOrigin(r) {
		jsonErr(w, http.StatusForbidden, "cross-origin request refused")
		return
	}
	o, err := s.waUser(UserFrom(r.Context()))
	if err != nil {
		jsonErr(w, http.StatusInternalServerError, "server error")
		return
	}
	exclude := make([]protocol.CredentialDescriptor, len(o.creds))
	for i, c := range o.creds {
		exclude[i] = c.Descriptor()
	}
	opts, data, err := s.wa.BeginRegistration(o,
		webauthn.WithAuthenticatorSelection(protocol.AuthenticatorSelection{
			ResidentKey: protocol.ResidentKeyRequirementRequired, RequireResidentKey: protocol.ResidentKeyRequired(),
			UserVerification: protocol.VerificationRequired,
		}),
		webauthn.WithExclusions(exclude))
	if err != nil {
		jsonErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if err := s.holdCeremony(w, data); err != nil {
		jsonErr(w, http.StatusTooManyRequests, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, opts)
}

func (s *Server) registerFinish(w http.ResponseWriter, r *http.Request) {
	if !s.sameOrigin(r) {
		jsonErr(w, http.StatusForbidden, "cross-origin request refused")
		return
	}
	data, err := s.takeCeremony(r)
	if err != nil {
		jsonErr(w, http.StatusBadRequest, err.Error())
		return
	}
	o, err := s.waUser(UserFrom(r.Context()))
	if err != nil {
		jsonErr(w, http.StatusInternalServerError, "server error")
		return
	}
	cred, err := s.wa.FinishRegistration(o, *data, r)
	if err != nil {
		jsonErr(w, http.StatusBadRequest, "passkey not saved: "+err.Error())
		return
	}
	name := strings.TrimSpace(r.URL.Query().Get("name"))
	if name == "" {
		name = "Passkey added " + time.Now().UTC().Format("2006-01-02")
	}
	if len(name) > 80 {
		name = name[:80]
	}
	raw, _ := json.Marshal(cred)
	if _, err := s.db.Exec(`INSERT INTO passkeys (id, name, credential, created_at, user_id) VALUES (?, ?, ?, ?, ?)`,
		credID(cred), name, string(raw), time.Now().Unix(), o.u.ID); err != nil {
		jsonErr(w, http.StatusInternalServerError, "server error")
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"ok": "saved"})
}

func (s *Server) deletePasskey(w http.ResponseWriter, r *http.Request) {
	if !s.sameOrigin(r) {
		http.Error(w, "cross-origin request refused", http.StatusForbidden)
		return
	}
	if _, err := s.db.Exec(`DELETE FROM passkeys WHERE id = ? AND user_id = ?`, r.FormValue("id"), UserFrom(r.Context()).ID); err != nil {
		http.Error(w, "server error", http.StatusInternalServerError)
		return
	}
	http.Redirect(w, r, "/account/passkeys", http.StatusSeeOther)
}
