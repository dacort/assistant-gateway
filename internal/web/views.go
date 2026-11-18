package web

import "time"

// This file is the contract between the gateway and its themes. Every
// template gets a Page; .Data holds the view for that page, listed below
// by page name. Add fields freely; renaming or removing one breaks
// themes people have written, so treat that like an API change.

// Page is what every template receives.
type Page struct {
	Name  string    // page name, e.g. "account"
	Title string    // for <title> and the heading
	Path  string    // request path, for highlighting nav
	Me    *Viewer   // the signed-in user; nil on sign-in pages
	Error string    // a message to show above the page, if any
	Theme ThemeInfo // the theme rendering this page
	Data  any       // the page's view, below
}

type ThemeInfo struct {
	Name        string
	Stylesheets []string // each theme's static/theme.css, base first
}

type Viewer struct {
	Email   string
	IsOwner bool
}

// ---- Sign-in pages (internal/login) ----

// "login"
type LoginView struct {
	Next     string // where to go after signing in
	Email    bool   // email links are available
	Password bool   // the owner can use the admin password
}

// "message": a page with only a title and a sentence.
type MessageView struct {
	Message string
	Retry   bool // offer a link back to sign-in
}

// "setup": creating the owner account.
type SetupView struct {
	Next     string
	Email    string // prefilled address (OWNER_EMAIL, or what was typed)
	Password bool   // ADMIN_PASSWORD is required
	Mail     bool   // setup finishes by email link
}

// "invite": accepting an invitation.
type InviteView struct {
	Email string
	Token string
}

// "confirm": the button that uses an emailed sign-in link.
type ConfirmView struct {
	Token string
}

// "passkeys"
type PasskeysView struct {
	Email    string
	Passkeys []Passkey
}

type Passkey struct {
	ID       string
	Name     string
	Created  time.Time
	LastUsed time.Time // zero if never used
}

// "household" (owner only)
type HouseholdView struct {
	Members []Member
	Invites []Invite
	Link    string // a just-created invite link, shown once
	Mail    bool   // invites are also emailed
}

type Member struct {
	ID     string
	Email  string
	Role   string // "owner" or "member"
	Joined time.Time
}

type Invite struct {
	Email   string
	Expires time.Time
	Hash    string // identifies the invite for cancelling
}

// ---- Account pages (internal/admin) ----

// "account": the signed-in user's connections and assistants.
type AccountView struct {
	GoogleConfigured bool
	GoogleAccounts   []GoogleAccount
	GitHub           GitHubStatus
	Approvals        []PendingApproval
	Assistants       []Assistant
	AuditPath        string // the activity page, filter with ?client=<ID>
	RevokePath       string // POST client_id here to disconnect an assistant
}

type GoogleAccount struct {
	ID        string
	Account   string // email address
	Name      string
	Default   bool
	Connected time.Time
}

type GitHubStatus struct {
	Configured bool
	Login      string
	Source     string // "token" (user's own), "GITHUB_TOKEN" (gateway's), or ""
	CanStore   bool   // users can save their own token
}

type PendingApproval struct {
	ID         string
	ClientName string
	Rule       string
	Subject    string
}

type Assistant struct {
	ID         string
	Name       string
	Registered string
	Calls      int
	LastCall   time.Time // zero if never called
}

// "audit": the activity log.
type AuditView struct {
	Heading   string
	Client    string // client ID filter, if any
	AuditPath string
	Entries   []AuditEntry
}

type AuditEntry struct {
	Time       time.Time
	ClientID   string
	ClientName string
	Profile    string
	Tool       string
	Args       string
	Decision   string // allow | deny | error | withheld | approved | denied
	Reason     string
	Items      int
	Bytes      int
	Redactions string
	DurationMS int64
}

// "approval": releasing one withheld item. Locked: themes restyle it but
// the body is always base's.
type ApprovalView struct {
	ID         string
	ClientName string
	ClientID   string
	Tool       string
	Rule       string
	Summary    map[string]string
	Status     string // pending | approved | denied | expired
	Grant      string // how long an approval lasts
}

// "consent": an assistant asking to connect. Locked like "approval".
type ConsentView struct {
	ClientName string
	ClientID   string
	Redirect   string
	SignedIn   bool
	LoginURL   string
	Hidden     map[string]string // form fields to post back
}
