package vault

import (
	"testing"

	"3d-vault/internal/rules"
)

func TestPrivateProjectAccess(t *testing.T) {
	e := newEnv(t)
	priv, err := e.svc.CreatePrivateProject(e.ctx, e.ana, "Borradores de Ana", "")
	if err != nil || !priv.Private || priv.OwnerID != e.ana.UserID {
		t.Fatalf("crear = %+v, %v", priv, err)
	}
	want := func(actor rules.Actor, projectID int64, access Access) {
		t.Helper()
		if got, err := e.svc.ProjectAccess(e.ctx, actor, projectID); err != nil || got != access {
			t.Fatalf("acceso de %d a %d = %q, %v; quiero %q", actor.UserID, projectID, got, err, access)
		}
	}
	want(e.juan, e.project.ID, AccessFull) // del equipo
	want(e.ana, priv.ID, AccessFull)       // dueña
	want(e.juan, priv.ID, AccessNone)      // extraño
	want(e.admin, priv.ID, AccessFull)     // admin
	want(e.juan, 9999, AccessNone)         // no existe

	if hidden, _ := e.svc.HiddenProjects(e.ctx, e.juan); !hidden[priv.ID] || hidden[e.project.ID] {
		t.Fatalf("ocultos para Juan = %v", hidden)
	}
	if list, _ := e.svc.VisibleProjects(e.ctx, e.juan); len(list) != 1 {
		t.Fatalf("Juan ve %+v", list)
	}

	// Juan no puede compartir lo de Ana; Ana sí. Le llega un aviso.
	wantRule(t, e.svc.ShareProject(e.ctx, e.juan, priv.ID, e.juan.UserID, AccessEditor), rules.CodeForbidden)
	wantRule(t, e.svc.ShareProject(e.ctx, e.ana, e.project.ID, e.juan.UserID, AccessViewer), rules.CodeInvalidInput)
	if err := e.svc.ShareProject(e.ctx, e.ana, priv.ID, e.juan.UserID, AccessViewer); err != nil {
		t.Fatal(err)
	}
	want(e.juan, priv.ID, AccessViewer)
	notices, _ := e.svc.ListNotices(e.ctx, e.juan.UserID, 5)
	if len(notices) == 0 || notices[0].Kind != noticeShared {
		t.Fatalf("avisos de Juan = %+v", notices)
	}
	if list, _ := e.svc.VisibleProjects(e.ctx, e.juan); len(list) != 2 {
		t.Fatalf("Juan con la compartida ve %+v", list)
	}
	if err := e.svc.ShareProject(e.ctx, e.ana, priv.ID, e.juan.UserID, AccessEditor); err != nil {
		t.Fatal(err)
	}
	want(e.juan, priv.ID, AccessEditor)

	// Solo la dueña (o un admin) la borra.
	wantRule(t, e.svc.DeleteProject(e.ctx, e.juan, priv.ID), rules.CodeForbidden)

	// Una mención a quien no ve la carpeta no le avisa.
	if err := e.svc.UnshareProject(e.ctx, e.ana, priv.ID, e.juan.UserID); err != nil {
		t.Fatal(err)
	}
	want(e.juan, priv.ID, AccessNone)
	before, _ := e.svc.ListNotices(e.ctx, e.juan.UserID, 50)
	if _, err := e.svc.AddNote(e.ctx, e.ana, priv.ID, "", "Mira esto @juan"); err != nil {
		t.Fatal(err)
	}
	if after, _ := e.svc.ListNotices(e.ctx, e.juan.UserID, 50); len(after) != len(before) {
		t.Fatal("se avisó de una nota privada a quien no la ve")
	}
}

func TestSuperAdmin(t *testing.T) {
	e := newEnv(t)
	other := e.newActor("bill", "Bill", true, "pc-9", "PC de Bill")
	// Sin super admins, cualquier admin nombra al primero.
	if err := e.svc.SetSuper(e.ctx, e.admin.UserID, other.UserID, true); err != nil {
		t.Fatal(err)
	}
	u, _ := e.svc.GetUser(e.ctx, other.UserID)
	if !u.IsSuper || u.RoleLabel() != "Super admin" {
		t.Fatalf("bill = %+v", u)
	}
	// Ahora un admin común no lo cambia, ni nombra a otro.
	wantRule(t, e.svc.SetSuper(e.ctx, e.admin.UserID, e.admin.UserID, true), rules.CodeForbidden)
	wantRule(t, e.svc.UpdateUser(e.ctx, e.admin.UserID, other.UserID, "Bill", RoleModeler, ""), rules.CodeForbidden)
	wantRule(t, e.svc.SetActive(e.ctx, e.admin.UserID, other.UserID, false), rules.CodeForbidden)
	// No se queda sin super admin.
	wantRule(t, e.svc.SetSuper(e.ctx, other.UserID, other.UserID, false), rules.CodeLastAdmin)
	// Ni desactivándose ni bajándose de rol: un admin común se nombraría el primero.
	wantRule(t, e.svc.SetActive(e.ctx, other.UserID, other.UserID, false), rules.CodeLastAdmin)
	wantRule(t, e.svc.UpdateUser(e.ctx, other.UserID, other.UserID, "Bill", RoleModeler, ""), rules.CodeLastAdmin)
	// Un admin común tampoco le corta la app.
	token, _, err := e.svc.CreateToken(e.ctx, other.UserID, "PC de Bill")
	if err != nil {
		t.Fatal(err)
	}
	wantRule(t, e.svc.RevokeToken(e.ctx, e.admin, token.ID), rules.CodeForbidden)
}

// Al dejar de compartir, sus solicitudes ahí quedan libres y ya no puede
// escribir en ellas (por ejemplo, respondiendo por WhatsApp).
func TestUnshareFreesRequests(t *testing.T) {
	e := newEnv(t)
	priv, err := e.svc.CreatePrivateProject(e.ctx, e.ana, "Borradores", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := e.svc.ShareProject(e.ctx, e.ana, priv.ID, e.juan.UserID, AccessEditor); err != nil {
		t.Fatal(err)
	}
	e.ana.CanAssign = true
	r, err := e.svc.CreateRequest(e.ctx, e.ana, NewRequestInput{Title: "Modelar la tolva", Body: "La de la mina", ProjectID: priv.ID, AssigneeID: e.juan.UserID})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.ChangeRequest(e.ctx, e.juan, r.ID, RequestTake, 0); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.UnshareProject(e.ctx, e.ana, priv.ID, e.juan.UserID); err != nil {
		t.Fatal(err)
	}
	got, err := e.svc.GetRequest(e.ctx, r.ID)
	if err != nil || got.AssigneeID != 0 || got.Status != RequestOpen {
		t.Fatalf("solicitud = %+v, %v", got, err)
	}
	wantRule(t, e.svc.CommentRequest(e.ctx, e.juan, r.ID, "Ya casi"), rules.CodeNotFound)
}

func TestStatusLabelAssigned(t *testing.T) {
	for _, tc := range []struct {
		r    Request
		want string
	}{
		{Request{Status: RequestWorking}, "Asignada"},
		{Request{Status: RequestWorking, Progress: 10}, "En curso"},
		{Request{Status: RequestOpen}, "Abierta"},
	} {
		if got := tc.r.StatusLabel(); got != tc.want {
			t.Errorf("%+v = %q, quiero %q", tc.r, got, tc.want)
		}
	}
}
