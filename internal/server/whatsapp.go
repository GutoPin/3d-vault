package server

import (
	"crypto/subtle"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"

	"3d-vault/internal/whatsapp"
)

// whatsAppHello responde al saludo con el que Meta comprueba el webhook.
func (s *Server) whatsAppHello(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	if q.Get("hub.mode") != "subscribe" || subtle.ConstantTimeCompare([]byte(q.Get("hub.verify_token")), []byte(s.waVerify)) != 1 {
		http.Error(w, "no", http.StatusForbidden)
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	_, _ = io.WriteString(w, q.Get("hub.challenge"))
}

// whatsAppWebhook recibe de Meta los mensajes y los estados de lo enviado. Un
// fallo al atender un mensaje no se le devuelve a Meta: lo reintentaría igual.
func (s *Server) whatsAppWebhook(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
	if err != nil {
		http.Error(w, "muy grande", http.StatusRequestEntityTooLarge)
		return
	}
	if !whatsapp.ValidSignature(s.waSecret, body, r.Header.Get("X-Hub-Signature-256")) {
		http.Error(w, "firma no válida", http.StatusUnauthorized)
		return
	}
	var hook whatsapp.Webhook
	if err := json.Unmarshal(body, &hook); err != nil {
		http.Error(w, "JSON no válido", http.StatusBadRequest)
		return
	}
	ctx := r.Context()
	for _, e := range hook.Entry {
		for _, c := range e.Changes {
			for _, st := range c.Value.Statuses {
				if err := s.svc.WhatsAppStatus(ctx, st); err != nil {
					s.log.WarnContext(ctx, "WhatsApp: estado", slog.Any("error", err))
				}
			}
			for _, m := range c.Value.Messages {
				if err := s.svc.WhatsAppIncoming(ctx, m); err != nil {
					s.log.WarnContext(ctx, "WhatsApp: mensaje", slog.Any("error", err))
				}
			}
		}
	}
	w.WriteHeader(http.StatusOK)
}
