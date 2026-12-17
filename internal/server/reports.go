package server

import (
	"encoding/csv"
	"math"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"3d-vault/internal/vault"
)

// Reportes de una semana o un mes: por persona y por proyecto, comparados con el
// periodo anterior. El admin ve a todos; los demás, solo lo suyo.

type reportRow struct {
	ID       int64
	Name     string
	Minutes  float64
	Before   float64 // minutos del periodo anterior
	Uploads  int
	Bytes    int64
	Resolved int
	Advanced int // solicitudes que avanzaron
	Gain     int // proyectos: puntos de avance ganados, ponderados por estimación
}

type reportData struct {
	Month      bool
	From, To   time.Time // [From, To)
	Label      string
	Prev, Next string
	IsCurrent  bool
	People     []reportRow
	Projects   []reportRow
	Total      reportRow
	All        bool // el admin: todos; si no, solo quien mira
	CSVPerson  string
	CSVProject string
}

var monthsLong = [...]string{"enero", "febrero", "marzo", "abril", "mayo", "junio", "julio", "agosto", "septiembre", "octubre", "noviembre", "diciembre"}

// reportPeriod devuelve el periodo que contiene desde y el anterior.
func reportPeriod(month bool, desde time.Time) (from, to, prevFrom time.Time) {
	if month {
		from = time.Date(desde.Year(), desde.Month(), 1, 0, 0, 0, 0, time.Local)
		return from, from.AddDate(0, 1, 0), from.AddDate(0, -1, 0)
	}
	from = mondayOf(desde)
	return from, from.AddDate(0, 0, 7), from.AddDate(0, 0, -7)
}

// progressAt es el último % marcado en cada solicitud antes de t.
func progressAt(marks []vault.ProgressMark, t time.Time) map[int64]int {
	out := map[int64]int{}
	for _, m := range marks {
		if m.At.Before(t) {
			out[m.RequestID] = m.Progress
		}
	}
	return out
}

func (s *Server) reportData(r *http.Request) (reportData, error) {
	ctx := r.Context()
	me, _ := currentUser(r)
	q := r.URL.Query()
	d := reportData{Month: q.Get("periodo") == "mes", All: me.IsAdmin}
	now := time.Now()
	desde := now
	if t, err := time.ParseInLocation(time.DateOnly, q.Get("desde"), time.Local); err == nil {
		desde = t
	}
	var prevFrom time.Time
	d.From, d.To, prevFrom = reportPeriod(d.Month, desde)
	d.IsCurrent = !now.Before(d.From) && now.Before(d.To)
	d.Prev = prevFrom.Format(time.DateOnly)
	d.Next = d.To.Format(time.DateOnly)
	if d.Month {
		d.Label = monthsLong[d.From.Month()-1] + " de " + strconv.Itoa(d.From.Year())
	} else {
		last := d.To.AddDate(0, 0, -1)
		d.Label = "semana del " + shortDate(d.From) + " al " + shortDate(last)
	}
	period := "semana"
	if d.Month {
		period = "mes"
	}
	base := url.Values{"periodo": {period}, "desde": {d.From.Format(time.DateOnly)}}
	base.Set("formato", "csv")
	base.Set("por", "persona")
	d.CSVPerson = "/reportes?" + base.Encode()
	base.Set("por", "proyecto")
	d.CSVProject = "/reportes?" + base.Encode()

	end := d.To
	if end.After(now) {
		end = now
	}
	log, err := s.svc.WorkLog(ctx, prevFrom, end)
	if err != nil {
		return d, err
	}
	uploads, err := s.svc.Uploads(ctx, d.From, d.To)
	if err != nil {
		return d, err
	}
	reqs, err := s.svc.ListRequests(ctx, vault.RequestFilter{Status: "todas", All: true})
	if err != nil {
		return d, err
	}
	marks, err := s.svc.ProgressMarks(ctx, d.To)
	if err != nil {
		return d, err
	}
	users, err := s.svc.ListUsers(ctx)
	if err != nil {
		return d, err
	}
	projects, err := s.svc.ListProjects(ctx)
	if err != nil {
		return d, err
	}
	mine := func(userID int64) bool { return d.All || userID == me.ID }

	people := map[int64]*reportRow{}
	for _, u := range users {
		if mine(u.ID) && (u.IsActive || !d.All) {
			people[u.ID] = &reportRow{ID: u.ID, Name: u.DisplayName}
		}
	}
	byProject := map[int64]*reportRow{}
	for _, p := range projects {
		byProject[p.ID] = &reportRow{ID: p.ID, Name: p.Name}
	}
	fromDay := d.From.Format(time.DateOnly)
	for _, sl := range log {
		if !mine(sl.UserID) {
			continue
		}
		cur := sl.Day >= fromDay
		if p := people[sl.UserID]; p != nil {
			if cur {
				p.Minutes += sl.Minutes
			} else {
				p.Before += sl.Minutes
			}
		}
		if p := byProject[sl.ProjectID]; p != nil {
			if cur {
				p.Minutes += sl.Minutes
			} else {
				p.Before += sl.Minutes
			}
		}
	}
	for _, u := range uploads {
		if !mine(u.UserID) {
			continue
		}
		if p := people[u.UserID]; p != nil {
			p.Uploads++
			p.Bytes += u.Size
		}
		if p := byProject[u.ProjectID]; p != nil {
			p.Uploads++
			p.Bytes += u.Size
		}
	}
	before, after := progressAt(marks, d.From), progressAt(marks, d.To)
	weight := map[int64]int64{}
	gain := map[int64]int64{}
	for _, q := range reqs {
		weight[q.ProjectID] += q.Weight()
		g := after[q.ID] - before[q.ID]
		if g > 0 && mine(q.AssigneeID) {
			gain[q.ProjectID] += q.Weight() * int64(g)
			if p := people[q.AssigneeID]; p != nil {
				p.Advanced++
			}
		}
		if q.Status == vault.RequestResolved && !q.ResolvedAt.Before(d.From) && q.ResolvedAt.Before(d.To) && mine(q.AssigneeID) {
			if p := people[q.AssigneeID]; p != nil {
				p.Resolved++
			}
			if p := byProject[q.ProjectID]; p != nil {
				p.Resolved++
			}
		}
	}
	for id, p := range byProject {
		if weight[id] > 0 {
			p.Gain = int(gain[id] / weight[id])
		}
	}
	for _, p := range people {
		d.People = append(d.People, *p)
		d.Total.Minutes += p.Minutes
		d.Total.Before += p.Before
		d.Total.Uploads += p.Uploads
		d.Total.Bytes += p.Bytes
		d.Total.Resolved += p.Resolved
	}
	for _, p := range byProject {
		if p.Minutes > 0 || p.Before > 0 || p.Uploads > 0 || p.Gain > 0 || p.Resolved > 0 {
			d.Projects = append(d.Projects, *p)
		}
	}
	byMinutes := func(rows []reportRow) {
		sort.Slice(rows, func(i, j int) bool {
			if rows[i].Minutes != rows[j].Minutes {
				return rows[i].Minutes > rows[j].Minutes
			}
			return rows[i].Name < rows[j].Name
		})
	}
	byMinutes(d.People)
	byMinutes(d.Projects)
	return d, nil
}

