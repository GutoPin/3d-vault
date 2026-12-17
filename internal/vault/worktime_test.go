package vault

import (
	"database/sql"
	"testing"
	"time"

	"3d-vault/internal/rules"
)

func TestSplitWork(t *testing.T) {
	loc := time.FixedZone("Lima", -5*3600)
	at := func(day, hour, min int) time.Time { return time.Date(2026, 12, day, hour, min, 0, 0, loc) }
	// 14 de diciembre de 2026 es lunes; 19 y 20, sábado y domingo.
	from, to := at(14, 0, 0), at(21, 0, 0)
	minutes := func(slices []WorkSlice) map[string]float64 {
		out := map[string]float64{}
		for _, s := range slices {
			out[s.Day+"/"+string(rune('0'+s.ProjectID))] += s.Minutes
		}
		return out
	}
	tests := []struct {
		name  string
		spans []LockSpan
		want  map[string]float64
	}{
		{"dentro de la jornada", []LockSpan{{UserID: 1, ProjectID: 1, From: at(14, 10, 0), To: at(14, 12, 30)}},
			map[string]float64{"2026-12-14/1": 150}},
		{"un bloqueo olvidado de noche se recorta a la jornada", []LockSpan{{UserID: 1, ProjectID: 1, From: at(14, 17, 0), To: at(15, 10, 0)}},
			map[string]float64{"2026-12-14/1": 60, "2026-12-15/1": 60}},
		{"el fin de semana no cuenta", []LockSpan{{UserID: 1, ProjectID: 1, From: at(18, 17, 0), To: at(21, 0, 0)}},
			map[string]float64{"2026-12-18/1": 60}},
		{"dos archivos a la vez se reparten sin contar doble", []LockSpan{
			{UserID: 1, ProjectID: 1, From: at(14, 9, 0), To: at(14, 11, 0)},
			{UserID: 1, ProjectID: 2, From: at(14, 10, 0), To: at(14, 12, 0)},
		}, map[string]float64{"2026-12-14/1": 90, "2026-12-14/2": 90}},
		{"dos archivos del mismo proyecto cuentan una vez", []LockSpan{
			{UserID: 1, ProjectID: 1, From: at(14, 9, 0), To: at(14, 11, 0)},
			{UserID: 1, ProjectID: 1, From: at(14, 10, 0), To: at(14, 12, 0)},
		}, map[string]float64{"2026-12-14/1": 180}},
		{"fuera del periodo no cuenta", []LockSpan{{UserID: 1, ProjectID: 1, From: at(10, 9, 0), To: at(14, 10, 0)}},
			map[string]float64{"2026-12-14/1": 60}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := minutes(splitWork(tt.spans, DefaultWorkday, from, to))
			if len(got) != len(tt.want) {
				t.Fatalf("got %v, want %v", got, tt.want)
			}
			for k, v := range tt.want {
				if got[k] != v {
					t.Fatalf("got %v, want %v", got, tt.want)
				}
			}
		})
	}
}

// WorkLog arma los ratos desde la actividad real, los carga a la solicitud de esa
// carpeta y suma los ajustes.
func TestWorkLog(t *testing.T) {
	e := newEnv(t)
	created := e.newAsset("Modelos/Camiones/797F.blend")
	req, err := e.svc.CreateRequest(e.ctx, e.admin, NewRequestInput{Title: "797F", Body: "x", ProjectID: e.project.ID, Folder: "Modelos/Camiones", AssigneeID: e.ana.UserID})
	if err != nil {
		t.Fatal(err)
	}
	exec := func(q string, args ...any) (any, error) {
		return nil, e.db.WriteTx(e.ctx, func(tx *sql.Tx) error {
			_, err := tx.ExecContext(e.ctx, q, args...)
			return err
		})
	}
	// Ana bloquea el lunes de 10:00 a 12:00 y Juan se lo quita a las 12:00.
	monday := time.Date(2030, 1, 7, 0, 0, 0, 0, time.Local)
	for _, row := range []struct {
		user   int64
		action string
		at     time.Time
	}{
		{e.ana.UserID, actionLock, monday.Add(10 * time.Hour)},
		{e.juan.UserID, actionTakeover, monday.Add(12 * time.Hour)},
		{e.juan.UserID, actionUnlock, monday.Add(13 * time.Hour)},
	} {
		if _, err := exec(`INSERT INTO activity(user_id, action, project_id, asset_id, detail, created_at) VALUES (?, ?, ?, ?, '', ?)`,
			row.user, row.action, e.project.ID, created.Asset.ID, millis(row.at)); err != nil {
			t.Fatal(err)
		}
	}
	// La solicitud se creó «ahora»; para el ejemplo, antes del lunes.
	if _, err := exec(`UPDATE requests SET created_at = ? WHERE id = ?`, millis(monday), req.ID); err != nil {
		t.Fatal(err)
	}
	// Un día que aún no llega no se corrige.
	wantRule(t, e.svc.AddAdjustment(e.ctx, e.ana, e.ana.UserID, e.project.ID, "2030-01-07", 30, "x"), rules.CodeInvalidInput)
	realNow := e.svc.now
	e.svc.now = func() time.Time { return monday.AddDate(0, 0, 1) }
	if err := e.svc.AddAdjustment(e.ctx, e.ana, e.ana.UserID, e.project.ID, "2030-01-07", 30, "Reunión con el cliente"); err != nil {
		t.Fatal(err)
	}
	wantRule(t, e.svc.AddAdjustment(e.ctx, e.ana, e.juan.UserID, e.project.ID, "2030-01-07", 30, "x"), rules.CodeForbidden)
	e.svc.now = realNow

	log, err := e.svc.WorkLog(e.ctx, monday, monday.AddDate(0, 0, 1))
	if err != nil {
		t.Fatal(err)
	}
	got := map[int64]float64{}
	for _, s := range log {
		got[s.UserID] += s.Minutes
		if s.UserID == e.ana.UserID && !s.Adjusted && s.RequestID != req.ID {
			t.Fatalf("el rato de Ana no se cargó a la solicitud: %+v", s)
		}
	}
	if got[e.ana.UserID] != 150 || got[e.juan.UserID] != 60 {
		t.Fatalf("minutos = %v", got)
	}
}
