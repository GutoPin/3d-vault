package server

import (
	"strconv"
	"testing"
)

func TestColumnChart(t *testing.T) {
	for in, want := range map[float64]float64{0: 1, 3: 5, 7: 10, 12: 20, 24: 25, 0.4: 0.5} {
		if got := niceMax(in); got != want {
			t.Errorf("niceMax(%v) = %v, quiero %v", in, got, want)
		}
	}
	format := func(v float64) string { return strconv.FormatFloat(v, 'f', -1, 64) }
	c := newColumnChart("x", []string{"a", "b"}, []chartSeries{
		{Name: "Ana", Class: "s1", Values: []float64{2, 0}},
		{Name: "Juan", Class: "s2", Values: []float64{3, 0}},
	}, 1, format)
	if len(c.Columns[0].Marks) != 2 || len(c.Columns[1].Marks) != 0 || len(c.Legend) != 2 {
		t.Fatalf("columnas: %+v", c.Columns)
	}
	if c.Columns[0].Title != "a: 5 (Ana: 2, Juan: 3)" || c.Rows[0][3] != "5" {
		t.Fatalf("tooltip %q, fila %v", c.Columns[0].Title, c.Rows[0])
	}
}
