package server

import (
	"crypto/rand"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"3d-vault/internal/rules"
	"3d-vault/internal/vault"
)

// deviceCookie identifica un navegador que baja desde la web: sin ella, todas las
// descargas de la web serían del mismo equipo, "web".
const deviceCookie = "3dv_equipo"

// recordDownload anota quién baja qué y desde qué equipo. Va antes de enviar el
// archivo (la cookie es una cabecera) y nunca hace fallar la descarga. Las
// continuaciones con Range no cuentan: son la misma descarga.
func (s *Server) recordDownload(w http.ResponseWriter, r *http.Request, what string, bytes int64) {
	if rng := r.Header.Get("Range"); rng != "" && !strings.HasPrefix(rng, "bytes=0-") {
		return
	}
	actor, err := clientActor(r)
	if err != nil {
		return
	}
	id, name := actor.ClientID, actor.ClientName
	if id == webClientID {
		id, name = s.browserDevice(w, r), browserName(r.UserAgent())
	}
	d := vault.Download{UserID: actor.UserID, ClientID: id, ClientName: name, What: what, Bytes: bytes, IP: clientIP(r).String()}
	if err := s.svc.RecordDownload(r.Context(), d); err != nil {
		s.log.WarnContext(r.Context(), "no se pudo registrar la descarga", slog.Any("error", err))
	}
}

// browserDevice devuelve el id del navegador, y lo crea si no tiene.
func (s *Server) browserDevice(w http.ResponseWriter, r *http.Request) string {
	if c, err := r.Cookie(deviceCookie); err == nil && len(c.Value) >= 16 && len(c.Value) <= 64 {
		return c.Value
	}
	id := "navegador-" + rand.Text()
	http.SetCookie(w, &http.Cookie{
		Name: deviceCookie, Value: id, Path: "/", MaxAge: int((2 * 365 * 24 * time.Hour).Seconds()),
		HttpOnly: true, Secure: !s.insecureCookies, SameSite: http.SameSiteLaxMode,
	})
	return id
}

// browserName resume el navegador y el sistema, lo único que la web puede saber
// del equipo.
func browserName(ua string) string {
	pick := func(options [][2]string) string {
		for _, o := range options {
			if strings.Contains(ua, o[0]) {
				return o[1]
			}
		}
		return ""
	}
	browser := pick([][2]string{{"Edg/", "Edge"}, {"OPR/", "Opera"}, {"Firefox/", "Firefox"}, {"Chrome/", "Chrome"}, {"Safari/", "Safari"}})
	system := pick([][2]string{{"Windows", "Windows"}, {"Android", "Android"}, {"iPhone", "iPhone"}, {"iPad", "iPad"}, {"Mac OS", "Mac"}, {"Linux", "Linux"}})
	switch {
	case browser != "" && system != "":
		return "Navegador " + browser + " en " + system
	case browser != "" || system != "":
		return "Navegador " + browser + system
	}
	return "Navegador"
}

type devicesData struct {
	Devices   []vault.Device
	Downloads []vault.DownloadRow
	Filter    string // client_id del equipo elegido, o vacío para todos
	FilterOf  string // su nombre
}

func (s *Server) webDevices(w http.ResponseWriter, r *http.Request) {
	s.renderDevices(w, r, http.StatusOK, "")
}

func (s *Server) renderDevices(w http.ResponseWriter, r *http.Request, status int, errorMessage string) {
	data := devicesData{Filter: r.URL.Query().Get("equipo")}
	var err error
	if data.Devices, err = s.svc.ListDevices(r.Context()); err != nil {
		s.webFail(w, r, err)
		return
	}
	for _, d := range data.Devices {
		if d.ClientID == data.Filter {
			data.FilterOf = d.Name
		}
	}
	if data.FilterOf == "" {
		data.Filter = ""
	}
	if data.Downloads, err = s.svc.ListDownloads(r.Context(), data.Filter, 200); err != nil {
		s.webFail(w, r, err)
		return
	}
	s.render(w, r, status, "devices", pageData{Title: "Equipos", Active: "devices", Error: errorMessage, Data: data})
}

func (s *Server) webSetDeviceKind(w http.ResponseWriter, r *http.Request) {
	if err := parseForm(w, r); err != nil {
		s.webFail(w, r, err)
		return
	}
	if err := s.svc.SetDeviceKind(r.Context(), webActor(r), r.PostForm.Get("client_id"), r.PostForm.Get("kind")); err != nil {
		var ruleErr *rules.Error
		if errors.As(err, &ruleErr) {
			s.renderDevices(w, r, statusForCode(ruleErr.Code), ruleErr.Message)
			return
		}
		s.webFail(w, r, err)
		return
	}
	s.flash(w, "Equipo guardado.")
	http.Redirect(w, r, "/admin/devices", http.StatusSeeOther)
}
