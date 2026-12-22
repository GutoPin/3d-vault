package vault

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"3d-vault/internal/rules"
	"3d-vault/internal/whatsapp"
)

// Plantillas aprobadas en Meta (docs/ADMIN.md, «Avisos por WhatsApp»).
const (
	waNotice  = "vault_aviso"       // Hola {{1}}, {{2}}. Ábrelo aquí para ver todo el detalle: {{3}} … (texto exacto en docs/ADMIN.md)
	waReview  = "vault_por_revisar" // Hola {{1}}, {{2}} terminó «{{3}}» y está lista para revisar. Puedes verla aquí: {{4}} … [Aprobar] [Devolver]
	waSummary = "vault_resumen"     // Resumen de 3D-Vault del {{1}}: {{2}} de trabajo, {{3}} versiones subidas, {{4}} solicitudes resueltas y {{5}} atrasadas. Detalle: {{6}} …

	waTries      = 5
	uploadWindow = time.Minute // se esperan más subidas antes de avisar
)

const noticeUpload = "subida"

// waMsg es un mensaje por encolar.
type waMsg struct {
	userID    int64
	kind      string
	template  string // vacío: texto libre en params[0]
	params    []string
	buttons   []string
	requestID int64
	byUser    int64
	sendAfter time.Time
	// withName pone el nombre de la persona como {{1}}.
	withName bool
	// always: aunque la persona apagó los avisos (es la respuesta a algo que escribió).
	always bool
}

// WhatsAppEnabled dice si el servidor tiene WhatsApp configurado.
func (s *Service) WhatsAppEnabled() bool { return s.wa != nil }

func (s *Service) link(path string) string { return s.publicURL + path }

