package login

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"database/sql"
	"encoding/hex"
	"errors"
	"net/http"
	"net/mail"
	"strings"
	"time"
)

const (
	RoleOwner  = "owner"
	RoleMember = "member"
	inviteTTL  = 7 * 24 * time.Hour
)

// legacyOwnerHandle is the WebAuthn user handle passkeys got before there
// were users. The owner keeps it so those passkeys still sign in.
var legacyOwnerHandle = []byte("assistant-gateway-owner")

type User struct {
	ID      string
	Email   string
	Role    string
	Handle  []byte
	Created time.Time
}

func (u *User) IsOwner() bool { return u != nil && u.Role == RoleOwner }

type ctxKey struct{}

// WithUser and UserFrom carry the signed-in user through a request.
func WithUser(ctx context.Context, u *User) context.Context {
	return context.WithValue(ctx, ctxKey{}, u)
}

func UserFrom(ctx context.Context) *User {
	u, _ := ctx.Value(ctxKey{}).(*User)
	return u
}

const userCols = `id, email, role, handle, created_at`

func scanUser(row interface{ Scan(...any) error }) (*User, error) {
	var u User
	var created int64
	if err := row.Scan(&u.ID, &u.Email, &u.Role, &u.Handle, &created); err != nil {
		return nil, err
	}
	u.Created = time.Unix(created, 0)
	return &u, nil
}

var ErrNoUser = errors.New("no such user")

