package server

import (
	"math"
	"strconv"
	"strings"
	"time"

	"3d-vault/internal/rules"
)

var monthsShort = [...]string{"ene", "feb", "mar", "abr", "may", "jun", "jul", "ago", "sep", "oct", "nov", "dic"}

// parseHours lee horas como las escribe la gente («8», «1,5», «2.25») y las
// devuelve en minutos. Vacío: 0 (sin estimar).
func parseHours(raw string) (int64, error) {
	raw = strings.TrimSpace(strings.Replace(raw, ",", ".", 1))
	if raw == "" {
		return 0, nil
	}
	h, err := strconv.ParseFloat(raw, 64)
	if err != nil || h < 0 || math.IsNaN(h) || math.IsInf(h, 0) {
		return 0, &rules.Error{Code: rules.CodeInvalidInput, Message: "Escribe las horas con un número, por ejemplo 8 o 1,5."}
	}
	return int64(math.Round(h * 60)), nil
}

// parseDay lee una fecha AAAA-MM-DD y la da como el final de ese día en la zona
// del servidor. Vacío: sin fecha.
func parseDay(raw string) (time.Time, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return time.Time{}, nil
	}
	d, err := time.ParseInLocation(time.DateOnly, raw, time.Local)
	if err != nil {
		return time.Time{}, &rules.Error{Code: rules.CodeInvalidInput, Message: "La fecha no es válida."}
	}
	return d.Add(24*time.Hour - time.Second), nil
}

// hours escribe minutos como horas: 90 → «1,5 h», 480 → «8 h».
func hours(minutes int64) string {
	// Menos de una hora va en minutos: «0,1 h» o «0 h» no le dicen nada a nadie.
	if minutes != 0 && minutes > -60 && minutes < 60 {
		return strconv.FormatInt(minutes, 10) + " min"
	}
	h := float64(minutes) / 60
	text := strconv.FormatFloat(math.Round(h*10)/10, 'f', -1, 64)
	return strings.Replace(text, ".", ",", 1) + " h"
}

// hoursInput es el valor de un campo de horas: vacío si no hay estimación.
func hoursInput(minutes int64) string {
	if minutes == 0 {
		return ""
	}
	return strings.TrimSuffix(hours(minutes), " h")
}

// dateInput es el valor de un <input type="date">.
func dateInput(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.Local().Format(time.DateOnly)
}

// shortDate: «20 dic» este año, «20 dic 2027» otro año.
func shortDate(t time.Time) string {
	t = t.Local()
	text := strconv.Itoa(t.Day()) + " " + monthsShort[t.Month()-1]
	if t.Year() != time.Now().Year() {
		text += " " + strconv.Itoa(t.Year())
	}
	return text
}
