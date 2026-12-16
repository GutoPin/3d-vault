//go:build !windows

package main

import (
	"context"
	"fmt"
	"os"

	"3d-vault/internal/agent"
)

// install solo hace algo en Windows.
func install(string, bool) (bool, error) { return false, nil }

// canSelfUpdate: fuera de Windows la app no se instala, así que tampoco se actualiza sola.
const canSelfUpdate = false

// openWindow abre la ventana en el navegador. Con -sin-ventana solo muestra la
// dirección, para las pruebas.
func openWindow(url, _ string, noWindow bool) error {
	if noWindow {
		fmt.Println(url)
		return nil
	}
	return agent.OpenURL(url)
}

// runUI espera al cierre. Fuera de Windows no hay icono en la bandeja.
func runUI(ctx context.Context, _ context.CancelFunc, _ *agent.Engine, _ func()) { <-ctx.Done() }

func fatal(err error) {
	fmt.Fprintln(os.Stderr, err)
	os.Exit(1)
}
