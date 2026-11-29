package server

import "net/http"

const (
	uiThemeSetting  = "ui_theme"
	uiSchemeSetting = "ui_scheme"
)

// Appearance holds the owner's theme mode and color scheme preferences.
type Appearance struct {
	Theme      string `json:"theme"`
	Scheme     string `json:"scheme"`
	Customized bool   `json:"customized"`
}

func validTheme(v string) bool {
	return v == "system" || v == "light" || v == "dark"
}

func validScheme(v string) bool {
	switch v {
	case "slate", "graphite", "rose", "lavender", "forest", "amber":
		return true
	default:
		return false
	}
}

func (s *Server) appearance() Appearance {
	theme, hasTheme, _ := s.store.Setting(uiThemeSetting)
	if !validTheme(theme) {
		theme = "system"
		hasTheme = false
	}
	scheme, hasScheme, _ := s.store.Setting(uiSchemeSetting)
	if !validScheme(scheme) {
		scheme = "slate"
		hasScheme = false
	}
	return Appearance{
		Theme:      theme,
		Scheme:     scheme,
		Customized: hasTheme || hasScheme,
	}
}

func (s *Server) getAppearance(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, s.appearance())
}

func (s *Server) putAppearance(w http.ResponseWriter, r *http.Request) {
	var req Appearance
	if !readJSON(w, r, &req) {
		return
	}
	if !validTheme(req.Theme) {
		writeErr(w, http.StatusBadRequest, "theme must be system, light, or dark")
		return
	}
	if !validScheme(req.Scheme) {
		writeErr(w, http.StatusBadRequest, "unknown color scheme")
		return
	}
	if err := s.store.SetSetting(uiThemeSetting, req.Theme); err != nil {
		serverError(w)
		return
	}
	if err := s.store.SetSetting(uiSchemeSetting, req.Scheme); err != nil {
		serverError(w)
		return
	}
	writeJSON(w, http.StatusOK, s.appearance())
}
