package server

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// El número lo comparte otra app: lo que no es de 3D-Vault se le reenvía tal cual.
func TestWhatsAppWebhook(t *testing.T) {
	var got struct {
		body, sig string
		n         int
	}
	otherStatus := http.StatusOK
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		got.body, got.sig, got.n = string(b), r.Header.Get("X-Hub-Signature-256"), got.n+1
		w.WriteHeader(otherStatus)
	}))
	defer other.Close()
	e := newEnv(t, func(c *Config) {
		c.WhatsAppSecret, c.WhatsAppVerifyToken, c.WhatsAppForward = "secreto", "saludo", other.URL
	})

	// El saludo de Meta.
	res, err := http.Get(e.server.URL + "/webhooks/whatsapp?hub.mode=subscribe&hub.verify_token=saludo&hub.challenge=123")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if res.StatusCode != http.StatusOK || string(body) != "123" {
		t.Fatalf("saludo = %d %q", res.StatusCode, body)
	}

	hook := `{"entry":[{"changes":[{"value":{"messages":[{"id":"in.1","from":"51999888777","type":"text","text":{"body":"Quiero una cotización"}}]}}]}]}`
	mac := hmac.New(sha256.New, []byte("secreto"))
	mac.Write([]byte(hook))
	good := "sha256=" + hex.EncodeToString(mac.Sum(nil))
	post := func(sig string) int {
		r, _ := http.NewRequest(http.MethodPost, e.server.URL+"/webhooks/whatsapp", strings.NewReader(hook))
		r.Header.Set("X-Hub-Signature-256", sig)
		res, err := http.DefaultClient.Do(r)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		return res.StatusCode
	}

	if code := post("sha256=00"); code != http.StatusUnauthorized || got.n != 0 {
		t.Fatalf("firma mala = %d, reenvíos %d", code, got.n)
	}
	if code := post(good); code != http.StatusOK || got.n != 1 || got.body != hook || got.sig != good {
		t.Fatalf("reenvío = %d %+v", code, got)
	}
	// Si la otra app falla, Meta debe reintentar.
	otherStatus = http.StatusInternalServerError
	if code := post(good); code != http.StatusBadGateway {
		t.Fatalf("otra app caída = %d", code)
	}
}
