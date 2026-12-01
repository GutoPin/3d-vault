package server

import (
	"html/template"
	"net/http"
	"net/url"
)

// flashCookie lleva un aviso de éxito a la página siguiente tras un POST que
// redirige: así cada botón dice qué pasó. Se lee y se borra al mostrarlo.
const flashCookie = "3dv_aviso"

func (s *Server) flash(w http.ResponseWriter, msg string) {
	http.SetCookie(w, &http.Cookie{
		Name: flashCookie, Value: url.QueryEscape(msg), Path: "/", MaxAge: 60,
		HttpOnly: true, Secure: !s.insecureCookies, SameSite: http.SameSiteLaxMode,
	})
}

// takeFlash devuelve el aviso pendiente, si hay, y lo borra.
func (s *Server) takeFlash(w http.ResponseWriter, r *http.Request) string {
	c, err := r.Cookie(flashCookie)
	if err != nil {
		return ""
	}
	http.SetCookie(w, &http.Cookie{Name: flashCookie, Path: "/", MaxAge: -1, HttpOnly: true, Secure: !s.insecureCookies, SameSite: http.SameSiteLaxMode})
	msg, err := url.QueryUnescape(c.Value)
	if err != nil || len(msg) > 300 {
		return ""
	}
	return msg
}

// icon dibuja un icono del sprite static/icons.svg. Es decorativo: el botón o
// el estado lleva siempre su texto.
func icon(name string) template.HTML {
	return template.HTML(`<svg class="icon" aria-hidden="true" focusable="false"><use href="/static/icons.svg#` + template.HTMLEscapeString(name) + `"></use></svg>`)
}