func (s *Server) User(id string) (*User, error) {
	u, err := scanUser(s.db.QueryRow(`SELECT `+userCols+` FROM users WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNoUser
	}
	return u, err
}

func (s *Server) userByEmail(email string) (*User, error) {
	u, err := scanUser(s.db.QueryRow(`SELECT `+userCols+` FROM users WHERE email = ?`, strings.TrimSpace(email)))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNoUser
	}
	return u, err
}

func (s *Server) userByHandle(h []byte) (*User, error) {
	u, err := scanUser(s.db.QueryRow(`SELECT `+userCols+` FROM users WHERE handle = ?`, h))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNoUser
	}
	return u, err
}

// Owner returns the owner, or nil before /setup has run.
func (s *Server) Owner() (*User, error) {
	u, err := scanUser(s.db.QueryRow(`SELECT `+userCols+` FROM users WHERE role = ?`, RoleOwner))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return u, err
}

// OwnerID is "" before there is an owner.
func (s *Server) OwnerID() string {
	if o, err := s.Owner(); err == nil && o != nil {
		return o.ID
	}
	return ""
}

// UserEmail looks up a live user's address; ok is false once the user is removed.
func (s *Server) UserEmail(id string) (email string, ok bool) {
	u, err := s.User(id)
	if err != nil {
		return "", false
	}
	return u.Email, true
}

func (s *Server) Users() ([]User, error) {
	rows, err := s.db.Query(`SELECT ` + userCols + ` FROM users ORDER BY role = 'owner' DESC, created_at`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []User
	for rows.Next() {
		u, err := scanUser(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *u)
	}
	return out, rows.Err()
}

func validEmail(e string) bool {
	a, err := mail.ParseAddress(e)
	return err == nil && a.Address == e
}

func newUserID() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return "usr_" + hex.EncodeToString(b)
}

// createUser adds a user. The owner is created only once, by setup, and
// adopts any passkeys registered before users existed.
func (s *Server) createUser(email, role string) (*User, error) {
	email = strings.TrimSpace(email)
	if !validEmail(email) {
		return nil, errors.New("that doesn't look like an email address")
	}
	handle := make([]byte, 32)
	_, _ = rand.Read(handle)
	if role == RoleOwner {
		handle = legacyOwnerHandle
	}
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if role == RoleOwner {
		var n int
		if err := tx.QueryRow(`SELECT COUNT(*) FROM users WHERE role = ?`, RoleOwner).Scan(&n); err != nil {
			return nil, err
		}
		if n > 0 {
			return nil, errors.New("this gateway already has an owner")
		}
	}
	id := newUserID()
	if _, err := tx.Exec(`INSERT INTO users (`+userCols+`) VALUES (?, ?, ?, ?, ?)`, id, email, role, handle, time.Now().Unix()); err != nil {
		if strings.Contains(err.Error(), "UNIQUE") {
			return nil, errors.New("there's already an account for " + email)
		}
		return nil, err
	}
	if role == RoleOwner {
		if _, err := tx.Exec(`UPDATE passkeys SET user_id = ? WHERE user_id = ''`, id); err != nil {
			return nil, err
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	if role == RoleOwner && s.OnOwnerCreated != nil {
		s.OnOwnerCreated(id)
	}
	return s.User(id)
}

// RemoveUser deletes a member with their passkeys and sessions, then lets the
// rest of the gateway drop their tokens and connections. The owner stays.
func (s *Server) RemoveUser(id string) error {
	u, err := s.User(id)
	if err != nil {
		return err
	}
	if u.IsOwner() {
		return errors.New("the owner can't be removed")
	}
	for _, q := range []string{`DELETE FROM passkeys WHERE user_id = ?`, `DELETE FROM sessions WHERE user_id = ?`,
		`DELETE FROM email_links WHERE user_id = ?`, `DELETE FROM users WHERE id = ?`} {
		if _, err := s.db.Exec(q, id); err != nil {
			return err
		}
	}
	if s.OnRemoveUser != nil {
		s.OnRemoveUser(id)
	}
	return nil
}

// ---- First run: the first account is the owner ----

func (s *Server) setupPage(w http.ResponseWriter, r *http.Request) {
	if o, _ := s.Owner(); o != nil {
		http.Redirect(w, r, "/login", http.StatusSeeOther)
		return
	}
	s.render(w, http.StatusOK, "setup", map[string]any{"Title": "Set up your gateway", "Next": setupNext(r.URL.Query().Get("next")),
		"Email": s.cfg.OwnerEmail, "Password": s.cfg.CheckPassword != nil, "Code": s.needsSetupCode(), "Mail": s.EmailEnabled()})
}

// setupNext is where setup lands: back where sign-in was asked for (such as
// an assistant's consent page), or else adding a first passkey.
func setupNext(next string) string {
	if next == "" {
		return ""
	}
	return safeNext(next)
}

// needsSetupCode: with no admin password, the setup code from the server log
// proves the person at /setup runs the gateway.
func (s *Server) needsSetupCode() bool {
	return s.cfg.CheckPassword == nil && s.cfg.SetupCode != ""
}

// setup creates the owner. What proves you may claim the gateway depends on
// configuration: the admin password if one is set; otherwise a link sent to
// the address (which must be OWNER_EMAIL, if set); otherwise nothing, like
// most self-hosted apps, where whoever finishes setup first is the admin.
func (s *Server) setup(w http.ResponseWriter, r *http.Request) {
	if !s.sameOrigin(r) {
		http.Error(w, "cross-origin request refused", http.StatusForbidden)
		return
	}
	if o, _ := s.Owner(); o != nil {
		http.Redirect(w, r, "/login", http.StatusSeeOther)
		return
	}
	email := strings.TrimSpace(r.FormValue("email"))
	next := setupNext(r.FormValue("next"))
	dest := next
	if dest == "" {
		dest = "/account/passkeys"
	}
	fail := func(msg string) {
		s.render(w, http.StatusBadRequest, "setup", map[string]any{"Title": "Set up your gateway", "Error": msg, "Next": next,
			"Email": email, "Password": s.cfg.CheckPassword != nil, "Code": s.needsSetupCode(), "Mail": s.EmailEnabled()})
	}
	if !validEmail(email) {
		fail("Enter a valid email address.")
		return
	}
	if s.cfg.OwnerEmail != "" && !strings.EqualFold(email, s.cfg.OwnerEmail) {
		fail("This gateway is set up for a different owner address (OWNER_EMAIL).")
		return
	}
	switch {
	case s.cfg.CheckPassword != nil:
		if !s.cfg.CheckPassword(r.FormValue("password")) {
			fail("Wrong admin password, or too many attempts.")
			return
		}
	case s.needsSetupCode():
		code := strings.ToLower(strings.TrimSpace(r.FormValue("setup_code")))
		if subtle.ConstantTimeCompare([]byte(code), []byte(s.cfg.SetupCode)) != 1 {
			fail("Wrong setup code. It's in the gateway's server log.")
			return
		}
		if s.EmailEnabled() {
			s.emailLink(w, r, email, "", dest)
			return
		}
	case s.EmailEnabled():
		s.emailLink(w, r, email, "", dest)
		return
	}
	u, err := s.createUser(email, RoleOwner)
	if err != nil {
		fail(err.Error())
		return
	}
	if err := s.startSession(w, u.ID, "setup"); err != nil {
		http.Error(w, "server error", http.StatusInternalServerError)
		return
	}
	http.Redirect(w, r, dest, http.StatusSeeOther)
}

// ---- Invites ----

type Invite struct {
	Email   string
	Expires time.Time
	Hash    string
}

func (s *Server) Invites() ([]Invite, error) {
	_, _ = s.db.Exec(`DELETE FROM invites WHERE expires_at < ?`, time.Now().Unix())
	rows, err := s.db.Query(`SELECT email, expires_at, token_hash FROM invites ORDER BY created_at`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Invite
	for rows.Next() {
		var i Invite
		var exp int64
		if err := rows.Scan(&i.Email, &exp, &i.Hash); err != nil {
			return nil, err
		}
		i.Expires = time.Unix(exp, 0)
		out = append(out, i)
	}
	return out, rows.Err()
}

func (s *Server) usersPage(w http.ResponseWriter, r *http.Request) {
	s.renderUsers(w, http.StatusOK, "", "")
}

func (s *Server) renderUsers(w http.ResponseWriter, status int, link, errMsg string) {
	users, err := s.Users()
	if err != nil {
		http.Error(w, "server error", http.StatusInternalServerError)
		return
	}
	invites, _ := s.Invites()
	s.render(w, status, "users", map[string]any{"Title": "Users", "Users": users, "Invites": invites,
		"Link": link, "Error": errMsg, "Mail": s.EmailEnabled()})
}

func (s *Server) invite(w http.ResponseWriter, r *http.Request) {
	if !s.sameOrigin(r) {
		http.Error(w, "cross-origin request refused", http.StatusForbidden)
		return
	}
	email := strings.TrimSpace(r.FormValue("email"))
	if !validEmail(email) {
		s.renderUsers(w, http.StatusBadRequest, "", "Enter a valid email address.")
		return
	}
	if _, err := s.userByEmail(email); err == nil {
		s.renderUsers(w, http.StatusBadRequest, "", email+" already has an account.")
		return
	}
	tok := randToken()
	now := time.Now()
	if _, err := s.db.Exec(`INSERT INTO invites VALUES (?, ?, ?, ?)`, hash(tok), email, now.Unix(), now.Add(inviteTTL).Unix()); err != nil {
		http.Error(w, "server error", http.StatusInternalServerError)
		return
	}
	link := s.origin + "/invite?token=" + tok
	if s.EmailEnabled() {
		inviter := ""
		if u := UserFrom(r.Context()); u != nil {
			inviter = u.Email + " invited you"
		} else {
			inviter = "You've been invited"
		}
		body := inviter + " to their private assistant gateway, which lets AI assistants like Claude and ChatGPT read your mail and calendar under rules you can see.\n\n" +
			"Accept: " + link + "\n\nThe link works once and expires in 7 days."
		if err := s.cfg.Mailer.Send(r.Context(), email, "You're invited to an assistant gateway", body); err != nil {
			s.renderUsers(w, http.StatusOK, link, "The invite was created but the email failed ("+err.Error()+"). Send the link yourself.")
			return
		}
	}
	s.renderUsers(w, http.StatusOK, link, "")
}

func (s *Server) revokeInvite(w http.ResponseWriter, r *http.Request) {
	if !s.sameOrigin(r) {
		http.Error(w, "cross-origin request refused", http.StatusForbidden)
		return
	}
	_, _ = s.db.Exec(`DELETE FROM invites WHERE token_hash = ?`, r.FormValue("hash"))
	http.Redirect(w, r, "/account/household", http.StatusSeeOther)
}

func (s *Server) removeUser(w http.ResponseWriter, r *http.Request) {
	if !s.sameOrigin(r) {
		http.Error(w, "cross-origin request refused", http.StatusForbidden)
		return
	}
	if err := s.RemoveUser(r.FormValue("id")); err != nil {
		s.renderUsers(w, http.StatusBadRequest, "", err.Error())
		return
	}
	http.Redirect(w, r, "/account/household", http.StatusSeeOther)
}

func (s *Server) invitePage(w http.ResponseWriter, r *http.Request) {
	tok := r.URL.Query().Get("token")
	var email string
	var exp int64
	err := s.db.QueryRow(`SELECT email, expires_at FROM invites WHERE token_hash = ?`, hash(tok)).Scan(&email, &exp)
	if err != nil || time.Now().Unix() >= exp {
		s.render(w, http.StatusBadRequest, "message", map[string]any{"Title": "Invite expired",
			"Message": "That invite was already used or has expired. Ask for a new one."})
		return
	}
	s.render(w, http.StatusOK, "invite", map[string]any{"Title": "Join", "Email": email, "Token": tok})
}

// acceptInvite creates the account and signs it in; the next stop is adding
// a passkey. Like email links, it needs a POST so link scanners can't use it.
func (s *Server) acceptInvite(w http.ResponseWriter, r *http.Request) {
	if !s.sameOrigin(r) {
		http.Error(w, "cross-origin request refused", http.StatusForbidden)
		return
	}
	var email string
	var exp int64
	err := s.db.QueryRow(`DELETE FROM invites WHERE token_hash = ? RETURNING email, expires_at`, hash(r.FormValue("token"))).Scan(&email, &exp)
	if err != nil || time.Now().Unix() >= exp {
		s.render(w, http.StatusBadRequest, "message", map[string]any{"Title": "Invite expired",
			"Message": "That invite was already used or has expired. Ask for a new one."})
		return
	}
	u, err := s.createUser(email, RoleMember)
	if err != nil {
		s.render(w, http.StatusBadRequest, "message", map[string]any{"Title": "Couldn't create the account", "Message": err.Error()})
		return
	}
	if err := s.startSession(w, u.ID, "invite"); err != nil {
		http.Error(w, "server error", http.StatusInternalServerError)
		return
	}
	http.Redirect(w, r, "/account/passkeys", http.StatusSeeOther)
}
