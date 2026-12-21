// Package whatsapp envía mensajes con la API de WhatsApp Cloud de Meta.
package whatsapp

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// Lang es el idioma de las plantillas.
const Lang = "es"

// Client envía desde un número (PhoneID) con el token de un System User.
type Client struct {
	Token   string
	PhoneID string
	Version string // por ejemplo v21.0
	// BaseURL es https://graph.facebook.com salvo en tests.
	BaseURL string
	HTTP    *http.Client
}

// Error es la respuesta de Meta cuando rechaza un envío.
type Error struct {
	Status  int
	Code    int
	Message string
}

func (e *Error) Error() string {
	return fmt.Sprintf("WhatsApp respondió %d: %s (código %d)", e.Status, e.Message, e.Code)
}

// Temporary dice si vale la pena reintentar: errores de Meta (5xx), límite de
// envíos (429) o fallos de red (cualquier error que no sea *Error).
func Temporary(err error) bool {
	var e *Error
	if !errors.As(err, &e) {
		return true
	}
	return e.Status >= 500 || e.Status == http.StatusTooManyRequests
}

// SendTemplate manda una plantilla aprobada. params rellena {{1}}, {{2}}…
// del cuerpo; payloads, si hay, va a los botones de respuesta rápida, en orden.
func (c *Client) SendTemplate(ctx context.Context, to, name string, params, payloads []string) (string, error) {
	body := []map[string]any{}
	for _, p := range params {
		body = append(body, map[string]any{"type": "text", "text": oneLine(p)})
	}
	components := []map[string]any{{"type": "body", "parameters": body}}
	for i, p := range payloads {
		components = append(components, map[string]any{
			"type": "button", "sub_type": "quick_reply", "index": fmt.Sprint(i),
			"parameters": []map[string]any{{"type": "payload", "payload": p}},
		})
	}
	return c.send(ctx, map[string]any{
		"messaging_product": "whatsapp",
		"to":                to,
		"type":              "template",
		"template": map[string]any{
			"name":       name,
			"language":   map[string]any{"code": Lang},
			"components": components,
		},
	})
}

// SendText manda texto libre. Meta solo lo admite dentro de las 24 h después de
// que la persona escribió.
func (c *Client) SendText(ctx context.Context, to, text string) (string, error) {
	return c.send(ctx, map[string]any{
		"messaging_product": "whatsapp",
		"to":                to,
		"type":              "text",
		"text":              map[string]any{"body": text, "preview_url": false},
	})
}

func (c *Client) send(ctx context.Context, msg map[string]any) (string, error) {
	raw, err := json.Marshal(msg)
	if err != nil {
		return "", err
	}
	base := c.BaseURL
	if base == "" {
		base = "https://graph.facebook.com"
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/"+c.Version+"/"+c.PhoneID+"/messages", bytes.NewReader(raw))
	if err != nil {
		return "", err
	}
	req.Header.Set("Authorization", "Bearer "+c.Token)
	req.Header.Set("Content-Type", "application/json")
	hc := c.HTTP
	if hc == nil {
		hc = &http.Client{Timeout: 20 * time.Second}
	}
	res, err := hc.Do(req)
	if err != nil {
		return "", fmt.Errorf("enviar a WhatsApp: %w", err)
	}
	defer res.Body.Close()
	var out struct {
		Messages []struct {
			ID string `json:"id"`
		} `json:"messages"`
		Error struct {
			Message string `json:"message"`
			Code    int    `json:"code"`
			Data    struct {
				Details string `json:"details"`
			} `json:"error_data"`
		} `json:"error"`
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(&out); err != nil && res.StatusCode < 300 {
		return "", fmt.Errorf("leer la respuesta de WhatsApp: %w", err)
	}
	if res.StatusCode >= 300 {
		msg := out.Error.Message
		if out.Error.Data.Details != "" {
			msg += ": " + out.Error.Data.Details
		}
		return "", &Error{Status: res.StatusCode, Code: out.Error.Code, Message: msg}
	}
	if len(out.Messages) == 0 {
		return "", errors.New("WhatsApp no devolvió el id del mensaje")
	}
	return out.Messages[0].ID, nil
}

// oneLine deja un parámetro como Meta lo acepta: sin saltos de línea ni
// tabulaciones, sin más de 4 espacios seguidos y no vacío.
func oneLine(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if s == "" {
		return "-"
	}
	return s
}

// Number deja un teléfono como lo pide WhatsApp: solo dígitos, con código de país.
// shortcut: asume Perú (+51) para los números de 9 dígitos que empiezan con 9;
// si entra gente de otro país, que ponga +código en su perfil.
func Number(phone string) string {
	var b strings.Builder
	for _, r := range phone {
		if r >= '0' && r <= '9' {
			b.WriteRune(r)
		}
	}
	n := b.String()
	if len(n) == 9 && n[0] == '9' {
		n = "51" + n
	}
	return n
}

// ValidSignature comprueba la cabecera X-Hub-Signature-256 de un webhook de Meta.
func ValidSignature(secret string, body []byte, header string) bool {
	got, ok := strings.CutPrefix(header, "sha256=")
	if !ok || secret == "" {
		return false
	}
	sig, err := hex.DecodeString(got)
	if err != nil {
		return false
	}
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(body)
	return hmac.Equal(sig, mac.Sum(nil))
}

// Webhook es lo que manda Meta: mensajes entrantes y estados de los enviados.
type Webhook struct {
	Entry []struct {
		Changes []struct {
			Value struct {
				Messages []Incoming `json:"messages"`
				Statuses []Status   `json:"statuses"`
			} `json:"value"`
		} `json:"changes"`
	} `json:"entry"`
}

// Incoming es un mensaje que alguien mandó al número.
type Incoming struct {
	ID      string `json:"id"`
	From    string `json:"from"`
	Type    string `json:"type"`
	Context struct {
		ID string `json:"id"` // el mensaje al que responde
	} `json:"context"`
	Text struct {
		Body string `json:"body"`
	} `json:"text"`
	Button struct {
		Payload string `json:"payload"`
		Text    string `json:"text"`
	} `json:"button"`
}

// Status es el estado de un mensaje enviado: sent, delivered, read o failed.
type Status struct {
	ID     string `json:"id"`
	Status string `json:"status"`
	Errors []struct {
		Code    int    `json:"code"`
		Title   string `json:"title"`
		Message string `json:"message"`
	} `json:"errors"`
}
