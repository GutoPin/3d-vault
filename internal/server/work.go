package server

import (
	"errors"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"3d-vault/internal/rules"
	"3d-vault/internal/vault"
)

// «Mi trabajo»: las horas de la semana de una persona por proyecto y día, sus
// solicitudes abiertas y las correcciones. El admin ve y corrige a cualquiera.

type workDay struct {
	Label string // «lun 14»
	Date  string // AAAA-MM-DD
	Today bool
}

type workRow struct {
	ProjectID int64
	Name      string
	Minutes   []float64 // uno por día de Days
	Total     float64
}

type workRequest struct {
	vault.Request
	Spent float64 // minutos trabajados en ella, desde siempre
}

type workData struct {
	Person      vault.User
	Mine        bool
	People      []vault.User // para el admin: a quién mirar
	Week        string       // lunes de la semana, AAAA-MM-DD
	Prev, Next  string
	ThisWeek    bool
	Days        []workDay
	Rows        []workRow
	DayTotals   []float64
	Total       float64
	Expected    float64 // minutos de la jornada en la semana
	Requests    []workRequest
	Adjustments []vault.Adjustment
	Projects    []vault.Project
	Today       string
}

var weekdaysShort = [...]string{"dom", "lun", "mar", "mié", "jue", "vie", "sáb"}

// mondayOf devuelve el lunes de la semana de t, a medianoche en la zona del servidor.
func mondayOf(t time.Time) time.Time {
	t = t.In(time.Local)
	offset := (int(t.Weekday()) + 6) % 7
	return time.Date(t.Year(), t.Month(), t.Day()-offset, 0, 0, 0, 0, time.Local)
}

func (s *Server) webWork(w http.ResponseWriter, r *http.Request) {
	id, _ := strconv.ParseInt(r.URL.Query().Get("persona"), 10, 64)
	s.renderWork(w, r, id, r.URL.Query().Get("semana"), http.StatusOK, "")
}

func (s *Server) renderWork(w http.ResponseWriter, r *http.Request, id int64, week string, status int, errMsg string) {
	me, _ := currentUser(r)
	person := me
	if id != 0 && id != me.ID {
		if !me.IsAdmin {
			s.renderBare(w, http.StatusForbidden, "Mi trabajo", "Solo el administrador ve el trabajo de otras personas.")
			return
		}
		u, err := s.svc.GetUser(r.Context(), id)
		if err != nil {
			s.webFail(w, r, err)
			return
		}
		person = u
	}
	now := time.Now()
	monday := mondayOf(now)
	if week != "" {
		if d, err := time.ParseInLocation(time.DateOnly, week, time.Local); err == nil {
			monday = mondayOf(d)
		}
	}
	end := monday.AddDate(0, 0, 7)
	data, err := s.workData(r, person, monday, end, now)
	if err != nil {
		s.webFail(w, r, err)
		return
	}
	data.Mine = person.ID == me.ID
	if me.IsAdmin {
		if data.People, err = s.activeUsers(r); err != nil {
			s.webFail(w, r, err)
			return
		}
	}
	title := "Mi trabajo"
	if !data.Mine {
		title = "Trabajo de " + person.DisplayName
	}
	s.render(w, r, status, "work", pageData{Title: title, Active: "work", Error: errMsg, Data: data})
}

