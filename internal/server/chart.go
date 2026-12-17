package server

import (
	"fmt"
	"math"
	"strings"
)

// Gráfico de columnas (apiladas si hay varias series) dibujado en el servidor
// como SVG. Lleva leyenda si hay más de una serie, un tooltip nativo por columna
// y la misma información como tabla.

type chartSeries struct {
	Name   string
	Class  string // s1…s6 (colores --c1…--c6) o s-otros
	Values []float64
}

type chartMark struct {
	D     string // path SVG
	Class string
}

type chartColumn struct {
	X, W  float64
	Title string // tooltip: la columna entera
	Marks []chartMark
}

type chartTick struct {
	Y     float64
	Label string
}

type chartLabel struct {
	X     float64
	Label string
}

type columnChart struct {
	Title   string
	W, H    float64
	Base    float64 // y de la línea de base
	Left    float64
	TickX   float64 // donde terminan las etiquetas del eje y
	Columns []chartColumn
	Ticks   []chartTick
	XLabels []chartLabel
	Legend  []chartSeries
	Head    []string
	Rows    [][]string
}

const (
	chartW, chartH        = 640.0, 220.0
	chartLeft, chartRight = 44.0, 8.0
	chartTop, chartBottom = 10.0, 26.0
)

// niceStep redondea hacia arriba a 1, 2 o 5 por una potencia de 10: el paso
// entre las líneas del eje.
func niceStep(v float64) float64 {
	if v <= 0 {
		return 1
	}
	p := math.Pow(10, math.Floor(math.Log10(v)))
	for _, m := range []float64{1, 2, 5, 10} {
		if v <= m*p*1.000001 {
			return m * p
		}
	}
	return 10 * p
}

// roundedTop es un rectángulo con las esquinas de arriba redondeadas.
func roundedTop(x, y, w, h, r float64) string {
	r = math.Min(r, math.Min(w/2, h))
	return fmt.Sprintf("M%.1f %.1fV%.1fQ%.1f %.1f %.1f %.1fH%.1fQ%.1f %.1f %.1f %.1fV%.1fZ",
		x, y+h, y+r, x, y, x+r, y, x+w-r, x+w, y, x+w, y+r, y+h)
}

func rect(x, y, w, h float64) string {
	return fmt.Sprintf("M%.1f %.1fh%.1fv%.1fh%.1fZ", x, y, w, h, -w)
}

// newColumnChart arma el gráfico. labels: una por columna; every: cada cuántas
// columnas se escribe la etiqueta del eje, contando desde la última; minTop: el
// eje llega al menos hasta ahí; format: cómo se escribe un valor.
func newColumnChart(title string, labels []string, series []chartSeries, every int, minTop float64, format func(float64) string) columnChart {
	c := columnChart{Title: title, W: chartW, H: chartH, Base: chartH - chartBottom, Left: chartLeft, TickX: chartLeft - 6}
	if len(series) > 1 {
		c.Legend = series
	}
	totals := make([]float64, len(labels))
	for _, s := range series {
		for i, v := range s.Values {
			totals[i] += v
		}
	}
	top := 0.0
	for _, t := range totals {
		top = math.Max(top, t)
	}
	step := niceStep(math.Max(top, minTop) / 4)
	top = step * math.Max(1, math.Ceil(top/step-1e-9))
	if top < minTop {
		top = step * math.Ceil(minTop/step-1e-9)
	}
	plotH := c.Base - chartTop
	for v := 0.0; v <= top+step/2; v += step {
		c.Ticks = append(c.Ticks, chartTick{Y: c.Base - plotH*v/top, Label: format(v)})
	}
	slot := (chartW - chartLeft - chartRight) / float64(len(labels))
	barW := math.Min(slot*0.62, 36)
	c.Head = []string{""}
	for _, s := range series {
		c.Head = append(c.Head, s.Name)
	}
	if len(series) > 1 {
		c.Head = append(c.Head, "Total")
	}
	for i, label := range labels {
		x := chartLeft + slot*float64(i) + (slot-barW)/2
		col := chartColumn{X: chartLeft + slot*float64(i), W: slot}
		row := []string{label}
		var parts []string
		y := c.Base
		// La última serie con valor lleva la punta redondeada.
		last := -1
		for j, s := range series {
			if s.Values[i] > 0 {
				last = j
			}
		}
		for j, s := range series {
			v := s.Values[i]
			row = append(row, format(v))
			if v <= 0 {
				continue
			}
			parts = append(parts, s.Name+": "+format(v))
			h := plotH * v / top
			gap := 0.0
			if y < c.Base {
				gap = 2 // separación entre segmentos
			}
			segH := math.Max(h-gap, 1)
			segY := y - gap - segH
			d := rect(x, segY, barW, segH)
			if j == last {
				d = roundedTop(x, segY, barW, segH, 4)
			}
			col.Marks = append(col.Marks, chartMark{D: d, Class: s.Class})
			y = segY
		}
		if len(series) > 1 {
			row = append(row, format(totals[i]))
		}
		c.Rows = append(c.Rows, row)
		col.Title = label + ": " + format(totals[i])
		if len(series) > 1 && len(parts) > 0 {
			col.Title += " (" + strings.Join(parts, ", ") + ")"
		}
		c.Columns = append(c.Columns, col)
		if every > 0 && (len(labels)-1-i)%every == 0 {
			c.XLabels = append(c.XLabels, chartLabel{X: chartLeft + slot*float64(i) + slot/2, Label: label})
		}
	}
	return c
}
