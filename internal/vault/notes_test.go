package vault

import (
	"slices"
	"testing"

	"3d-vault/internal/rules"
)

func TestMentions(t *testing.T) {
	t.Parallel()
	got := Mentions("Hola @Ana y @juan.perez, revisen esto. @ana otra vez; correo x@dominio.com y @.")
	if want := []string{"ana", "juan.perez"}; !slices.Equal(got, want) {
		t.Fatalf("Mentions = %q, quiero %q", got, want)
	}
}

// Las notas van por lugar (proyecto, carpeta o archivo) y avisan a los mencionados.
func TestNotesAndMentionNotices(t *testing.T) {
	t.Parallel()
	e := newEnv(t)

	if _, err := e.svc.AddNote(e.ctx, e.juan, e.project.ID, "Modelos/Camiones/", "   "); err == nil {
		t.Fatal("una nota vacía no debe guardarse")
	}
	folder, err := e.svc.AddNote(e.ctx, e.juan, e.project.ID, "/Modelos/Camiones/", "@ana usa la escala 1:1 aquí. @nadie no existe")
	if err != nil {
		t.Fatal(err)
	}
	if folder.Path != "Modelos/Camiones" || folder.Author != "Juan" {
		t.Fatalf("nota = %+v", folder)
	}
	if _, err := e.svc.AddNote(e.ctx, e.ana, e.project.ID, "Modelos/Camiones/cabina.blend", "Ojo con las ruedas"); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.AddNote(e.ctx, e.ana, e.project.ID, "", "Reunión el lunes"); err != nil {
		t.Fatal(err)
	}

	// La misma carpeta escrita con otras mayúsculas es el mismo lugar.
	notes, err := e.svc.ListNotes(e.ctx, e.project.ID, "modelos/camiones")
	if err != nil || len(notes) != 1 || notes[0].ID != folder.ID {
		t.Fatalf("notas de la carpeta = %+v, %v", notes, err)
	}
	counts, err := e.svc.NoteCounts(e.ctx, e.project.ID)
	if err != nil {
		t.Fatal(err)
	}
	if counts["modelos/camiones"] != 1 || counts["modelos/camiones/cabina.blend"] != 1 || counts[""] != 1 {
		t.Fatalf("cuentas = %v", counts)
	}

	// Ana tiene un aviso; Juan (que escribió) ninguno.
	if n, _ := e.svc.UnseenNotices(e.ctx, e.ana.UserID); n != 1 {
		t.Fatalf("avisos de Ana = %d", n)
	}
	if n, _ := e.svc.UnseenNotices(e.ctx, e.juan.UserID); n != 0 {
		t.Fatalf("avisos de Juan = %d", n)
	}
	list, err := e.svc.ListNotices(e.ctx, e.ana.UserID, 50)
	if err != nil || len(list) != 1 || list[0].Note == nil || list[0].Note.ID != folder.ID || list[0].By != "Juan" || list[0].Seen {
		t.Fatalf("avisos = %+v, %v", list, err)
	}
	if err := e.svc.MarkNoticesSeen(e.ctx, e.ana.UserID); err != nil {
		t.Fatal(err)
	}
	if n, _ := e.svc.UnseenNotices(e.ctx, e.ana.UserID); n != 0 {
		t.Fatalf("tras leer, avisos de Ana = %d", n)
	}

	// Solo quien la escribió, o un admin, la borra.
	_, err = e.svc.DeleteNote(e.ctx, e.ana, folder.ID)
	wantRule(t, err, rules.CodeForbidden)
	if _, err := e.svc.DeleteNote(e.ctx, e.admin, folder.ID); err != nil {
		t.Fatal(err)
	}
	if notes, _ := e.svc.ListNotes(e.ctx, e.project.ID, "Modelos/Camiones"); len(notes) != 0 {
		t.Fatalf("la nota borrada sigue: %+v", notes)
	}
}