func (s *Server) workData(r *http.Request, person vault.User, monday, end, now time.Time) (workData, error) {
	ctx := r.Context()
	d := workData{
		Person: person, Week: monday.Format(time.DateOnly), Today: now.In(time.Local).Format(time.DateOnly),
		Prev: monday.AddDate(0, 0, -7).Format(time.DateOnly), Next: end.Format(time.DateOnly),
		ThisWeek: mondayOf(now).Equal(monday),
	}
	workday, err := s.svc.GetWorkday(ctx)
	if err != nil {
		return d, err
	}
	// Todo el historial, para las horas de cada solicitud; la semana sale de ahí.
	log, err := s.svc.WorkLog(ctx, time.Time{}, now)
	if err != nil {
		return d, err
	}
	viewer, _ := currentUser(r)
	projects, err := s.svc.VisibleProjects(ctx, viewer.Actor())
	if err != nil {
		return d, err
	}
	names := map[int64]string{}
	for _, p := range projects {
		names[p.ID] = p.Name
		if !p.Archived {
			d.Projects = append(d.Projects, p)
		}
	}

	index := map[string]int{}
	for day := monday; day.Before(end); day = day.AddDate(0, 0, 1) {
		date := day.Format(time.DateOnly)
		index[date] = len(d.Days)
		d.Days = append(d.Days, workDay{Label: weekdaysShort[day.Weekday()] + " " + strconv.Itoa(day.Day()), Date: date, Today: date == d.Today})
		if workday.Days[day.Weekday()] {
			d.Expected += float64(workday.Minutes())
		}
	}
	d.DayTotals = make([]float64, len(d.Days))
	rows := map[int64]*workRow{}
	spent := map[int64]float64{}
	for _, sl := range log {
		if sl.UserID != person.ID {
			continue
		}
		spent[sl.RequestID] += sl.Minutes
		i, ok := index[sl.Day]
		if !ok {
			continue
		}
		row := rows[sl.ProjectID]
		if row == nil {
			row = &workRow{ProjectID: sl.ProjectID, Name: names[sl.ProjectID], Minutes: make([]float64, len(d.Days))}
			rows[sl.ProjectID] = row
		}
		row.Minutes[i] += sl.Minutes
		row.Total += sl.Minutes
		d.DayTotals[i] += sl.Minutes
		d.Total += sl.Minutes
	}
	for _, row := range rows {
		d.Rows = append(d.Rows, *row)
	}
	sort.Slice(d.Rows, func(i, j int) bool { return d.Rows[i].Total > d.Rows[j].Total })

	reqs, err := s.svc.ListRequests(ctx, vault.RequestFilter{AssigneeID: person.ID})
	if err != nil {
		return d, err
	}
	for _, req := range reqs {
		d.Requests = append(d.Requests, workRequest{Request: req, Spent: spent[req.ID]})
	}
	d.Adjustments, err = s.svc.ListAdjustments(ctx, person.ID, monday, end)
	return d, err
}

// parseSignedHours lee una corrección: «2», «-1,5».
func parseSignedHours(raw string) (int64, error) {
	raw = strings.TrimSpace(raw)
	neg := strings.HasPrefix(raw, "-")
	minutes, err := parseHours(strings.TrimPrefix(strings.TrimPrefix(raw, "-"), "+"))
	if neg {
		minutes = -minutes
	}
	return minutes, err
}

func (s *Server) webAddAdjustment(w http.ResponseWriter, r *http.Request) {
	if err := parseForm(w, r); err != nil {
		s.webFail(w, r, err)
		return
	}
	me, _ := currentUser(r)
	userID, week := formID(r, "persona"), r.PostForm.Get("semana")
	if userID == 0 {
		userID = me.ID
	}
	minutes, err := parseSignedHours(r.PostForm.Get("horas"))
	if err == nil {
		err = s.svc.AddAdjustment(r.Context(), webActor(r), userID, formID(r, "project"), r.PostForm.Get("dia"), minutes, r.PostForm.Get("nota"))
	}
	if !s.workResult(w, r, err, userID, week) {
		return
	}
	s.flash(w, "Corrección guardada.")
	http.Redirect(w, r, workHref(me.ID, userID, week), http.StatusSeeOther)
}

func (s *Server) webDeleteAdjustment(w http.ResponseWriter, r *http.Request) {
	if err := parseForm(w, r); err != nil {
		s.webFail(w, r, err)
		return
	}
	me, _ := currentUser(r)
	userID, week := formID(r, "persona"), r.PostForm.Get("semana")
	id, err := pathID(r, "id")
	if err == nil {
		err = s.svc.DeleteAdjustment(r.Context(), webActor(r), id)
	}
	if !s.workResult(w, r, err, userID, week) {
		return
	}
	s.flash(w, "Corrección quitada.")
	http.Redirect(w, r, workHref(me.ID, userID, week), http.StatusSeeOther)
}

// workResult muestra el error de una corrección en la misma página.
func (s *Server) workResult(w http.ResponseWriter, r *http.Request, err error, person int64, week string) bool {
	var re *rules.Error
	switch {
	case err == nil:
		return true
	case errors.As(err, &re):
		s.renderWork(w, r, person, week, statusForCode(re.Code), re.Message)
	default:
		s.webFail(w, r, err)
	}
	return false
}

func workHref(me, person int64, week string) string {
	q := url.Values{}
	if person != 0 && person != me {
		q.Set("persona", strconv.FormatInt(person, 10))
	}
	if week != "" {
		q.Set("semana", week)
	}
	if len(q) == 0 {
		return "/mi-trabajo"
	}
	return "/mi-trabajo?" + q.Encode()
}
