package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"3d-vault/internal/drive"
)

// driveFromEnv arma el cliente de Drive con las variables de MMM. Sin refresh
// token devuelve nil: falta conectar la cuenta con drive-connect.
func driveFromEnv() (*drive.Client, string, error) {
	c := &drive.Client{
		ClientID:     os.Getenv("GOOGLE_DRIVE_OAUTH_CLIENT_ID"),
		ClientSecret: os.Getenv("GOOGLE_DRIVE_OAUTH_CLIENT_SECRET"),
		RefreshToken: os.Getenv("GOOGLE_DRIVE_OAUTH_REFRESH_TOKEN"),
		HTTP:         &http.Client{Timeout: 0},
		// Solo para las pruebas de extremo a extremo, contra cmd/drivefake.
		APIBase:  os.Getenv("GOOGLE_DRIVE_API_BASE"),
		TokenURL: os.Getenv("GOOGLE_DRIVE_TOKEN_URL"),
	}
	if c.ClientID == "" || c.ClientSecret == "" {
		return nil, "", errors.New("faltan GOOGLE_DRIVE_OAUTH_CLIENT_ID y GOOGLE_DRIVE_OAUTH_CLIENT_SECRET")
	}
	if c.RefreshToken == "" {
		return nil, "", errors.New("falta GOOGLE_DRIVE_OAUTH_REFRESH_TOKEN: ejecuta 3dvault-server drive-connect")
	}
	folder := os.Getenv("GOOGLE_DRIVE_FOLDER_ID")
	if folder == "" {
		return nil, "", errors.New("falta GOOGLE_DRIVE_FOLDER_ID: ejecuta 3dvault-server drive-connect")
	}
	return c, folder, nil
}

// driveConnect pide el consentimiento de la cuenta dueña e imprime las líneas
// para el .env. Google vuelve a GOOGLE_DRIVE_OAUTH_REDIRECT_URI con ?code= en la
// barra de direcciones; basta con pegar esa dirección aquí.
func driveConnect(ctx context.Context) error {
	c := &drive.Client{ClientID: os.Getenv("GOOGLE_DRIVE_OAUTH_CLIENT_ID"), ClientSecret: os.Getenv("GOOGLE_DRIVE_OAUTH_CLIENT_SECRET")}
	redirect := os.Getenv("GOOGLE_DRIVE_OAUTH_REDIRECT_URI")
	if c.ClientID == "" || c.ClientSecret == "" || redirect == "" {
		return errors.New("faltan GOOGLE_DRIVE_OAUTH_CLIENT_ID, _CLIENT_SECRET y _REDIRECT_URI")
	}
	state := rand.Text()
	fmt.Printf("1. Abre esta dirección con la cuenta de Google dueña del Drive y acepta:\n\n%s\n\n", drive.AuthURL(c.ClientID, redirect, state))
	fmt.Print("2. Google te lleva a otra página. Copia la dirección completa de la barra y pégala aquí:\n> ")
	line, err := bufio.NewReader(os.Stdin).ReadString('\n')
	if err != nil {
		return err
	}
	back, err := url.Parse(strings.TrimSpace(line))
	if err != nil {
		return err
	}
	q := back.Query()
	if e := q.Get("error"); e != "" {
		return fmt.Errorf("Google respondió %q", e)
	}
	if q.Get("state") != state {
		return errors.New("la dirección no corresponde a esta conexión (state distinto)")
	}
	refresh, err := c.Exchange(ctx, redirect, q.Get("code"))
	if err != nil {
		return err
	}
	c.RefreshToken = refresh
	folder := os.Getenv("GOOGLE_DRIVE_FOLDER_ID")
	if folder == "" {
		if folder, err = c.CreateFolder(ctx, "3D-Vault"); err != nil {
			return fmt.Errorf("crear la carpeta 3D-Vault: %w", err)
		}
	}
	fmt.Printf("\n3. Agrega esto al .env y reinicia el servidor:\n\nGOOGLE_DRIVE_OAUTH_REFRESH_TOKEN=%s\nGOOGLE_DRIVE_FOLDER_ID=%s\n", refresh, folder)
	return nil
}

// driveCheck comprueba lo que 3D-Vault necesita de la cuenta: acceso, espacio,
// subir a una sesión sin token, el SHA-256 de Google, leer con Range y que un
// navegador de origin pueda subir.
func driveCheck(ctx context.Context, origin string) error {
	c, folder, err := driveFromEnv()
	if err != nil {
		return err
	}
	ok := func(format string, args ...any) { fmt.Printf("✓ "+format+"\n", args...) }

	q, err := c.Quota(ctx)
	if err != nil {
		return fmt.Errorf("acceso a Drive: %w", err)
	}
	if q.Limit == 0 {
		ok("Acceso. Espacio usado %s, sin límite", gib(q.Usage))
	} else {
		ok("Acceso. Espacio usado %s de %s (libre %s)", gib(q.Usage), gib(q.Limit), gib(q.Limit-q.Usage))
	}

	data := make([]byte, 300<<10)
	_, _ = rand.Read(data)
	sum := sha256.Sum256(data)
	want := hex.EncodeToString(sum[:])
	session, err := c.CreateUploadSession(ctx, folder, "prueba-3dvault.bin", int64(len(data)), map[string]string{"sha256": want}, origin)
	if err != nil {
		return fmt.Errorf("crear la sesión de subida: %w", err)
	}
	if err := checkCORS(ctx, session, origin); err != nil {
		fmt.Printf("✗ Subir desde el navegador: %v\n", err)
	} else {
		ok("Un navegador en %s puede subir a la sesión", origin)
	}
	start := time.Now()
	f, err := drive.Upload(ctx, &http.Client{}, session, bytes.NewReader(data), int64(len(data)), nil)
	if err != nil {
		return fmt.Errorf("subir sin token a la sesión: %w", err)
	}
	defer c.Trash(context.WithoutCancel(ctx), f.ID)
	ok("Subida sin token a la sesión (%s)", time.Since(start).Round(time.Millisecond))

	meta, err := c.Get(ctx, f.ID)
	if err != nil {
		return err
	}
	if meta.SHA256Checksum != want || meta.Size != int64(len(data)) || len(meta.Parents) == 0 || meta.Parents[0] != folder {
		return fmt.Errorf("los metadatos no coinciden: %+v", meta)
	}
	ok("Google da el SHA-256, el tamaño y la carpeta correctos")

	res, err := c.Open(ctx, f.ID, "bytes=100-199")
	if err != nil {
		return err
	}
	res.Body.Close()
	if res.StatusCode != http.StatusPartialContent {
		return fmt.Errorf("Range respondió %d", res.StatusCode)
	}
	ok("Lectura parcial con Range")
	return nil
}

// checkCORS hace la consulta previa que haría Chrome antes de subir una pieza.
func checkCORS(ctx context.Context, session, origin string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodOptions, session, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Origin", origin)
	req.Header.Set("Access-Control-Request-Method", "PUT")
	req.Header.Set("Access-Control-Request-Headers", "content-range,content-type")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	res.Body.Close()
	allow := res.Header.Get("Access-Control-Allow-Origin")
	if allow != origin && allow != "*" {
		return fmt.Errorf("respuesta %d sin Access-Control-Allow-Origin para %s (%q)", res.StatusCode, origin, allow)
	}
	return nil
}