// queueWhatsApp deja un mensaje en la bandeja de salida, en la transacción del
// aviso: si la transacción se deshace, el mensaje también.
func (s *Service) queueWhatsApp(ctx context.Context, tx *sql.Tx, m waMsg) error {
	if s.wa == nil {
		return nil
	}
	var (
		phone, name string
		on, active  bool
	)
	err := tx.QueryRowContext(ctx, `SELECT phone, display_name, whatsapp, is_active FROM users WHERE id = ?`, m.userID).Scan(&phone, &name, &on, &active)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("leer el teléfono: %w", err)
	}
	if phone == "" || !active || (!on && !m.always) {
		return nil
	}
	if m.withName {
		m.params = append([]string{firstName(name)}, m.params...)
	}
	if m.sendAfter.IsZero() {
		m.sendAfter = s.now()
	}
	params, _ := json.Marshal(m.params)
	buttons, _ := json.Marshal(append([]string{}, m.buttons...))
	_, err = tx.ExecContext(ctx, `
		INSERT INTO whatsapp_out(user_id, kind, template, params, buttons, request_id, by_user, send_after, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		m.userID, m.kind, m.template, string(params), string(buttons), nullableID(m.requestID), nullableID(m.byUser),
		millis(m.sendAfter), millis(s.now()))
	if err != nil {
		return fmt.Errorf("encolar WhatsApp: %w", err)
	}
	return nil
}

func firstName(name string) string {
	if f := strings.Fields(name); len(f) > 0 {
		return f[0]
	}
	return name
}

func clipText(s string, max int) string {
	s = strings.Join(strings.Fields(s), " ")
	if utf8.RuneCountInString(s) <= max {
		return s
	}
	return string([]rune(s)[:max-1]) + "…"
}

// noticeWhatsApp encola el WhatsApp de un aviso de la campana.
func (s *Service) noticeWhatsApp(ctx context.Context, tx *sql.Tx, userID, by int64, kind string, noteID, requestID int64, text string) error {
	if s.wa == nil || kind == noticeUnlock {
		return nil
	}
	byName, err := loadUserName(ctx, tx, by)
	if err != nil {
		return err
	}
	if requestID == 0 {
		what := "te mencionó en una nota"
		if noteID == 0 {
			what = text
		}
		return s.queueWhatsApp(ctx, tx, waMsg{userID: userID, kind: kind, template: waNotice, withName: true, byUser: by,
			params: []string{byName + " " + what, s.link("/avisos")}})
	}
	var title, assignee string
	if err := tx.QueryRowContext(ctx, `SELECT r.title, coalesce(a.display_name, '') FROM requests r LEFT JOIN users a ON a.id = r.assignee_id WHERE r.id = ?`,
		requestID).Scan(&title, &assignee); err != nil {
		return fmt.Errorf("leer la solicitud: %w", err)
	}
	link := s.link("/solicitudes/" + strconv.FormatInt(requestID, 10))
	m := waMsg{userID: userID, kind: kind, template: waNotice, withName: true, requestID: requestID, byUser: by}
	switch kind {
	case noticeRequestReview:
		m.template = waReview
		m.params = []string{byName, title, link}
		m.buttons = []string{RequestResolve + ":" + strconv.FormatInt(requestID, 10), RequestReopen + ":" + strconv.FormatInt(requestID, 10)}
		return s.queueWhatsApp(ctx, tx, m)
	case noticeRequestChanged:
		m.params = []string{fmt.Sprintf("en la solicitud «%s», %s", title, strings.TrimSuffix(text, ".")), link}
	default:
		sentence := fmt.Sprintf("%s %s la solicitud «%s»", byName, text, title)
		// Lo último que escribió, para leerlo sin abrir la web.
		var body string
		err := tx.QueryRowContext(ctx, `SELECT body FROM request_comments WHERE request_id = ? AND user_id = ? ORDER BY id DESC LIMIT 1`,
			requestID, by).Scan(&body)
		if err == nil && !strings.HasPrefix(body, eventMark) && (kind == noticeRequestComment || kind == noticeRequestMention) {
			sentence += ": «" + clipText(body, 300) + "»"
		}
		m.params = []string{sentence, link}
	}
	return s.queueWhatsApp(ctx, tx, m)
}

// noticeUploadTo avisa a quien pidió la solicitud abierta cuya carpeta contiene
// el archivo. Las subidas seguidas de la misma persona se juntan en un aviso.
func (s *Service) noticeUploadTo(ctx context.Context, tx *sql.Tx, actor rules.Actor, asset Asset, number int64, actorName string) error {
	rows, err := tx.QueryContext(ctx, `SELECT id, created_by, folder, title FROM requests WHERE project_id = ? AND status <> ?`, asset.ProjectID, RequestResolved)
	if err != nil {
		return fmt.Errorf("buscar la solicitud: %w", err)
	}
	var (
		best             Request
		found            bool
		lowerPath        = strings.ToLower(asset.Path)
		reqID, requester int64
		folder, title    string
	)
	for rows.Next() {
		if err := rows.Scan(&reqID, &requester, &folder, &title); err != nil {
			rows.Close()
			return err
		}
		if folder != "" && !strings.HasPrefix(lowerPath, strings.ToLower(folder)+"/") {
			continue
		}
		if !found || len(folder) > len(best.Folder) {
			best, found = Request{ID: reqID, CreatedBy: requester, Folder: folder, Title: title}, true
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	if !found || best.CreatedBy == actor.UserID {
		return nil
	}
	if a, err := userAccess(ctx, tx, best.CreatedBy, asset.ProjectID); err != nil || !a.CanRead() {
		return err
	}

	// Campana: se suma al aviso sin leer de los últimos 30 minutos.
	now := s.now()
	n := 1
	var (
		noticeID int64
		old      string
	)
	err = tx.QueryRowContext(ctx, `SELECT id, text FROM notices WHERE user_id = ? AND kind = ? AND by_user = ? AND request_id = ? AND seen_at IS NULL AND created_at >= ?
		ORDER BY id DESC LIMIT 1`, best.CreatedBy, noticeUpload, actor.UserID, best.ID, millis(now.Add(-30*time.Minute))).Scan(&noticeID, &old)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("leer avisos: %w", err)
	}
	what := fmt.Sprintf("subió %s (v%d) para", asset.Path, number)
	if noticeID != 0 {
		n = 2
		var prev int
		if _, err := fmt.Sscanf(old, "subió %d archivos para", &prev); err == nil {
			n = prev + 1
		}
		what = fmt.Sprintf("subió %d archivos para", n)
		if _, err := tx.ExecContext(ctx, `UPDATE notices SET text = ?, created_at = ? WHERE id = ?`, what, millis(now), noticeID); err != nil {
			return err
		}
	} else if _, err := tx.ExecContext(ctx, `INSERT INTO notices(user_id, kind, by_user, request_id, asset_id, text, created_at) VALUES (?, ?, ?, ?, ?, ?, ?)`,
		best.CreatedBy, noticeUpload, actor.UserID, best.ID, asset.ID, what, millis(now)); err != nil {
		return fmt.Errorf("guardar el aviso: %w", err)
	}

	if s.wa == nil {
		return nil
	}
	sentence := fmt.Sprintf("%s %s la solicitud «%s»", actorName, what, best.Title)
	link := s.link("/solicitudes/" + strconv.FormatInt(best.ID, 10))
	var outID int64
	err = tx.QueryRowContext(ctx, `SELECT id FROM whatsapp_out WHERE user_id = ? AND kind = ? AND by_user = ? AND request_id = ? AND state = 'pendiente' ORDER BY id DESC LIMIT 1`,
		best.CreatedBy, noticeUpload, actor.UserID, best.ID).Scan(&outID)
	if errors.Is(err, sql.ErrNoRows) {
		return s.queueWhatsApp(ctx, tx, waMsg{userID: best.CreatedBy, kind: noticeUpload, template: waNotice, withName: true,
			params: []string{sentence, link}, requestID: best.ID, byUser: actor.UserID, sendAfter: now.Add(uploadWindow)})
	}
	if err != nil {
		return err
	}
	var name string
	if err := tx.QueryRowContext(ctx, `SELECT display_name FROM users WHERE id = ?`, best.CreatedBy).Scan(&name); err != nil {
		return err
	}
	params, _ := json.Marshal([]string{firstName(name), sentence, link})
	_, err = tx.ExecContext(ctx, `UPDATE whatsapp_out SET params = ?, count = ?, send_after = ? WHERE id = ?`,
		string(params), n, millis(now.Add(uploadWindow)), outID)
	return err
}

// ---------- envío ----------

func (s *Service) runWhatsApp(ctx context.Context) {
	tick := time.NewTicker(5 * time.Second)
	defer tick.Stop()
	for {
		if err := s.scheduleWhatsApp(ctx); err != nil && ctx.Err() == nil {
			slog.Warn("WhatsApp: programar avisos", "error", err)
		}
		if err := s.sendDueWhatsApp(ctx); err != nil && ctx.Err() == nil {
			slog.Warn("WhatsApp: enviar", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

// sendDueWhatsApp envía lo que toca. Lo que falla por la red o por Meta se
// reintenta con espera creciente; lo que Meta rechaza queda con su error.
func (s *Service) sendDueWhatsApp(ctx context.Context) error {
	type due struct {
		id              int64
		phone, template string
		params, buttons string
		tries           int
	}
	var list []due
	err := s.db.ReadTx(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `
			SELECT o.id, u.phone, o.template, o.params, o.buttons, o.tries FROM whatsapp_out o JOIN users u ON u.id = o.user_id
			WHERE o.state = 'pendiente' AND o.send_after <= ? ORDER BY o.id LIMIT 20`, millis(s.now()))
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var d due
			if err := rows.Scan(&d.id, &d.phone, &d.template, &d.params, &d.buttons, &d.tries); err != nil {
				return err
			}
			list = append(list, d)
		}
		return rows.Err()
	})
	if err != nil {
		return fmt.Errorf("leer la bandeja: %w", err)
	}
	for _, d := range list {
		var params, buttons []string
		_ = json.Unmarshal([]byte(d.params), &params)
		_ = json.Unmarshal([]byte(d.buttons), &buttons)
		to := whatsapp.Number(d.phone)
		var waID string
		if d.template == "" {
			waID, err = s.wa.SendText(ctx, to, strings.Join(params, " "))
		} else {
			waID, err = s.wa.SendTemplate(ctx, to, d.template, params, buttons)
		}
		if ctx.Err() != nil {
			return nil
		}
		now := s.now()
		werr := s.db.WriteTx(ctx, func(tx *sql.Tx) error {
			switch {
			case err == nil:
				_, e := tx.ExecContext(ctx, `UPDATE whatsapp_out SET state = 'enviado', wa_id = ?, sent_at = ?, error = '' WHERE id = ?`, waID, millis(now), d.id)
				return e
			case whatsapp.Temporary(err) && d.tries+1 < waTries:
				wait := time.Duration((d.tries+1)*(d.tries+1)) * 30 * time.Second
				_, e := tx.ExecContext(ctx, `UPDATE whatsapp_out SET tries = tries + 1, send_after = ?, error = ? WHERE id = ?`, millis(now.Add(wait)), err.Error(), d.id)
				return e
			default:
				slog.Warn("WhatsApp: no se pudo enviar", "id", d.id, "error", err)
				_, e := tx.ExecContext(ctx, `UPDATE whatsapp_out SET state = 'error', tries = tries + 1, error = ? WHERE id = ?`, err.Error(), d.id)
				return e
			}
		})
		if werr != nil {
			return werr
		}
	}
	return nil
}

// ---------- programados ----------

// scheduleWhatsApp encola, una vez por día laborable, el recordatorio de lo que
// vence (al empezar la jornada) y el resumen para los admins (al terminarla).
func (s *Service) scheduleWhatsApp(ctx context.Context) error {
	now := s.now()
	wd, err := s.GetWorkday(ctx)
	if err != nil {
		return err
	}
	if !wd.Days[now.Weekday()] {
		return nil
	}
	minute := now.Hour()*60 + now.Minute()
	today := now.Format(time.DateOnly)
	dayStart := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	if minute >= wd.Start && !s.doneToday(ctx, "wa_recordatorio", today) {
		reqs, err := s.ListRequests(ctx, RequestFilter{All: true})
		if err != nil {
			return err
		}
		tomorrowEnd := dayStart.AddDate(0, 0, 2)
		var msgs []waMsg
		for _, r := range reqs {
			if r.AssigneeID == 0 || r.DueAt.IsZero() || !r.DueAt.Before(tomorrowEnd) {
				continue
			}
			when := "vence mañana"
			switch {
			case r.DueAt.Before(dayStart):
				when = "venció el " + r.DueAt.Format("02/01")
			case r.DueAt.Before(dayStart.AddDate(0, 0, 1)):
				when = "vence hoy"
			}
			msgs = append(msgs, waMsg{userID: r.AssigneeID, kind: "recordatorio", template: waNotice, withName: true, requestID: r.ID,
				params: []string{fmt.Sprintf("tu solicitud «%s» %s y va en %d %%", r.Title, when, r.Progress), s.link("/solicitudes/" + strconv.FormatInt(r.ID, 10))}})
		}
		if err := s.queueOnce(ctx, "wa_recordatorio", today, msgs); err != nil {
			return err
		}
	}
	if minute >= wd.End && !s.doneToday(ctx, "wa_resumen", today) {
		work, err := s.WorkLog(ctx, dayStart, now)
		if err != nil {
			return err
		}
		var minutes float64
		for _, w := range work {
			minutes += w.Minutes
		}
		uploads, err := s.Uploads(ctx, dayStart, now)
		if err != nil {
			return err
		}
		reqs, err := s.ListRequests(ctx, RequestFilter{Status: "todas", All: true})
		if err != nil {
			return err
		}
		resolved, late := 0, 0
		for _, r := range reqs {
			if !r.ResolvedAt.IsZero() && !r.ResolvedAt.Before(dayStart) {
				resolved++
			}
			if r.Late(now) {
				late++
			}
		}
		params := []string{now.Format("02/01"), hoursText(int64(minutes + 0.5)), strconv.Itoa(len(uploads)), strconv.Itoa(resolved), strconv.Itoa(late), s.link("/panel")}
		var admins []int64
		err = s.db.ReadTx(ctx, func(tx *sql.Tx) error {
			rows, err := tx.QueryContext(ctx, `SELECT id FROM users WHERE role = ? AND is_active = 1`, RoleAdmin)
			if err != nil {
				return err
			}
			defer rows.Close()
			for rows.Next() {
				var id int64
				if err := rows.Scan(&id); err != nil {
					return err
				}
				admins = append(admins, id)
			}
			return rows.Err()
		})
		if err != nil {
			return err
		}
		var msgs []waMsg
		for _, id := range admins {
			msgs = append(msgs, waMsg{userID: id, kind: "resumen", template: waSummary, params: params})
		}
		return s.queueOnce(ctx, "wa_resumen", today, msgs)
	}
	return nil
}

func (s *Service) doneToday(ctx context.Context, key, today string) bool {
	var v string
	_ = s.db.ReadTx(ctx, func(tx *sql.Tx) error {
		v, _ = readMeta(ctx, tx, key)
		return nil
	})
	return v == today
}

// queueOnce encola msgs y anota el día en meta, en la misma transacción.
func (s *Service) queueOnce(ctx context.Context, key, today string, msgs []waMsg) error {
	return s.db.WriteTx(ctx, func(tx *sql.Tx) error {
		if v, _ := readMeta(ctx, tx, key); v == today {
			return nil
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO meta(key, value) VALUES (?, ?) ON CONFLICT(key) DO UPDATE SET value = excluded.value`, key, today); err != nil {
			return err
		}
		for _, m := range msgs {
			if err := s.queueWhatsApp(ctx, tx, m); err != nil {
				return err
			}
		}
		return nil
	})
}

