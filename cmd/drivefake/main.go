// Comando drivefake arranca el Google Drive falso de las pruebas e imprime su
// dirección, para las pruebas de extremo a extremo (make e2e). No es para producción.
package main

import (
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"3d-vault/internal/drive/drivetest"
)

func main() {
	s := drivetest.New()
	defer s.Close()
	fmt.Println(s.URL)
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, os.Interrupt, syscall.SIGTERM)
	<-stop
}
