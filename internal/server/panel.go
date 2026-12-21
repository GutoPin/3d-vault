package server

import (
	"encoding/csv"
	"errors"
	"fmt"
	"math"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"3d-vault/internal/rules"
	"3d-vault/internal/vault"
)

// Panel del administrador: cómo va el equipo esta semana, cada proyecto y cada
// persona, más las subidas y las horas de los últimos días.

type kpiTile struct {
	Label, Value, Sub string
	Delta             string // «▲ 3 h» frente a la semana pasada a esta altura
}

type projectStatus struct {
	Label, Tone, Icon string
}

var (
	statusOnTime  = projectStatus{"A tiempo", "pos", "circle-check"}
	statusAtRisk  = projectStatus{"En riesgo", "warn", "triangle-alert"}
	statusLate    = projectStatus{"Atrasado", "neg", "circle-alert"}
	statusNoDue   = projectStatus{"Sin fecha", "", ""}
	statusNoPlans = projectStatus{"Sin solicitudes", "", ""}
)

type projectRow struct {
	vault.Project
	Progress  int
	HasPlan   bool
	Spent     float64 // minutos
	Estimate  int64
	Due       time.Time
	Open      int
	Late      int
	Status    projectStatus
	OverSpent bool
}

type personRow struct {
	vault.User
	Week, Month float64
	Uploads     int
	Open        int
	Resolved    int
	AvgProgress int
	Last        time.Time
}

type workdayDay struct {
	Value int
	Label string
	On    bool
}

type panelData struct {
	Workday     []workdayDay
	Start, End  string // «09:00»
	KPIs        []kpiTile
	Projects    []projectRow
	People      []personRow
	UploadChart columnChart
	HoursChart  columnChart
	Recent      []vault.UploadRow
	Jobs        []jobRow
	JobOrder    string // cómo se ordena Trabajos: horas, persona, proyecto, avance o entrega
}

// sortJobs ordena Trabajos por la columna elegida; las horas, de más a menos,
// desempatan siempre. Sin fecha de entrega va al final.
func sortJobs(jobs []jobRow, order string) string {
	less := map[string]func(a, b jobRow) bool{
		"persona":  func(a, b jobRow) bool { return strings.ToLower(a.Person) < strings.ToLower(b.Person) },
		"proyecto": func(a, b jobRow) bool { return strings.ToLower(a.ProjectName) < strings.ToLower(b.ProjectName) },
		"avance":   func(a, b jobRow) bool { return a.ID != 0 && (b.ID == 0 || a.Done() < b.Done()) },
		"entrega": func(a, b jobRow) bool {
			return !a.DueAt.IsZero() && (b.DueAt.IsZero() || a.DueAt.Before(b.DueAt))
		},
	}[order]
	if less == nil {
		return "horas" // ya vienen así
	}
	sort.SliceStable(jobs, func(i, j int) bool {
		if less(jobs[i], jobs[j]) {
			return true
		}
		return !less(jobs[j], jobs[i]) && jobs[i].Spent > jobs[j].Spent
	})
	return order
}

// jobRow es un trabajo con sus horas: una solicitud, o las horas de alguien en
// un proyecto que no caen en ninguna solicitud (Request.ID == 0).
type jobRow struct {
	vault.Request
	Person string
	Spent  float64
	Over   bool // más horas que lo estimado
	IsLate bool
}

