package server

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	"3d-vault/internal/vault"
)

func TestWhatsAppWebhook(t *testing.T) {
	e := newEnv(t, func(c *Config) { c.WhatsAppSecret, c.WhatsAppVerifyToken = "secreto", "saludo" })
	if _, err := e.svc.UpdateProfile(e.ctx, e.admin.ID, e.admin.DisplayName, "+51 987 654 321", true); err != nil {
		t.Fatal(err)
	}
	req, err := e.svc.CreateRequest(e.ctx, e.admin.Actor(), vault.NewRequestInput{Title: "Pala", Body: "Hidráulica", AssigneeID: e.ana.ID})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.ChangeRequest(e.ctx, e.ana.Actor(), req.ID, vault.RequestDone, 0); err != nil {
		t.Fatal(err)
	}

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

	hook := fmt.Sprintf(`{"entry":[{"changes":[{"value":{"messages":[{"id":"in.1","from":"51987654321","type":"button","button":{"payload":"resolver:%d"}}]}}]}]}`, req.ID)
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
	if got := post("sha256=00"); got != http.StatusUnauthorized {
		t.Fatalf("firma mala = %d", got)
	}
	if r, _ := e.svc.GetRequest(e.ctx, req.ID); r.Status == vault.RequestResolved {
		t.Fatal("se aceptó un mensaje sin firma válida")
	}
	mac := hmac.New(sha256.New, []byte("secreto"))
	mac.Write([]byte(hook))
	if got := post("sha256=" + hex.EncodeToString(mac.Sum(nil))); got != http.StatusOK {
		t.Fatalf("firma buena = %d", got)
	}
	if r, _ := e.svc.GetRequest(e.ctx, req.ID); r.Status != vault.RequestResolved {
		t.Fatalf("el botón Aprobar no la resolvió: %s", r.Status)
	}
}
