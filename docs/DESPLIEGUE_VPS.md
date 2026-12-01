# Pasar 3D-Vault a tu VPS

Guía personal: este archivo no se sube a git. El código pasa por SSH, sin GitHub.

**Aviso:** la imagen de Docker se probó en local (arranca, entra y entrega la app), pero Compose con Caddy y HTTPS no se ha ejecutado nunca en un VPS. Si algo falla, copia el error completo. La guía asume Ubuntu o Debian y un usuario con `sudo`.

## Antes de empezar: pregúntale al Claude de tu VPS

Pega esto en Claude Code dentro del VPS y copia su respuesta de vuelta:

```text
Voy a instalar en este servidor una aplicación con Docker Compose: un servidor en Go y Caddy como proxy con HTTPS, que necesita los puertos 80 y 443 y guardará archivos 3D de varios GB.

Revisa el servidor y hazme un informe. SOLO LECTURA: no instales, no cambies ni reinicies nada, no abras puertos y no crees archivos. Si un comando necesita sudo y no está disponible, dilo y sigue. No muestres contraseñas, tokens, claves privadas ni el contenido de archivos .env.

Dime:
1. Sistema: distribución y versión, arquitectura, usuario actual y si tiene sudo sin contraseña.
2. Recursos: núcleos de CPU, RAM total y libre, swap, disco total y libre, y en qué partición quedarían /var/lib/docker y /srv.
3. Docker: si están instalados Docker y Docker Compose, sus versiones, y qué contenedores corren (nombre, imagen y puertos, sin variables de entorno).
4. Puertos: qué procesos o contenedores escuchan en 80 y 443, y si hay Nginx, Apache, Caddy o Traefik instalados o activos.
5. Firewall: estado de ufw o nftables, y si se permiten SSH, 80/tcp, 443/tcp y 443/udp. Avísame si puede haber un firewall externo del proveedor, que desde aquí no se ve.
6. Red: IP pública del servidor y salida de "dig +short NOMBRE_DE_DOMINIO" si te doy un dominio. Dominio: [ESCRIBE AQUÍ TU DOMINIO O "todavía no tengo"].
7. Hora: zona horaria configurada y si el reloj está sincronizado.
8. Copias: si hay otro disco montado o un destino de copias de seguridad configurado.

Termina con una lista corta de lo que podría impedir la instalación: poca RAM para compilar (menos de 2 GB), poco disco, puertos ocupados o un firewall. Si no estás seguro de algo, dilo en lugar de suponer.
```

## 1. Apunta el dominio

En tu proveedor de DNS, crea un registro **A** de tu dominio (por ejemplo `3dvault.tuempresa.com`) hacia la IP del VPS, y espera a que se propague.

## 2. Pasa el código, desde tu laptop

```sh
cd ~/dev/3d-vault
git archive main | ssh USUARIO@IP_DEL_VPS 'mkdir -p ~/3d-vault && tar -x -C ~/3d-vault'
```

Solo viajan los archivos del commit: ni tus `.blend`, ni `data/`, ni el `client_secret_*.json`.

## 3. Instala Docker, en el VPS

```sh
ssh USUARIO@IP_DEL_VPS
curl -fsSL https://get.docker.com | sudo sh
```

Si usas `ufw`, abre los puertos, y no bloquees SSH:

```sh
sudo ufw allow OpenSSH
sudo ufw allow 80,443/tcp
sudo ufw allow 443/udp
```

## 4. Configura

```sh
cd ~/3d-vault/deploy
cp .env.example .env
chmod 600 .env
sed -i "s|^SECRET_KEY=.*|SECRET_KEY=$(openssl rand -base64 48)|" .env
sed -i "s|^DOMAIN=.*|DOMAIN=TU_DOMINIO|" .env
sed -i "s|^BACKUP_PATH=.*|BACKUP_PATH=/srv/3d-vault-backup|" .env
sudo mkdir -p /srv/3d-vault-backup
sudo chown 65532:65532 /srv/3d-vault-backup
```

Si quieres las fechas en tu hora local, cambia `TZ` en `.env`, por ejemplo `TZ=America/Santiago`.

Ahora, con `nano .env`, copia los tres valores de Google que tienes en tu laptop en `data/drive.env`: `GOOGLE_DRIVE_OAUTH_CLIENT_ID`, `GOOGLE_DRIVE_OAUTH_CLIENT_SECRET` y `GOOGLE_DRIVE_OAUTH_REDIRECT_URI`. Pásalos a mano, por SSH: no los pegues en chats ni los subas a git.

## 5. Revisa Google Cloud Console (una sola vez)

En el proyecto de Google del `client_secret`:

1. **APIs y servicios → Pantalla de consentimiento de OAuth:** el estado debe ser **En producción**. En **Prueba**, Google corta el acceso a los 7 días y 3D-Vault deja de poder leer y guardar archivos. Pulsa **Publicar aplicación** si hace falta.
2. **Credenciales → el cliente OAuth:** el valor de `GOOGLE_DRIVE_OAUTH_REDIRECT_URI` debe estar en **URI de redireccionamiento autorizados**, igual, con la barra final si la lleva.
3. **Google Drive API** debe estar habilitada.

## 6. Conecta Google Drive (una sola vez)

La cuenta de Google que acepta aquí es la **dueña** de todos los archivos: usa la de la empresa. El servidor no arranca sin este paso.

```sh
cd ~/3d-vault/deploy
sudo docker compose build
sudo docker compose run --rm -it server drive-connect
```