// Una solicitud libre la toma un modelador, la marca por revisar y quien la pidió
// la resuelve; cada paso avisa a la otra parte.
func TestRequestLifecycle(t *testing.T) {
	t.Parallel()
	e := newEnv(t)

	_, err := e.svc.CreateRequest(e.ctx, e.admin, NewRequestInput{Title: "", Body: "x"})
	wantRule(t, err, rules.CodeInvalidInput)
	// Un modelador no crea solicitudes: las piden el admin o un desarrollador.
	_, err = e.svc.CreateRequest(e.ctx, e.ana, NewRequestInput{Title: "Algo", Body: "x"})
	wantRule(t, err, rules.CodeForbidden)

	req, err := e.svc.CreateRequest(e.ctx, e.admin, NewRequestInput{
		Title: "Camión minero 793F", Body: "Con tolva y ruedas. @juan mira las fotos.", ProjectID: e.project.ID, Folder: "Modelos/Camiones/",
	})
	if err != nil {
		t.Fatal(err)
	}
	if req.Status != RequestOpen || req.AssigneeID != 0 || req.Folder != "Modelos/Camiones" || req.ProjectName != "Mina Norte" {
		t.Fatalf("solicitud = %+v", req)
	}
	if n, _ := e.svc.UnseenNotices(e.ctx, e.juan.UserID); n != 1 {
		t.Fatalf("Juan mencionado: avisos = %d", n)
	}
	free, _ := e.svc.ListRequests(e.ctx, RequestFilter{Free: true})
	if len(free) != 1 {
		t.Fatalf("libres = %d", len(free))
	}

	if req, err = e.svc.ChangeRequest(e.ctx, e.ana, req.ID, RequestTake, 0); err != nil || req.Status != RequestWorking || req.AssigneeID != e.ana.UserID {
		t.Fatalf("tomar = %+v, %v", req, err)
	}
	if n, _ := e.svc.PendingRequests(e.ctx, e.ana.UserID); n != 1 {
		t.Fatalf("pendientes de Ana = %d", n)
	}
	if err := e.svc.CommentRequest(e.ctx, e.ana, req.ID, "¿Con o sin cabina?"); err != nil {
		t.Fatal(err)
	}
	// El avance lo marca quien la hace; al terminarla queda en 100 %.
	_, err = e.svc.SetRequestProgress(e.ctx, e.juan, req.ID, 40)
	wantRule(t, err, rules.CodeForbidden)
	if req, err = e.svc.SetRequestProgress(e.ctx, e.ana, req.ID, 40); err != nil || req.Progress != 40 {
		t.Fatalf("avance = %+v, %v", req, err)
	}
	if req, err = e.svc.ChangeRequest(e.ctx, e.ana, req.ID, RequestDone, 0); err != nil || req.Status != RequestReview || req.Progress != 100 {
		t.Fatalf("terminar = %+v, %v", req, err)
	}
	// Ahora le toca a quien la pidió.
	if n, _ := e.svc.PendingRequests(e.ctx, e.admin.UserID); n != 1 {
		t.Fatalf("pendientes de la jefa = %d", n)
	}
	if n, _ := e.svc.PendingRequests(e.ctx, e.ana.UserID); n != 0 {
		t.Fatalf("pendientes de Ana tras terminar = %d", n)
	}
	// Darla por buena o devolverla solo puede quien la pidió (o el admin).
	_, err = e.svc.ChangeRequest(e.ctx, e.ana, req.ID, RequestResolve, 0)
	wantRule(t, err, rules.CodeForbidden)
	_, err = e.svc.ChangeRequest(e.ctx, e.ana, req.ID, RequestReopen, 0)
	wantRule(t, err, rules.CodeForbidden)
	if req, err = e.svc.ChangeRequest(e.ctx, e.admin, req.ID, RequestResolve, 0); err != nil || req.Status != RequestResolved || req.ResolvedAt.IsZero() {
		t.Fatalf("resolver = %+v, %v", req, err)
	}
	full, err := e.svc.GetRequest(e.ctx, req.ID)
	if err != nil || len(full.Comments) != 5 || full.Comments[1].Body != "¿Con o sin cabina?" {
		t.Fatalf("mensajes = %+v, %v", full.Comments, err)
	}
	// Las resueltas no salen en la lista por defecto.
	if open, _ := e.svc.ListRequests(e.ctx, RequestFilter{}); len(open) != 0 {
		t.Fatalf("abiertas = %d", len(open))
	}
	if all, _ := e.svc.ListRequests(e.ctx, RequestFilter{Status: "todas"}); len(all) != 1 {
		t.Fatalf("todas = %d", len(all))
	}

	// Asignada al crear: queda en curso y avisa a esa persona.
	assigned, err := e.svc.CreateRequest(e.ctx, e.admin, NewRequestInput{Title: "Pala", Body: "Pala hidráulica", AssigneeID: e.juan.UserID})
	if err != nil || assigned.Status != RequestWorking || assigned.Assignee != "Juan" {
		t.Fatalf("asignada = %+v, %v", assigned, err)
	}
	notices, _ := e.svc.ListNotices(e.ctx, e.juan.UserID, 10)
	if len(notices) == 0 || notices[0].Kind != noticeRequestAssigned || notices[0].Request != "Pala" {
		t.Fatalf("avisos de Juan = %+v", notices)
	}
}
