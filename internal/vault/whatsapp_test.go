package vault

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"3d-vault/internal/rules"
	"3d-vault/internal/whatsapp"
)

// fakeMeta guarda lo que se le manda a WhatsApp.
type fakeMeta struct {
	mu   sync.Mutex
	sent []map[string]any
}

func (f *fakeMeta) last() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	raw, _ := json.Marshal(f.sent[len(f.sent)-1])
	return string(raw)
}

func withWhatsApp(e *env) *fakeMeta {
	f := &fakeMeta{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var msg map[string]any
		_ = json.NewDecoder(r.Body).Decode(&msg)
		f.mu.Lock()
		f.sent = append(f.sent, msg)
		n := len(f.sent)
		f.mu.Unlock()
		fmt.Fprintf(w, `{"messages":[{"id":"wamid.%d"}]}`, n)
	}))
	e.t.Cleanup(srv.Close)
	e.svc.wa = &whatsapp.Client{Token: "t", PhoneID: "1", Version: "v21.0", BaseURL: srv.URL}
	e.svc.publicURL = "https://v.test"
	return f
}

type outRow struct {
	userID, requestID int64
	template, params  string
	state, waID       string
	count             int
}

func (e *env) outbox() []outRow {
	e.t.Helper()
	var out []outRow
	err := e.db.ReadTx(e.ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(e.ctx, `SELECT user_id, coalesce(request_id, 0), template, params, state, coalesce(wa_id, ''), count FROM whatsapp_out ORDER BY id`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var r outRow
			if err := rows.Scan(&r.userID, &r.requestID, &r.template, &r.params, &r.state, &r.waID, &r.count); err != nil {
				return err
			}
			out = append(out, r)
		}
		return rows.Err()
	})
	if err != nil {
		e.t.Fatal(err)
	}
	return out
}