func (s *Server) webReports(w http.ResponseWriter, r *http.Request) {
	d, err := s.reportData(r)
	if err != nil {
		s.webFail(w, r, err)
		return
	}
	if r.URL.Query().Get("formato") == "csv" {
		writeReportCSV(w, d, r.URL.Query().Get("por") == "proyecto")
		return
	}
	s.render(w, r, http.StatusOK, "reports", pageData{Title: "Reporte de " + d.Label, Active: "reports", Data: d})
}

func decimalHours(minutes float64) string {
	return strconv.FormatFloat(math.Round(minutes/6)/10, 'f', 1, 64)
}

func writeReportCSV(w http.ResponseWriter, d reportData, projects bool) {
	name, rows := "personas", d.People
	head := []string{"Persona", "Horas", "Horas periodo anterior", "Versiones", "MB subidos", "Solicitudes resueltas", "Solicitudes con avance"}
	if projects {
		name, rows = "proyectos", d.Projects
		head = []string{"Proyecto", "Horas", "Horas periodo anterior", "Versiones", "MB subidos", "Solicitudes resueltas", "Avance ganado (%)"}
	}
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="reporte-`+name+`-`+d.From.Format(time.DateOnly)+`.csv"`)
	w.Write([]byte("\ufeff")) // BOM: Excel abre bien las tildes
	out := csv.NewWriter(w)
	out.Write(head)
	for _, r := range rows {
		last := strconv.Itoa(r.Advanced)
		if projects {
			last = strconv.Itoa(r.Gain)
		}
		out.Write([]string{csvSafe(r.Name), decimalHours(r.Minutes), decimalHours(r.Before), strconv.Itoa(r.Uploads),
			strconv.FormatFloat(float64(r.Bytes)/(1<<20), 'f', 1, 64), strconv.Itoa(r.Resolved), last})
	}
	out.Flush()
}

// csvSafe evita que Excel tome un nombre como fórmula.
func csvSafe(v string) string {
	if v != "" && strings.ContainsRune("=+-@\t\r", rune(v[0])) {
		return "'" + v
	}
	return v
}
