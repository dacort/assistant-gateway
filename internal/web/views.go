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

// "privacy" and "terms": public pages to link from the Google OAuth
// consent screen's Branding settings.
type LegalView struct {
	Contact string // CONTACT_EMAIL, else OWNER_EMAIL; may be ""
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
	MCPURL           string // the URL to add to an assistant
	AuditPath        string // the activity page, filter with ?client=<ID>
	RevokePath       string // POST client_id here to disconnect an assistant
}

type GoogleAccount struct {
	ID        string
	Account   string // email address
	Name      string
	Default   bool
	Connected time.Time
	// NeedsReconnect: Google refused the stored token (expired or revoked);
	// reconnect at /account/google?account=<Account>.
	NeedsReconnect bool
	// Services the account granted ("Gmail", "Calendar"), in display order.
	Granted []string
	// NotGranted: services the user asked for that Google didn't grant
	// (unticked on the consent screen).
	NotGranted []string
	// Add lists the services the account could still allow, each with the
	// link that asks Google for just that service.
	Add []GoogleAdd
}

type GoogleAdd struct {
	Label string // "Calendar"
	URL   string // /account/google?account=...&services=calendar
}

// "google": choosing what to share before connecting a Google account.
// The form GETs /account/google with <Name>=read or <Name>=off per service.
type GoogleConnectView struct {
	Account  string // set when adding services to an account already connected
	Services []GoogleServiceChoice
}

type GoogleServiceChoice struct {
	Name        string // form field and service name, e.g. "gmail"
	Label       string // "Gmail"
	Description string // what read access lets assistants do
	Read        bool   // preselected
	Granted     bool   // the account already granted it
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

// "audit": the activity log. Filters are plain GET parameters (q, result,
// client, range, page) so links and the export share them.
type AuditView struct {
	Heading    string
	AuditPath  string
	ExportURL  string // the same filters, as JSONL
	Client     string // client ID filter, if any
	Query      string // search text
	Result     string // "" | allowed | changed | held | denied
	Range      string // 24h | 7d | 30d | all
	Assistants []Option
	Results    []Option
	Ranges     []Option
	Chart      *Chart // nil when the range has no chart
	Entries    []AuditEntry
	Total      int // entries matching the filters
	From, To   int // 1-based positions of this page's first and last entry
	PrevURL    string
	NextURL    string
}

// Option is one choice in a filter menu.
type Option struct {
	Value, Label string
}

// Chart is a bar per time slot. Heights are percentages of the tallest bar.
type Chart struct {
	Step  string // "hour" or "day": how to label ticks
	Per   string // the width of a bar, e.g. "hour", "4 hours"
	Bars  []Bar
	Ticks []Bar // a few bars to label under the chart
	Max   int
}

type Bar struct {
	Start time.Time
	Total int
	// Body is allowed and changed calls; Held and Denied sit on top as caps.
	Body, Held, Denied float64
	Label              string // for screen readers and tooltips
}

type AuditEntry struct {
	ID         int64
	Time       time.Time
	ClientID   string
	ClientName string
	Profile    string
	Tool       string
	Args       string // raw JSON
	ArgList    []KV   // Args, one per key
	Summary    string // a short reading of Args for the table, "" if none
	Decision   string // allow | deny | error | withheld | approval_required | approved | denied
	Reason     string
	Status     string // ok | warn | bad: the colour of the result
	Result     string // e.g. "12 threads", "Denied", "Waiting for you"
	Changes    []KV   // e.g. {"Masked", "card_number ×2"}
	Items      int
	Bytes      int
	MaxBytes   int // the tool's response budget under today's policy, 0 if unknown
	BytesPct   int
	Limits     string // today's policy limits for this tool, e.g. "25 results, 365 days"
	Redactions string
	DurationMS int64
}

// KV is one labelled value.
type KV struct {
	Key, Value string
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