func TestWhatsAppOutbox(t *testing.T) {
	e := newEnv(t)
	meta := withWhatsApp(e)
	for a, name := range map[rules.Actor]string{e.ana: "Ana", e.admin: "Jefa"} {
		if _, err := e.svc.UpdateProfile(e.ctx, a.UserID, name, "987 654 321", true); err != nil {
			t.Fatal(err)
		}
	}

	// Ana tiene teléfono: le llega. Juan no tiene: no.
	req, err := e.svc.CreateRequest(e.ctx, e.admin, NewRequestInput{Title: "Camión 797F", Body: "Con tolva", ProjectID: e.project.ID, Folder: "ESCENAS", AssigneeID: e.ana.UserID})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.CreateRequest(e.ctx, e.admin, NewRequestInput{Title: "Pala", Body: "Hidráulica", AssigneeID: e.juan.UserID}); err != nil {
		t.Fatal(err)
	}
	out := e.outbox()
	if len(out) != 1 || out[0].userID != e.ana.UserID || out[0].template != waNotice || !strings.Contains(out[0].params, "Jefa te asignó la solicitud «Camión 797F»") ||
		!strings.Contains(out[0].params, "https://v.test/solicitudes/") {
		t.Fatalf("bandeja tras asignar = %+v", out)
	}

	// Tres subidas seguidas de Juan a la carpeta de la solicitud: un solo aviso a quien la pidió.
	for _, p := range []string{"ESCENAS/a.blend", "ESCENAS/b.blend", "ESCENAS/c.png"} {
		e.newAsset(p)
	}
	e.newAsset("OTRA/d.blend") // fuera de la carpeta: nada
	out = e.outbox()
	if len(out) != 2 || out[1].userID != e.admin.UserID || out[1].count != 3 || !strings.Contains(out[1].params, "Juan subió 3 archivos para la solicitud «Camión 797F»") {
		t.Fatalf("subidas = %+v", out)
	}
	notices, _ := e.svc.ListNotices(e.ctx, e.admin.UserID, 10)
	if len(notices) != 1 || notices[0].Text != "subió 3 archivos para" {
		t.Fatalf("campana de la jefa = %+v", notices)
	}

	// El trabajador manda lo que toca; las subidas esperan un minuto.
	if err := e.svc.sendDueWhatsApp(e.ctx); err != nil {
		t.Fatal(err)
	}
	out = e.outbox()
	if out[0].state != "enviado" || out[0].waID != "wamid.1" || out[1].state != "pendiente" {
		t.Fatalf("tras enviar = %+v", out)
	}
	if got := meta.last(); !strings.Contains(got, `"name":"vault_aviso"`) || !strings.Contains(got, `"to":"51987654321"`) || !strings.Contains(got, `"text":"Ana"`) {
		t.Fatalf("a Meta = %s", got)
	}

	// Ana responde al aviso: queda en la solicitud y se le confirma.
	for range 2 { // Meta lo reintenta: no se repite
		if ours, err := e.svc.WhatsAppIncoming(e.ctx, incoming("in.1", "51987654321", "wamid.1", "¿Con cabina?"), false); err != nil || !ours {
			t.Fatalf("respuesta = %v, %v", ours, err)
		}
	}
	// Lo que no responde a un aviso de 3D-Vault es de la otra app del número.
	before := len(e.outbox())
	if ours, err := e.svc.WhatsAppIncoming(e.ctx, incoming("in.9", "51987654321", "", "Hola, quiero una cotización"), false); err != nil || ours {
		t.Fatalf("mensaje ajeno = %v, %v", ours, err)
	}
	if len(e.outbox()) != before {
		t.Fatal("se contestó un mensaje que no era de 3D-Vault")
	}
	full, _ := e.svc.GetRequest(e.ctx, req.ID)
	n := 0
	for _, c := range full.Comments {
		if c.Body == "¿Con cabina?" {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("comentarios = %+v", full.Comments)
	}
	out = e.outbox()
	if last := out[len(out)-1]; last.userID != e.ana.UserID || last.template != "" || !strings.Contains(last.params, "Lo escribí en «Camión 797F»") {
		t.Fatalf("confirmación = %+v", last)
	}
	base := len(e.outbox())
	// Con el reenvío apagado el número es solo de 3D-Vault: al suelto le da la ayuda;
	// a un número que no es de nadie no le contesta.
	if ours, err := e.svc.WhatsAppIncoming(e.ctx, incoming("in.10", "51987654321", "", "hola"), true); err != nil || !ours {
		t.Fatalf("suelto sin otra app = %v, %v", ours, err)
	}
	if out := e.outbox(); len(out) != base+1 || !strings.Contains(out[len(out)-1].params, "responde (desliza") {
		t.Fatalf("ayuda = %+v", out[len(out)-1:])
	}
	if _, err := e.svc.WhatsAppIncoming(e.ctx, incoming("in.11", "51999999999", "", "hola"), true); err != nil || len(e.outbox()) != base+1 {
		t.Fatalf("desconocido = %v, %d", err, len(e.outbox()))
	}

	// Por revisar: a quien la pidió, con botones. Ana no puede aprobar; la jefa sí.
	if _, err := e.svc.ChangeRequest(e.ctx, e.ana, req.ID, RequestDone, 0); err != nil {
		t.Fatal(err)
	}
	out = e.outbox()
	if last := out[len(out)-1]; last.userID != e.admin.UserID || last.template != waReview {
		t.Fatalf("por revisar = %+v", last)
	}
	if err := e.svc.sendDueWhatsApp(e.ctx); err != nil {
		t.Fatal(err)
	}
	review := e.outbox()[len(out)-1].waID
	button := func(id, from string) whatsapp.Incoming {
		m := whatsapp.Incoming{ID: id, From: from, Type: "button"}
		m.Context.ID = review
		m.Button.Payload = fmt.Sprintf("resolver:%d", req.ID)
		return m
	}
	// Ana y la jefa comparten número en esta prueba: se usa a la primera que lo tiene.
	if _, err := e.svc.UpdateProfile(e.ctx, e.ana.UserID, "Ana", "", true); err != nil {
		t.Fatal(err)
	}
	if ours, err := e.svc.WhatsAppIncoming(e.ctx, button("in.2", "51987654321"), false); err != nil || !ours {
		t.Fatalf("botón = %v, %v", ours, err)
	}
	if r, _ := e.svc.GetRequest(e.ctx, req.ID); r.Status != RequestResolved {
		t.Fatalf("aprobar por WhatsApp = %s", r.Status)
	}

	// Estados que manda Meta.
	if ours, err := e.svc.WhatsAppStatus(e.ctx, whatsapp.Status{ID: "wamid.1", Status: "read"}); err != nil || !ours {
		t.Fatal(ours, err)
	}
	if _, err := e.svc.WhatsAppStatus(e.ctx, whatsapp.Status{ID: "wamid.1", Status: "delivered"}); err != nil {
		t.Fatal(err) // llega tarde: no baja de «leído»
	}
	if ours, _ := e.svc.WhatsAppStatus(e.ctx, whatsapp.Status{ID: "wamid.ajeno", Status: "read"}); ours {
		t.Fatal("estado ajeno tomado como propio")
	}
	if out = e.outbox(); out[0].state != "leido" {
		t.Fatalf("estado = %+v", out[0])
	}
}

func incoming(id, from, context, text string) whatsapp.Incoming {
	m := whatsapp.Incoming{ID: id, From: from, Type: "text"}
	m.Context.ID = context
	m.Text.Body = text
	return m
}

func TestWhatsAppScheduled(t *testing.T) {
	e := newEnv(t)
	withWhatsApp(e)
	if _, err := e.svc.UpdateProfile(e.ctx, e.ana.UserID, "Ana", "987654321", true); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.UpdateProfile(e.ctx, e.admin.UserID, "Jefa", "987000000", true); err != nil {
		t.Fatal(err)
	}
	// Lunes 4 de enero de 2027, 9:30.
	monday := time.Date(2027, 1, 4, 9, 30, 0, 0, time.Local)
	e.svc.now = func() time.Time { return monday }
	if _, err := e.svc.CreateRequest(e.ctx, e.admin, NewRequestInput{Title: "Pala", Body: "Hidráulica", AssigneeID: e.ana.UserID, DueAt: monday.Add(5 * time.Hour)}); err != nil {
		t.Fatal(err)
	}
	before := len(e.outbox())
	for range 2 { // dos vueltas del trabajador: un solo recordatorio
		if err := e.svc.scheduleWhatsApp(e.ctx); err != nil {
			t.Fatal(err)
		}
	}
	out := e.outbox()
	if len(out) != before+1 || !strings.Contains(out[len(out)-1].params, "tu solicitud «Pala» vence hoy") {
		t.Fatalf("recordatorio = %+v", out[before:])
	}

	// Al terminar la jornada, el resumen a la jefa.
	e.svc.now = func() time.Time { return monday.Add(9 * time.Hour) }
	if err := e.svc.scheduleWhatsApp(e.ctx); err != nil {
		t.Fatal(err)
	}
	out = e.outbox()
	if last := out[len(out)-1]; last.userID != e.admin.UserID || last.template != waSummary || !strings.Contains(last.params, `"04/01"`) {
		t.Fatalf("resumen = %+v", last)
	}
}
