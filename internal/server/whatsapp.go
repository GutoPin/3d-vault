package server

import (
	"bytes"
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"time"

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

// whatsAppWebhook recibe de Meta los mensajes y los estados de lo enviado. Sin
// reenvío, el número es solo de 3D-Vault. Con reenvío, lo comparte otra app: 3D-Vault atiende solo las respuestas a sus avisos
// y los estados de sus mensajes; todo lo demás se reenvía tal cual, con la firma
// de Meta, al webhook de esa app. Si el reenvío falla se responde 502 para que
// Meta lo reintente (lo de 3D-Vault no se repite: se anota lo ya atendido).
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
	items, mine := 0, 0
	count := func(ours bool, err error, what string) {
		items++
		if err != nil {
			s.log.WarnContext(ctx, "WhatsApp: "+what, slog.Any("error", err))
		}
		if ours {
			mine++
		}
	}
	for _, e := range hook.Entry {
		for _, c := range e.Changes {
			for _, st := range c.Value.Statuses {
				ours, err := s.svc.WhatsAppStatus(ctx, st)
				count(ours, err, "estado")
			}
			for _, m := range c.Value.Messages {
				ours, err := s.svc.WhatsAppIncoming(ctx, m, s.waForward == "")
				count(ours, err, "mensaje")
			}
		}
	}
	if s.waForward != "" && (items == 0 || mine < items) {
		if err := s.forwardWhatsApp(r, body); err != nil {
			s.log.WarnContext(ctx, "WhatsApp: no se pudo reenviar a la otra app", slog.Any("error", err))
			http.Error(w, "reenvío falló", http.StatusBadGateway)
			return
		}
	}
	w.WriteHeader(http.StatusOK)
}

var forwardClient = &http.Client{Timeout: 15 * time.Second}

func (s *Server) forwardWhatsApp(r *http.Request, body []byte) error {
	req, err := http.NewRequestWithContext(r.Context(), http.MethodPost, s.waForward, bytes.NewReader(body))
	if err != nil {
		return err
	}
	for _, h := range []string{"Content-Type", "X-Hub-Signature-256", "X-Hub-Signature", "User-Agent"} {
		if v := r.Header.Get(h); v != "" {
			req.Header.Set(h, v)
		}
	}
	res, err := forwardClient.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, 1<<16))
	if res.StatusCode >= 300 {
		return fmt.Errorf("respondió %d", res.StatusCode)
	}
	return nil
}
