package login

import (
	"context"
	"crypto/tls"
	"fmt"
	"net"
	"net/http"
	"net/smtp"
	"slices"
	"strings"
	"time"

	"github.com/dacort/assistant-gateway/internal/web"
)

// Mailer sends the sign-in email.
type Mailer interface {
	Send(ctx context.Context, to, subject, body string) error
}

// SMTP sends through any SMTP server: port 465 uses TLS from the start,
// anything else upgrades with STARTTLS (required, so credentials and links
// never cross the network in the clear). The one exception is a relay on
// this machine (localhost), which may skip TLS, as net/smtp also allows.
type SMTP struct {
	Host, Port, Username, Password, From string
}

func (m *SMTP) Send(ctx context.Context, to, subject, body string) error {
	addr := net.JoinHostPort(m.Host, m.Port)
	d := &net.Dialer{Timeout: 10 * time.Second}
	var conn net.Conn
	var err error
	if m.Port == "465" {
		conn, err = tls.DialWithDialer(d, "tcp", addr, &tls.Config{ServerName: m.Host})
	} else {
		conn, err = d.DialContext(ctx, "tcp", addr)
	}
	if err != nil {
		return err
	}
	c, err := smtp.NewClient(conn, m.Host)
	if err != nil {
		conn.Close()
		return err
	}
	defer c.Close()
	if m.Port != "465" {
		if ok, _ := c.Extension("STARTTLS"); ok {
			if err := c.StartTLS(&tls.Config{ServerName: m.Host}); err != nil {
				return err
			}
		} else if !isLoopback(m.Host) {
			return fmt.Errorf("smtp: %s does not offer STARTTLS", m.Host)
		}
	}
	if m.Username != "" {
		if err := c.Auth(smtp.PlainAuth("", m.Username, m.Password, m.Host)); err != nil {
			return err
		}
	}
	if err := c.Mail(m.From); err != nil {
		return err
	}
	if err := c.Rcpt(to); err != nil {
		return err
	}
	wc, err := c.Data()
	if err != nil {
		return err
	}
	msg := "From: " + m.From + "\r\nTo: " + to + "\r\nSubject: " + subject +
		"\r\nMIME-Version: 1.0\r\nContent-Type: text/plain; charset=utf-8\r\n\r\n" +
		strings.ReplaceAll(body, "\n", "\r\n")
	if _, err := wc.Write([]byte(msg)); err != nil {
		return err
	}
	if err := wc.Close(); err != nil {
		return err
	}
	return c.Quit()
}

// allowSend limits sign-in emails to 5 per 15 minutes, so the form can't be
// used to flood the owner's inbox.
func isLoopback(host string) bool {
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func (s *Server) allowSend() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	cutoff := time.Now().Add(-15 * time.Minute)
	s.sends = slices.DeleteFunc(s.sends, func(t time.Time) bool { return t.Before(cutoff) })
	if len(s.sends) >= 5 {
		return false
	}
	s.sends = append(s.sends, time.Now())
	return true
}

func (s *Server) sendLink(w http.ResponseWriter, r *http.Request) {
	if !s.EmailEnabled() {
		http.Error(w, "email sign-in is not set up", http.StatusNotFound)
		return
	}
	if !s.sameOrigin(r) {
		http.Error(w, "cross-origin request refused", http.StatusForbidden)
		return
	}
	email := strings.TrimSpace(r.FormValue("email"))
	next := safeNext(r.FormValue("next"))
	// Same answer whether or not the address has an account, so the form
	// doesn't reveal who uses the gateway.
	u, err := s.userByEmail(email)
	if err != nil {
		s.checkEmail(w, r)
		return
	}
	s.emailLink(w, r, u.Email, u.ID, next)
}

func (s *Server) checkEmail(w http.ResponseWriter, r *http.Request) {
	s.render(w, r, http.StatusOK, "message", "Check your email", "", web.MessageView{Message: "If that address has an account here, a sign-in link is on its way. It works once and expires in 15 minutes."})
}

// emailLink sends a one-time sign-in link. An empty userID means the link
// finishes /setup, creating the owner with this address.
func (s *Server) emailLink(w http.ResponseWriter, r *http.Request, email, userID, next string) {
	if !s.allowSend() {
		s.render(w, r, http.StatusTooManyRequests, "message", "Slow down", "", web.MessageView{Message: "Too many sign-in emails in the last 15 minutes. Use the last one, or try again later."})
		return
	}
	tok := randToken()
	if _, err := s.db.Exec(`INSERT INTO email_links (token_hash, next, expires_at, user_id, email) VALUES (?, ?, ?, ?, ?)`,
		hash(tok), next, time.Now().Add(linkTTL).Unix(), userID, email); err != nil {
		http.Error(w, "server error", http.StatusInternalServerError)
		return
	}
	link := s.origin + "/login/email?token=" + tok
	body := "Someone (hopefully you) asked to sign in to your assistant gateway.\n\n" +
		"Sign in: " + link + "\n\nThe link works once and expires in 15 minutes. " +
		"If you didn't ask for it, ignore this email."
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	if err := s.cfg.Mailer.Send(ctx, email, "Sign in to your assistant gateway", body); err != nil {
		s.render(w, r, http.StatusBadGateway, "message", "Couldn't send the email", "", web.MessageView{Message: "The mail server refused the message: " + err.Error()})
		return
	}
	s.checkEmail(w, r)
}

// confirmLink shows a button instead of signing in on GET, because mail
// scanners open links in emails and would otherwise use them up.
func (s *Server) confirmLink(w http.ResponseWriter, r *http.Request) {
	s.render(w, r, http.StatusOK, "confirm", "Sign in", "", web.ConfirmView{Token: r.URL.Query().Get("token")})
}

func (s *Server) useLink(w http.ResponseWriter, r *http.Request) {
	if !s.sameOrigin(r) {
		http.Error(w, "cross-origin request refused", http.StatusForbidden)
		return
	}
	h := hash(r.FormValue("token"))
	var next, userID, email string
	var exp int64
	err := s.db.QueryRow(`DELETE FROM email_links WHERE token_hash = ? RETURNING next, expires_at, user_id, email`, h).Scan(&next, &exp, &userID, &email)
	_, _ = s.db.Exec(`DELETE FROM email_links WHERE expires_at < ?`, time.Now().Unix())
	if err != nil || time.Now().Unix() >= exp {
		s.render(w, r, http.StatusBadRequest, "message", "Link expired", "", web.MessageView{Message: "That sign-in link was already used or has expired. Ask for a new one.", Retry: true})
		return
	}
	if userID == "" { // finishing /setup
		u, err := s.createUser(email, RoleOwner)
		if err != nil {
			s.render(w, r, http.StatusBadRequest, "message", "Setup failed", "", web.MessageView{Message: err.Error()})
			return
		}
		userID = u.ID
	} else if _, err := s.User(userID); err != nil {
		s.render(w, r, http.StatusBadRequest, "message", "Account removed", "", web.MessageView{Message: "That account no longer exists.", Retry: true})
		return
	}
	if err := s.startSession(w, userID, "email"); err != nil {
		http.Error(w, "server error", http.StatusInternalServerError)
		return
	}
	http.Redirect(w, r, safeNext(next), http.StatusSeeOther)
}