// jobRows: solicitudes abiertas o resueltas en los últimos 30 días, y las horas
// sin solicitud de esos días; las de más horas primero.
func jobRows(reqs []vault.Request, log []vault.WorkSlice, users []vault.User, projects []vault.Project, now time.Time) []jobRow {
	from := now.AddDate(0, 0, -30)
	spent := map[int64]float64{}
	type key struct{ user, project int64 }
	loose := map[key]float64{}
	for _, sl := range log {
		spent[sl.RequestID] += sl.Minutes
		if sl.RequestID == 0 && sl.Day >= from.Format(time.DateOnly) {
			loose[key{sl.UserID, sl.ProjectID}] += sl.Minutes
		}
	}
	var out []jobRow
	for _, q := range reqs {
		if q.Open() || q.ResolvedAt.After(from) {
			m := spent[q.ID]
			out = append(out, jobRow{Request: q, Person: q.Assignee, Spent: m, Over: q.EstimateMinutes > 0 && m > float64(q.EstimateMinutes), IsLate: q.Late(now)})
		}
	}
	names, people := map[int64]string{}, map[int64]string{}
	for _, p := range projects {
		names[p.ID] = p.Name
	}
	for _, u := range users {
		people[u.ID] = u.DisplayName
	}
	for k, m := range loose {
		out = append(out, jobRow{Request: vault.Request{ProjectID: k.project, ProjectName: names[k.project]}, Person: people[k.user], Spent: m})
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Spent > out[j].Spent })
	return out
}

