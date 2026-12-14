package api

import (
	"net/http"
)

// Einstellungen → Aktualisierung (internal/update).

func (a *API) withUpdate(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if a.d.Update == nil {
			writeError(w, http.StatusNotFound, "Updates übernimmt PK95 Core.")
			return
		}
		h(w, r)
	}
}

func (a *API) handleUpdate(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, a.d.Update.Info())
}

// handleUpdateOptions switches the regular look and the automatic install: {auto_check, auto_install}.
func (a *API) handleUpdateOptions(w http.ResponseWriter, r *http.Request) {
	var in struct {
		AutoCheck   *bool `json:"auto_check"`
		AutoInstall *bool `json:"auto_install"`
	}
	if !decode(w, r, &in) {
		return
	}
	if err := a.d.Update.SetOptions(in.AutoCheck, in.AutoInstall); err != nil {
		writeError(w, http.StatusForbidden, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, a.d.Update.Info())
}

// handleUpdateCheck looks now; a failure stands in the answer (error).
func (a *API) handleUpdateCheck(w http.ResponseWriter, r *http.Request) {
	info, _ := a.d.Update.Check(r.Context())
	writeJSON(w, http.StatusOK, info)
}

func (a *API) handleUpdateInstall(w http.ResponseWriter, r *http.Request) {
	if err := a.d.Update.Install("Weboberfläche"); err != nil {
		writeError(w, http.StatusConflict, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, a.d.Update.Info())
}