// hoursText escribe minutos como «1,5 h».
func hoursText(minutes int64) string {
	h := strconv.FormatFloat(float64(minutes)/60, 'f', 1, 64)
	h = strings.TrimSuffix(strings.Replace(h, ".", ",", 1), ",0")
	return h + " h"
}

// ---------- entrantes ----------

// WhatsAppStatus anota lo que Meta cuenta de un mensaje enviado. ours dice si
// el mensaje era de 3D-Vault: el número lo comparte otra app (ver el webhook).
func (s *Service) WhatsAppStatus(ctx context.Context, st whatsapp.Status) (ours bool, err error) {
	rank := map[string]int{"pendiente": 0, "enviado": 1, "entregado": 2, "leido": 3, "error": 4}
	state := map[string]string{"sent": "enviado", "delivered": "entregado", "read": "leido", "failed": "error"}[st.Status]
	if st.ID == "" {
		return false, nil
	}
	errText := ""
	for _, e := range st.Errors {
		errText = strings.TrimSpace(fmt.Sprintf("%s %s (código %d)", e.Title, e.Message, e.Code))
	}
	err = s.db.WriteTx(ctx, func(tx *sql.Tx) error {
		var cur string
		err := tx.QueryRowContext(ctx, `SELECT state FROM whatsapp_out WHERE wa_id = ?`, st.ID).Scan(&cur)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		ours = true
		if state == "" || rank[state] <= rank[cur] {
			return nil
		}
		_, err = tx.ExecContext(ctx, `UPDATE whatsapp_out SET state = ?, error = ? WHERE wa_id = ?`, state, errText, st.ID)
		return err
	})
	return ours, err
}