1. Abre la dirección que imprime, entra con la cuenta dueña y acepta. Si Google avisa que la app no está verificada, pulsa **Configuración avanzada → Ir a…**: es tu propia app.
2. Google te lleva a tu dominio con `?code=...` en la barra. La página puede no cargar todavía: no importa. Copia la dirección completa y pégala en la terminal.
3. Imprime dos líneas, `GOOGLE_DRIVE_OAUTH_REFRESH_TOKEN=...` y `GOOGLE_DRIVE_FOLDER_ID=...`. Ponlas en `.env`. Si no había carpeta, crea **3D-Vault** en el Drive de esa cuenta.

El refresh token da acceso a **todo** el Drive de esa cuenta: trátalo como una contraseña. Nunca sale del servidor; ni la app ni el navegador lo reciben.

Comprueba la cuenta:

```sh
sudo docker compose run --rm server drive-check --origin https://TU_DOMINIO
```

Todas las líneas deben empezar con ✓: acceso y espacio libre, subida, SHA-256 y lectura parcial, y que el navegador puede subir desde tu dominio.

## 7. Arranca

```sh
sudo docker compose up -d --build
sudo docker compose ps
```

La primera vez tarda varios minutos porque compila el servidor y la app de Windows. Con 1 GB de RAM o menos puede quedarse sin memoria. Los dos servicios deben quedar activos, y `server` como `healthy`.

La app de Windows que se baja de la web ya viene configurada con `https://TU_DOMINIO` (sale de `DOMAIN` en `.env`).

## 8. Crea tu cuenta de administrador

```sh
sudo docker compose exec -it server 3dvault-server create-admin --username TU_USUARIO --name "Tu nombre"
```

La contraseña debe tener al menos 10 caracteres. Luego entra a `https://TU_DOMINIO`.

## 9. Si ya tenías 3D-Vault con archivos

Solo si vienes de una instalación anterior que guardaba los archivos en trozos en el VPS. Con el servidor detenido:

```sh
sudo docker compose stop server
sudo docker compose run --rm server migrate-drive
sudo docker compose run --rm server check
sudo docker compose up -d server
```

`migrate-drive` sube cada archivo entero a Drive. Si se corta, vuelve a lanzarlo: sigue donde quedó. Cuando `check` no muestre faltantes, la carpeta `chunks` del volumen ya no se usa. No la borres hasta haber probado unos días.

## 10. Crea cuentas y proyectos, en la web

- **Usuarios:** una cuenta por persona. Toda cuenta activa puede bajar e instalar la app.
- **Todos los proyectos:** crea el proyecto.

## 11. Prueba antes de invitar a nadie

En una PC con Windows:

1. Entra a `https://TU_DOMINIO`, abre **Mi repositorio 3D** y pulsa **Descargar 3D-Vault**.
2. Abre el `.exe`. Anota qué avisa Windows (SmartScreen, Control inteligente de aplicaciones, antivirus): es lo que verán los modeladores.
3. Entra con tu usuario, marca el proyecto, copia un `.blend` dentro de su carpeta y súbelo desde **Cambios**.
4. En otra PC, o con otra cuenta, instala la app y comprueba que el archivo baja solo, sin abrir la ventana.

Luego verifica los datos en el VPS:

```sh
cd ~/3d-vault/deploy
sudo docker compose exec server 3dvault-server check
```

## 12. Comprueba las copias de seguridad

Los archivos viven en Google Drive, con su papelera de 30 días. La copia del servidor es **la base de datos**: proyectos, versiones, usuarios y qué archivo de Drive es cada versión. Sin ella, los archivos de Drive siguen ahí pero sin su historia.

El servidor ya hace una copia cada noche en `/srv/3d-vault-backup`, a la hora `BACKUP_HOUR` del `.env` (las 3 por defecto, en tu `TZ`). Haz ahora la primera, a mano:

```sh
sudo docker compose exec -T server 3dvault-server backup --to /backup
```

En **Espacio** verás la última copia correcta y la próxima. Si una falla, ahí aparece el motivo.

Esa copia sigue dentro del VPS. Para que sobreviva si lo pierdes, tráela cada día desde otra máquina (necesitas `rsync` en ambas):

```sh
rsync -a --rsync-path="sudo rsync" USUARIO@IP_DEL_VPS:/srv/3d-vault-backup/ ~/copias-3d-vault/
```

## Qué le das a cada persona

Por un canal privado:

1. El enlace: `https://TU_DOMINIO`
2. Su usuario y su contraseña
3. La guía `docs/3D-Vault-guia-modeladores.pdf`

La app se baja desde la web, con la sesión iniciada: solo la tienen las cuentas que tú creas. Si desactivas una cuenta, su app deja de sincronizar y le pide entrar de nuevo; los archivos que ya están en esa PC no se borran.

**Nunca compartas:** el archivo `.env`, el `client_secret`, el acceso SSH ni tu cuenta de administrador.

## Avísales de esto antes de empezar

Úsenlo como **piloto** las primeras semanas, sin que sea la única copia de su trabajo:

- **Siempre hay que bloquear antes de editar.** Si dos editan a la vez sin bloquear, no se pierde nada (queda una copia `*.conflicto-*`), pero hay que unir los cambios a mano.
- **Windows puede avisar al abrir la app**, porque no lleva firma digital. Si alguien no puede abrirla, que no desactive protecciones: que te avise.
- **Que cada uno cambie su contraseña** al entrar la primera vez, en **Mi cuenta** (su nombre, abajo a la izquierda). Si alguien la olvida, la cambias tú en **Usuarios**.

## Para actualizar más adelante

Repite el paso 2. Tu `.env` se conserva. Después, en el VPS:

```sh
cd ~/3d-vault/deploy && sudo docker compose up -d --build
```

La web se actualiza al recargar. La app **no se actualiza sola**: si cambió, avisa a cada persona que baje `3D-Vault.exe` de nuevo desde **Mi repositorio 3D** y lo abra. Reemplaza la versión anterior sin perder nada.
