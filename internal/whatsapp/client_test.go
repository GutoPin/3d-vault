package whatsapp

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestSendTemplate(t *testing.T) {
	var got map[string]any
	status := http.StatusOK
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v21.0/123/messages" || r.Header.Get("Authorization") != "Bearer tok" {
			t.Errorf("petición: %s %s", r.URL.Path, r.Header.Get("Authorization"))
		}
		_ = json.NewDecoder(r.Body).Decode(&got)
		w.WriteHeader(status)
		if status == http.StatusOK {
			_, _ = w.Write([]byte(`{"messages":[{"id":"wamid.1"}]}`))
			return
		}
		_, _ = w.Write([]byte(`{"error":{"message":"Recipient not on WhatsApp","code":131026}}`))
	}))
	defer srv.Close()
	c := &Client{Token: "tok", PhoneID: "123", Version: "v21.0", BaseURL: srv.URL}

	id, err := c.SendTemplate(context.Background(), "51999", "vault_por_revisar", []string{"Ana", "línea\nuno"}, []string{"resolver:7", "reabrir:7"})
	if err != nil || id != "wamid.1" {
		t.Fatalf("envío = %q, %v", id, err)
	}
	raw, _ := json.Marshal(got)
	for _, want := range []string{`"name":"vault_por_revisar"`, `"text":"línea uno"`, `"payload":"reabrir:7"`, `"index":"1"`, `"code":"es"`} {
		if !strings.Contains(string(raw), want) {
			t.Errorf("falta %s en %s", want, raw)
		}
	}

	status = http.StatusBadRequest
	_, err = c.SendText(context.Background(), "51999", "hola")
	if err == nil || Temporary(err) || !strings.Contains(err.Error(), "131026") {
		t.Fatalf("un 400 no se reintenta: %v", err)
	}
	status = http.StatusBadGateway
	if _, err = c.SendText(context.Background(), "51999", "hola"); !Temporary(err) {
		t.Fatalf("un 502 sí se reintenta: %v", err)
	}
}

func TestNumberAndSignature(t *testing.T) {
	for in, want := range map[string]string{"982 544 258": "51982544258", "+51 982-544-258": "51982544258", "+34 612 345 678": "34612345678", "": ""} {
		if got := Number(in); got != want {
			t.Errorf("Number(%q) = %q, quiero %q", in, got, want)
		}
	}
	body := []byte(`{"entry":[]}`)
	mac := hmac.New(sha256.New, []byte("secreto"))
	mac.Write(body)
	good := "sha256=" + hex.EncodeToString(mac.Sum(nil))
	if !ValidSignature("secreto", body, good) || ValidSignature("otro", body, good) || ValidSignature("secreto", body, "sha256=00") || ValidSignature("", body, good) {
		t.Fatal("firma")
	}
}