// WhatsAppIncoming atiende una respuesta a un aviso de 3D-Vault: un botón
// (aprobar o devolver) o un texto, que va a la solicitud del aviso. Lo hace como
// esa persona, con sus permisos de siempre. Lo que no responde a un aviso de
// 3D-Vault no es suyo (ours = false): el número lo comparte otra app.
func (s *Service) WhatsAppIncoming(ctx context.Context, m whatsapp.Incoming, alone bool) (ours bool, err error) {
	if m.ID == "" || m.From == "" {
		return false, nil
	}
	var reqID int64
	if m.Context.ID != "" {
		err = s.db.ReadTx(ctx, func(tx *sql.Tx) error {
			return tx.QueryRowContext(ctx, `SELECT coalesce(request_id, 0) FROM whatsapp_out WHERE wa_id = ?`, m.Context.ID).Scan(&reqID)
		})
		switch {
		case errors.Is(err, sql.ErrNoRows):
			m.Context.ID = ""
		case err != nil:
			return false, err
		}
	}
	// Un mensaje suelto es de la otra app del número, salvo que no haya otra (alone).
	if m.Context.ID == "" && !alone {
		return false, nil
	}
	var fresh bool
	err = s.db.WriteTx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO whatsapp_in(wa_id, created_at) VALUES (?, ?)`, m.ID, millis(s.now()))
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		fresh = n == 1
		return err
	})
	if err != nil || !fresh {
		return true, err
	}
	user, ok, err := s.userByWhatsApp(ctx, m.From)
	if err != nil || !ok {
		if err == nil {
			slog.Info("WhatsApp: respuesta de un número que no es de nadie", "de", m.From)
		}
		return true, err
	}
	actor := user.Actor()
	actor.ClientID, actor.ClientName = "whatsapp", "WhatsApp"

	var reply string
	switch {
	case m.Type == "button":
		action, rawID, _ := strings.Cut(m.Button.Payload, ":")
		id, _ := strconv.ParseInt(rawID, 10, 64)
		if (action != RequestResolve && action != RequestReopen) || id == 0 {
			reply = "No entendí ese botón. Ábrelo en 3D-Vault."
			break
		}
		r, err := s.ChangeRequest(ctx, actor, id, action, 0)
		switch {
		case err != nil:
			reply = "No se pudo: " + userMessage(err)
		case action == RequestResolve:
			reply = fmt.Sprintf("Listo: «%s» quedó resuelta.", r.Title)
		default:
			reply = fmt.Sprintf("Listo: «%s» volvió a %s para que la corrija.", r.Title, orSomeone(r.Assignee))
		}
	case m.Type == "text" && reqID != 0:
		if err := s.CommentRequest(ctx, actor, reqID, m.Text.Body); err != nil {
			reply = "No se pudo escribir en la solicitud: " + userMessage(err)
			break
		}
		r, err := s.GetRequest(ctx, reqID)
		if err != nil {
			return true, err
		}
		reply = fmt.Sprintf("✓ Lo escribí en «%s».", r.Title)
	case m.Type == "text":
		if reply, err = s.whatsAppHelp(ctx, user); err != nil {
			return true, err
		}
	default:
		reply = "Por ahora solo leo texto y los botones. Los archivos se suben con la app de 3D-Vault."
	}
	return true, s.db.WriteTx(ctx, func(tx *sql.Tx) error {
		return s.queueWhatsApp(ctx, tx, waMsg{userID: user.ID, kind: "respuesta", params: []string{reply}, always: true})
	})
}

func orSomeone(name string) string {
	if name == "" {
		return "quien la hace"
	}
	return name
}

func userMessage(err error) string {
	var re *rules.Error
	if errors.As(err, &re) {
		return re.Message
	}
	slog.Warn("WhatsApp: acción", "error", err)
	return "algo falló en el servidor. Inténtalo desde la web."
}

// whatsAppHelp explica cómo responder y lista sus solicitudes abiertas.
func (s *Service) whatsAppHelp(ctx context.Context, u User) (string, error) {
	mine, err := s.ListRequests(ctx, RequestFilter{AssigneeID: u.ID})
	if err != nil {
		return "", err
	}
	asked, err := s.ListRequests(ctx, RequestFilter{CreatedBy: u.ID})
	if err != nil {
		return "", err
	}
	var b strings.Builder
	b.WriteString("Hola " + firstName(u.DisplayName) + ". Para escribir en una solicitud, responde (desliza a la derecha) sobre el aviso de esa solicitud.")
	seen := map[int64]bool{}
	n := 0
	for _, r := range append(mine, asked...) {
		if seen[r.ID] || n == 5 {
			continue
		}
		seen[r.ID] = true
		if n == 0 {
			b.WriteString("\n\nTus solicitudes abiertas:")
		}
		n++
		fmt.Fprintf(&b, "\n• %s (%s, %d %%): %s", r.Title, RequestStatusLabel(r.Status), r.Progress, s.link("/solicitudes/"+strconv.FormatInt(r.ID, 10)))
	}
	return b.String(), nil
}

func (s *Service) userByWhatsApp(ctx context.Context, from string) (User, bool, error) {
	var found User
	ok := false
	err := s.db.ReadTx(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT `+userColumns+` FROM users WHERE is_active = 1 AND phone <> ''`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			u, err := scanUser(rows)
			if err != nil {
				return err
			}
			if whatsapp.Number(u.Phone) == from {
				found, ok = u, true
				return nil
			}
		}
		return rows.Err()
	})
	return found, ok, err
}

