package desktop

import "embed"

// uiFiles es la ventana: una página que lee el estado y llama a la API local.
//
//go:embed ui
var uiFiles embed.FS