// writeJobsCSV baja la tabla de trabajos.
func writeJobsCSV(w http.ResponseWriter, jobs []jobRow, now time.Time) {
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="trabajos-`+now.Format(time.DateOnly)+`.csv"`)
	w.Write([]byte("\ufeff"))
	out := csv.NewWriter(w)
	out.Write([]string{"Trabajo", "Persona", "Proyecto", "Horas", "Horas estimadas", "Avance (%)", "Estado", "Entrega"})
	for _, j := range jobs {
		title, status, due, estimate, done := "Sin solicitud", "", "", "", ""
		if j.ID != 0 {
			title, status, estimate, done = j.Title, j.StatusLabel(), decimalHours(float64(j.EstimateMinutes)), strconv.Itoa(j.Done())
			if !j.DueAt.IsZero() {
				due = j.DueAt.Format(time.DateOnly)
			}
		}
		out.Write([]string{csvSafe(title), csvSafe(j.Person), csvSafe(j.ProjectName), decimalHours(j.Spent), estimate, done, status, due})
	}
	out.Flush()
}

// projectProgress: Σ(peso × avance) / Σ peso de sus solicitudes.
func projectProgress(reqs []vault.Request) int {
	var weight, done int64
	for _, r := range reqs {
		weight += r.Weight()
		done += r.Weight() * int64(r.Done())
	}
	if weight == 0 {
		return 0
	}
	return int(done / weight)
}

// statusOf es el semáforo: atrasado si pasó la fecha sin llegar al 100 %; en
// riesgo si el tiempo transcurrido va más de 15 puntos por delante del avance o
// si alguna solicitud está atrasada.
func statusOf(start, due time.Time, progress, late int, now time.Time) projectStatus {
	switch {
	case due.IsZero() && late > 0:
		return statusAtRisk
	case due.IsZero():
		return statusNoDue
	case progress >= 100:
		return statusOnTime
	case now.After(due):
		return statusLate
	case late > 0:
		return statusAtRisk
	}
	total := due.Sub(start).Seconds()
	if total > 0 && now.Sub(start).Seconds()/total*100 > float64(progress)+15 {
		return statusAtRisk
	}
	return statusOnTime
}

func delta(now, before float64, format func(float64) string) string {
	switch d := now - before; {
	case math.Abs(d) < 0.5:
		return "igual que la semana pasada"
	case d > 0:
		return "▲ " + format(d) + " más que la semana pasada"
	default:
		return "▼ " + format(-d) + " menos que la semana pasada"
	}
}

func countText(v float64) string { return strconv.Itoa(int(math.Round(v))) }

func minutesText(v float64) string { return hours(int64(math.Round(v))) }

func hoursText(v float64) string { return minutesText(v * 60) }

func (s *Server) webPanel(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	now := time.Now()
	monday := mondayOf(now)
	monthStart := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.Local)
	chartFrom := monday.AddDate(0, 0, -7*11) // 12 semanas
	hoursFrom := time.Date(now.Year(), now.Month(), now.Day()-13, 0, 0, 0, 0, time.Local)

	log, err := s.svc.WorkLog(ctx, time.Time{}, now)
	if err != nil {
		s.webFail(w, r, err)
		return
	}
	uploads, err := s.svc.Uploads(ctx, chartFrom.AddDate(0, 0, -7), now)
	if err != nil {
		s.webFail(w, r, err)
		return
	}
	reqs, err := s.svc.ListRequests(ctx, vault.RequestFilter{Status: "todas", All: true})
	if err != nil {
		s.webFail(w, r, err)
		return
	}
	users, err := s.activeUsers(r)
	if err != nil {
		s.webFail(w, r, err)
		return
	}
	projects, err := s.svc.ListProjects(ctx)
	if err != nil {
		s.webFail(w, r, err)
		return
	}
	last, err := s.svc.LastActivity(ctx)
	if err != nil {
		s.webFail(w, r, err)
		return
	}
	workday, err := s.svc.GetWorkday(ctx)
	if err != nil {
		s.webFail(w, r, err)
		return
	}

	inRange := func(day string, from, to time.Time) bool {
		return day >= from.Format(time.DateOnly) && day < to.Format(time.DateOnly)
	}
	sumHours := func(from, to time.Time, keep func(vault.WorkSlice) bool) float64 {
		total := 0.0
		for _, sl := range log {
			if inRange(sl.Day, from, to) && (keep == nil || keep(sl)) {
				total += sl.Minutes
			}
		}
		return total
	}
	// La semana pasada «a esta altura»: hasta el mismo día de la semana, incluido.
	prevFrom := monday.AddDate(0, 0, -7)
	prevTo := prevFrom.Add(now.Sub(monday))
	tomorrow := time.Date(now.Year(), now.Month(), now.Day()+1, 0, 0, 0, 0, time.Local)
	prevDayEnd := time.Date(prevTo.Year(), prevTo.Month(), prevTo.Day()+1, 0, 0, 0, 0, time.Local)
	weekHours := sumHours(monday, tomorrow, nil)
	prevHours := sumHours(prevFrom, prevDayEnd, nil)

	var weekUploads, prevUploads float64
	var weekBytes int64
	for _, u := range uploads {
		switch {
		case !u.At.Before(monday):
			weekUploads++
			weekBytes += u.Size
		case !u.At.Before(prevFrom) && u.At.Before(prevTo):
			prevUploads++
		}
	}

	var open, late, resolvedWeek, resolvedPrev int
	byProject := map[int64][]vault.Request{}
	for _, q := range reqs {
		byProject[q.ProjectID] = append(byProject[q.ProjectID], q)
		if q.Open() {
			open++
			if q.Late(now) {
				late++
			}
		} else if !q.ResolvedAt.Before(monday) {
			resolvedWeek++
		} else if !q.ResolvedAt.Before(prevFrom) && q.ResolvedAt.Before(prevTo) {
			resolvedPrev++
		}
	}

	data := panelData{Start: clock(workday.Start), End: clock(workday.End)}
	for _, d := range []int{1, 2, 3, 4, 5, 6, 0} {
		data.Workday = append(data.Workday, workdayDay{Value: d, Label: weekdaysShort[d], On: workday.Days[d]})
	}
	spentByProject := map[int64]float64{}
	for _, sl := range log {
		spentByProject[sl.ProjectID] += sl.Minutes
	}
	statusCount := map[string]int{}
	for _, p := range projects {
		if p.Archived {
			continue
		}
		row := projectRow{Project: p, Spent: spentByProject[p.ID], Estimate: p.EstimateMinutes, Due: p.DueAt}
		list := byProject[p.ID]
		row.HasPlan = len(list) > 0
		row.Progress = projectProgress(list)
		var estimate int64
		for _, q := range list {
			estimate += q.EstimateMinutes
			if q.Open() {
				row.Open++
				if q.Late(now) {
					row.Late++
				}
			}
		}
		if row.Estimate == 0 {
			row.Estimate = estimate
		}
		row.OverSpent = row.Estimate > 0 && row.Spent > float64(row.Estimate)
		row.Status = statusOf(p.CreatedAt, row.Due, row.Progress, row.Late, now)
		if !row.HasPlan && row.Due.IsZero() {
			row.Status = statusNoPlans
		}
		statusCount[row.Status.Label]++
		data.Projects = append(data.Projects, row)
	}
	order := map[string]int{statusLate.Label: 0, statusAtRisk.Label: 1, statusOnTime.Label: 2, statusNoDue.Label: 3, statusNoPlans.Label: 4}
	sort.SliceStable(data.Projects, func(i, j int) bool {
		return order[data.Projects[i].Status.Label] < order[data.Projects[j].Status.Label]
	})

	data.KPIs = []kpiTile{
		{Label: "Horas del equipo esta semana", Value: minutesText(weekHours), Delta: delta(weekHours, prevHours, minutesText)},
		{Label: "Versiones subidas esta semana", Value: countText(weekUploads), Sub: formatBytes(weekBytes), Delta: delta(weekUploads, prevUploads, countText)},
		{Label: "Solicitudes resueltas esta semana", Value: strconv.Itoa(resolvedWeek), Delta: delta(float64(resolvedWeek), float64(resolvedPrev), countText)},
		{Label: "Solicitudes abiertas", Value: strconv.Itoa(open), Sub: plural(late, "atrasada", "atrasadas")},
		{Label: "Proyectos atrasados o en riesgo", Value: strconv.Itoa(statusCount[statusLate.Label] + statusCount[statusAtRisk.Label]),
			Sub: strconv.Itoa(statusCount[statusOnTime.Label]) + " a tiempo"},
	}
	if s.svc.WhatsAppEnabled() {
		sent, failed, err := s.svc.WhatsAppCounts(ctx, monday)
		if err != nil {
			s.webFail(w, r, err)
			return
		}
		tile := kpiTile{Label: "Mensajes de WhatsApp esta semana", Value: strconv.Itoa(sent)}
		if failed > 0 {
			tile.Sub = plural(failed, "no llegó", "no llegaron") + " (ver Usuarios)"
		}
		data.KPIs = append(data.KPIs, tile)
	}

	for _, u := range users {
		row := personRow{User: u, Last: last[u.ID]}
		row.Week = sumHours(monday, tomorrow, func(sl vault.WorkSlice) bool { return sl.UserID == u.ID })
		row.Month = sumHours(monthStart, tomorrow, func(sl vault.WorkSlice) bool { return sl.UserID == u.ID })
		for _, up := range uploads {
			if up.UserID == u.ID && !up.At.Before(monday) {
				row.Uploads++
			}
		}
		var progress, working int
		for _, q := range reqs {
			if q.AssigneeID != u.ID {
				continue
			}
			if q.Open() {
				row.Open++
				progress += q.Progress
				working++
			} else if !q.ResolvedAt.Before(monthStart) {
				row.Resolved++
			}
		}
		if working > 0 {
			row.AvgProgress = progress / working
		}
		data.People = append(data.People, row)
	}
	sort.SliceStable(data.People, func(i, j int) bool { return data.People[i].Week > data.People[j].Week })

	// Subidas por semana.
	weekLabels := make([]string, 12)
	weekCounts := make([]float64, 12)
	for i := range weekLabels {
		weekLabels[i] = shortDate(chartFrom.AddDate(0, 0, 7*i))
	}
	for _, u := range uploads {
		if i := int(u.At.Sub(chartFrom).Hours() / (24 * 7)); !u.At.Before(chartFrom) && i < 12 {
			weekCounts[i]++
		}
	}
	data.UploadChart = newColumnChart("Versiones subidas por semana", weekLabels,
		[]chartSeries{{Name: "Versiones", Class: "s1", Values: weekCounts}}, 2, 4, countText)

	// Horas por día, apiladas por persona: las 5 con más horas y «Otros».
	dayLabels := make([]string, 14)
	dayIndex := map[string]int{}
	for i := range dayLabels {
		d := hoursFrom.AddDate(0, 0, i)
		dayLabels[i] = weekdaysShort[d.Weekday()] + " " + strconv.Itoa(d.Day())
		dayIndex[d.Format(time.DateOnly)] = i
	}
	perUser := map[int64][]float64{}
	userTotal := map[int64]float64{}
	for _, sl := range log {
		i, ok := dayIndex[sl.Day]
		if !ok {
			continue
		}
		if perUser[sl.UserID] == nil {
			perUser[sl.UserID] = make([]float64, 14)
		}
		perUser[sl.UserID][i] += sl.Minutes
		userTotal[sl.UserID] += sl.Minutes
	}
	names := map[int64]string{}
	for _, u := range users {
		names[u.ID] = u.DisplayName
	}
	ids := make([]int64, 0, len(perUser))
	for id := range perUser {
		ids = append(ids, id)
	}
	// El color sigue a la persona (por id), no a su puesto en el ranking.
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	top := append([]int64(nil), ids...)
	sort.SliceStable(top, func(i, j int) bool { return userTotal[top[i]] > userTotal[top[j]] })
	if len(top) > 5 {
		top = top[:5]
	}
	inTop := map[int64]bool{}
	for _, id := range top {
		inTop[id] = true
	}
	var series []chartSeries
	others := make([]float64, 14)
	slot := 0
	for _, id := range ids {
		if !inTop[id] {
			for i, v := range perUser[id] {
				others[i] += v
			}
			continue
		}
		slot++
		name := names[id]
		if name == "" {
			name = "Cuenta desactivada"
		}
		series = append(series, chartSeries{Name: name, Class: "s" + strconv.Itoa(slot), Values: perUser[id]})
	}
	if len(ids) > 5 {
		series = append(series, chartSeries{Name: "Otros", Class: "s-otros", Values: others})
	}
	if len(series) == 0 {
		series = []chartSeries{{Name: "Horas", Class: "s1", Values: make([]float64, 14)}}
	}
	// En horas, no en minutos: el eje se lee mejor.
	for i := range series {
		for j := range series[i].Values {
			series[i].Values[j] /= 60
		}
	}
	data.HoursChart = newColumnChart("Horas por día", dayLabels, series, 2, 2, hoursText)

	if len(uploads) > 10 {
		data.Recent = uploads[:10]
	} else {
		data.Recent = uploads
	}
	data.Jobs = jobRows(reqs, log, users, projects, now)
	data.JobOrder = sortJobs(data.Jobs, r.URL.Query().Get("orden"))
	if r.URL.Query().Get("formato") == "csv" {
		writeJobsCSV(w, data.Jobs, now)
		return
	}
	s.render(w, r, http.StatusOK, "panel", pageData{Title: "Panel", Active: "panel", Data: data})
}

func clock(minutes int) string {
	return fmt.Sprintf("%02d:%02d", minutes/60, minutes%60)
}

func parseClock(raw string) (int, bool) {
	t, err := time.Parse("15:04", raw)
	if err != nil {
		return 0, false
	}
	return t.Hour()*60 + t.Minute(), true
}

// webSetWorkday cambia la jornada con la que se cuentan las horas de todos.
func (s *Server) webSetWorkday(w http.ResponseWriter, r *http.Request) {
	if err := parseForm(w, r); err != nil {
		s.webFail(w, r, err)
		return
	}
	var wd vault.Workday
	for _, v := range r.PostForm["dias"] {
		if d, err := strconv.Atoi(v); err == nil && d >= 0 && d < 7 {
			wd.Days[d] = true
		}
	}
	start, ok1 := parseClock(r.PostForm.Get("entrada"))
	end, ok2 := parseClock(r.PostForm.Get("salida"))
	var err error
	if !ok1 || !ok2 {
		err = &rules.Error{Code: rules.CodeInvalidInput, Message: "Escribe la hora como 09:00."}
	} else {
		wd.Start, wd.End = start, end
		err = s.svc.SetWorkday(r.Context(), webActor(r), wd)
	}
	if err != nil {
		var re *rules.Error
		if errors.As(err, &re) {
			s.renderMessage(w, r, statusForCode(re.Code), "No se pudo guardar la jornada", re.Message)
			return
		}
		s.webFail(w, r, err)
		return
	}
	s.flash(w, "Jornada guardada. Las horas de todos se recalculan con ella, también las pasadas.")
	http.Redirect(w, r, "/panel#jornada", http.StatusSeeOther)
}