// ---------- perfil y panel ----------

// WhatsAppTest le manda a la persona un mensaje de prueba.
func (s *Service) WhatsAppTest(ctx context.Context, userID int64) error {
	if s.wa == nil {
		return invalidInput("WhatsApp no está configurado en el servidor.")
	}
	return s.db.WriteTx(ctx, func(tx *sql.Tx) error {
		var phone string
		if err := tx.QueryRowContext(ctx, `SELECT phone FROM users WHERE id = ?`, userID).Scan(&phone); err != nil {
			return err
		}
		if phone == "" {
			return invalidInput("Primero guarda tu teléfono.")
		}
		return s.queueWhatsApp(ctx, tx, waMsg{userID: userID, kind: "prueba", template: waNotice, withName: true, always: true,
			params: []string{"este es un mensaje de prueba de 3D-Vault: aquí te llegarán tus solicitudes y avisos", s.link("/avisos")}})
	})
}

// WhatsAppState es el último envío a una persona.
type WhatsAppState struct {
	State string
	Error string
	At    time.Time
}

// WhatsAppLast devuelve el último envío a cada persona.
func (s *Service) WhatsAppLast(ctx context.Context) (map[int64]WhatsAppState, error) {
	out := map[int64]WhatsAppState{}
	err := s.db.ReadTx(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `
			SELECT o.user_id, o.state, o.error, o.created_at FROM whatsapp_out o
			WHERE o.id = (SELECT max(id) FROM whatsapp_out WHERE user_id = o.user_id)`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var (
				id int64
				st WhatsAppState
				at int64
			)
			if err := rows.Scan(&id, &st.State, &st.Error, &at); err != nil {
				return err
			}
			st.At = fromMillis(at)
			out[id] = st
		}
		return rows.Err()
	})
	return out, err
}

// WhatsAppCounts cuenta los mensajes creados desde since: enviados y con error.
func (s *Service) WhatsAppCounts(ctx context.Context, since time.Time) (sent, failed int, err error) {
	err = s.db.ReadTx(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `
			SELECT coalesce(sum(state IN ('enviado', 'entregado', 'leido')), 0), coalesce(sum(state = 'error'), 0)
			FROM whatsapp_out WHERE created_at >= ?`, millis(since)).Scan(&sent, &failed)
	})
	return sent, failed, err
}
