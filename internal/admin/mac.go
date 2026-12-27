package admin

import (
	"net/http"
	"slices"
	"strings"

	"github.com/dacort/assistant-gateway/internal/login"
	"github.com/dacort/assistant-gateway/internal/mac"
	"github.com/dacort/assistant-gateway/internal/web"
)

// MacPath is where a user pairs a Mac.
const MacPath = "/account/mac"

// macOffers names what a Mac's tools add up to, in display order.
var macOffers = []struct{ tool, label string }{
	{"search_notes", "Notes"},
	{"list_chats", "Messages"},
	{"browser_open", "Browser"},
}

func macView(m mac.Status) web.Mac {
	v := web.Mac{ID: m.ID, Name: m.Name, Online: m.Online, LastSeen: m.LastSeen}
	for _, o := range macOffers {
		if slices.Contains(m.Tools, o.tool) {
			v.Offers = append(v.Offers, o.label)
		}
	}
	return v
}

func (a *Admin) macView() web.MacView {
	return web.MacView{GatewayURL: strings.TrimSuffix(a.MCPURL, "/mcp"), Minutes: int(mac.CodeTTL.Minutes())}
}

func (a *Admin) macPage(w http.ResponseWriter, r *http.Request) {
	a.render(w, r, http.StatusOK, "mac", "Add a Mac", "", a.macView())
}

func (a *Admin) macCode(w http.ResponseWriter, r *http.Request) {
	code, err := a.Macs.Store.NewCode(login.UserFrom(r.Context()).ID)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	v := a.macView()
	v.Code = code
	a.render(w, r, http.StatusOK, "mac", "Add a Mac", "", v)
}

func (a *Admin) macRemove(w http.ResponseWriter, r *http.Request) {
	if err := a.Macs.Remove(login.UserFrom(r.Context()).ID, r.FormValue("id")); err != nil {
		a.renderAccount(w, r, http.StatusBadRequest, err.Error())
		return
	}
	http.Redirect(w, r, "/account", http.StatusSeeOther)
}

func (a *Admin) siteRemove(w http.ResponseWriter, r *http.Request) {
	if err := a.Macs.Store.ForgetSite(login.UserFrom(r.Context()).ID, r.FormValue("site")); err != nil {
		a.renderAccount(w, r, http.StatusInternalServerError, err.Error())
		return
	}
	http.Redirect(w, r, "/account", http.StatusSeeOther)
}
