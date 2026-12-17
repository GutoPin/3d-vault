# Pasar 3D-Vault a tu VPS

La guía asume Ubuntu o Debian. Si algo falla, copia el error completo.

## Cómo está instalado hoy (producción)

| Qué | Dónde |
|---|---|
| Dominio | `3drepositorio.codeadevelopment.com` |
| Servidor | `187.77.227.177` (`srv2124970`), usuario `root`. **No es `31.97.18.59`**: ese es otro VPS con otras ~40 apps y Traefik en los puertos 80 y 443, y desplegar ahí las rompería |
| Código | `/root/3d-vault`: un clon de GitHub (remoto `git@github-3dvault:GutoPin/3d-vault.git`, con llave de despliegue), en la rama `main` |
| Configuración | `/root/3d-vault/deploy/.env` y `/root/3d-vault/deploy/docker-compose.override.yml`. Los dos solo existen en el VPS y git no los toca |
| Proxy HTTPS | El Caddy del servidor, que ya ocupa 80 y 443, reenvía el dominio a `127.0.0.1:18090`. Por eso el override desactiva el Caddy del proyecto y publica el servidor solo en localhost |
| Datos | Volumen de Docker del proyecto `3d-vault` |
| Copias | `/srv/3d-vault-backup`, cada noche a las 3 (hora de Lima) |

El override de producción es este:

```yaml
# Solo en este VPS: el Caddy del host ya usa 80/443, así que no se levanta el Caddy
# del proyecto y el servidor se publica solo en localhost.
services:
  server:
    ports:
      - "127.0.0.1:18090:8080"
  caddy:
    profiles: ["nunca"]
```

**Producción ya corre la versión con Google Drive** (visto el 2 de diciembre de 2026 desde fuera: la web sirve los mismos archivos que `main`). Desde fuera no se ve si se corrieron `drive-check`, `migrate-drive` y `check`: confírmalo en el VPS con [Pasar producción a Google Drive](#pasar-producción-a-google-drive-una-sola-vez). Cada actualización es [Para actualizar más adelante](#para-actualizar-más-adelante). Los pasos numerados son para instalarlo desde cero en un servidor nuevo.

**Aviso:** la imagen de Docker se probó en local (arranca, entra y entrega la app), y la versión con Google Drive ya corre en producción, pero la instalación desde cero de esta guía no se ha hecho nunca en un VPS. Si algo falla, copia el error completo.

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

## 2. Clona el código, en el VPS

El VPS baja el código de GitHub con una llave de despliegue de solo lectura, así que después se actualiza con `git pull`.

```sh
ssh root@IP_DEL_VPS
ssh-keygen -t ed25519 -f ~/.ssh/3dvault -N '' -C 3dvault-vps
cat ~/.ssh/3dvault.pub
```

Copia esa línea en GitHub → el repositorio → **Settings → Deploy keys → Add deploy key**, sin marcar **Allow write access**. Después, en el VPS:

```sh
printf 'Host github-3dvault\n  HostName github.com\n  IdentityFile ~/.ssh/3dvault\n' >> ~/.ssh/config
git clone git@github-3dvault:GutoPin/3d-vault.git ~/3d-vault
```

Usa siempre `main`: la rama `fase-1` quedó atrás y no tiene la sincronización de carpetas.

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

Revisa `TZ` en `.env`: debe ser la zona horaria del equipo, por ejemplo `TZ=America/Lima`. Con ella se muestran las fechas, se hace la copia nocturna y se cuenta la jornada de **Mi trabajo** (de 9:00 a 18:00). Con `TZ=UTC`, esas horas caen en otro momento del día y las cuentas salen mal.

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

**Si el VPS ya tiene otro proxy en 80 y 443** (Caddy, Nginx o Traefik de otras apps), no levantes el Caddy del proyecto: crea `deploy/docker-compose.override.yml` como el de producción (arriba) y apunta tu proxy a `127.0.0.1:18090`. Docker Compose lee ese archivo solo.

## 8. Crea tu cuenta de administrador

```sh
sudo docker compose exec -it server 3dvault-server create-admin --username TU_USUARIO --name "Tu nombre"
```

La contraseña no tiene mínimo de caracteres. Tras 20 intentos fallidos, esa cuenta queda en espera 2 minutos desde esa conexión. Luego entra a `https://TU_DOMINIO`.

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

- **Usuarios:** una cuenta por persona, con su rol: **modelador**, **desarrollador** (además crea y asigna solicitudes) o **admin**. Toda cuenta activa puede bajar e instalar la app.
- **Todos los proyectos:** crea el proyecto.

## 11. Prueba antes de invitar a nadie

En una PC con Windows:

1. Entra a `https://TU_DOMINIO`, abre **App de escritorio** y pulsa **Descargar 3D-Vault**.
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

Primero sube tus cambios a `main` en GitHub (`git push`). Luego, un solo comando desde tu laptop (pide la contraseña de `root` si no entras con llave SSH):

```sh
cd ~/dev/3d-vault
make deploy
```

En el VPS hace tres cosas, y se detiene si una falla: una copia de seguridad, `git pull` de `main` y la reconstrucción del servidor. El `.env`, el override y los datos no se tocan. Al final muestra el estado: `server` debe quedar `healthy`.

Si no tienes `make` a mano, es lo mismo que correr esto en el VPS:

```sh
cd /root/3d-vault/deploy
docker compose exec -T server 3dvault-server backup --to /backup
git pull --ff-only origin main
docker compose up -d --build
docker compose ps
```

Para otro servidor: `make deploy VPS=usuario@ip`, después de instalarlo con esta guía desde el paso 2.

**Antes de desplegar, comprueba que el `.env` de producción tiene `TZ`** con la zona del equipo (`grep ^TZ= .env` en `~/3d-vault/deploy`). Si falta o dice `UTC`, corrígelo: las horas de **Mi trabajo** se cuentan en esa zona.

**Quien usa la web no tiene que hacer nada:** cada página que abre ya es la nueva.

La app de escritorio **se actualiza sola**: cada hora pregunta si el servidor tiene otro `3D-Vault.exe` y, cuando no está sincronizando, se reemplaza sin abrir la ventana. En **Versiones** se ve qué PC sigue con una vieja. Excepción: las apps bajadas antes del 16 de diciembre de 2026 no saben actualizarse; en esas PCs hay que bajar `3D-Vault.exe` desde **App de escritorio** y abrirlo una última vez. Reemplaza la versión anterior sin perder nada.

Para comprobar qué versión responde, desde cualquier PC:

```sh
curl -s -D - -o /dev/null https://3drepositorio.codeadevelopment.com/healthz | grep -i x-app-version
```

Cambia con cada actualización que toque la web.

## Pasar producción a Google Drive (una sola vez)

Desde esta versión, los archivos se guardan en Google Drive y el servidor **no arranca** sin las variables de Drive. Por eso `make deploy` se detiene si el `.env` no tiene `GOOGLE_DRIVE_OAUTH_REFRESH_TOKEN`. Hazlo así, en el VPS, en un momento sin nadie subiendo. El servidor actual sigue funcionando hasta el paso 4.

1. **Revisa Google Cloud Console** como en el paso 5: pantalla de consentimiento **En producción**, la dirección de retorno registrada y la Google Drive API habilitada.
2. **Copia y baja el código nuevo, sin reiniciar nada:**

   ```sh
   cd /root/3d-vault/deploy
   docker compose exec -T server 3dvault-server backup --to /backup
   git pull --ff-only origin main
   docker compose build
   ```

3. **Conecta Drive.** Con `nano .env`, agrega `GOOGLE_DRIVE_OAUTH_CLIENT_ID`, `GOOGLE_DRIVE_OAUTH_CLIENT_SECRET` y `GOOGLE_DRIVE_OAUTH_REDIRECT_URI` (los tienes en tu laptop, en `data/drive.env`). Después sigue el paso 6 (`drive-connect`, pegar las dos líneas en `.env` y `drive-check --origin https://3drepositorio.codeadevelopment.com`). Todas las líneas deben salir con ✓.
4. **Copia los archivos a Drive** (aquí la web se detiene unos minutos o más, según cuántos GB haya):

   ```sh
   docker compose stop server
   docker compose run --rm server migrate-drive
   docker compose run --rm server check
   docker compose up -d
   docker compose ps
   ```

   `migrate-drive` sube cada archivo entero. Si se corta, vuelve a lanzarlo: sigue donde quedó. `check` no debe mostrar faltantes. Si algo sale mal, `docker compose up -d` con el código anterior no sirve: la base ya está migrada. Restaura la copia del paso 2 (ver `ADMIN.md`, «Restaurar»).
5. **Prueba** como en el paso 11: baja la app desde la web, sube un archivo y bájalo en otra PC.
6. **No borres** la carpeta `chunks` del volumen hasta haber trabajado unos días sin problemas.

Desde entonces, `make deploy` funciona como siempre.

## Arreglo del 19 de noviembre de 2026: carpetas y archivos que faltaban

**Ya no aplica.** Desde el 17 de diciembre de 2026 el navegador no sincroniza: solo la app. Se deja como registro.

**Qué pasaba.** Mi repositorio 3D recuerda, en cada navegador, qué archivos y carpetas había en la última pasada. Si un modelador pulsaba **Cambiar** carpeta, o movía o borraba la carpeta del proyecto en el Explorador, lo que faltaba en la carpeta nueva se tomaba como borrado por él:

- Los archivos quedaban en «Borrado en tu PC: falta confirmar» y no se bajaban. Si luego pulsaba **Subir cambios**, se borraban para todos (quedan en la Papelera).
- Las carpetas **vacías** se borraban del servidor, y desaparecían para todos.

Además, si el VPS se instaló con la rama `fase-1`, no tenía la sincronización de carpetas vacías ni el árbol de carpetas.

**Qué hace ahora.** Si la carpeta del proyecto no es la de la última pasada, lo que falta se baja en vez de darse por borrado, y no se borra ninguna carpeta del servidor. Las PCs que ya estaban en ese estado se reparan solas en su primera pasada con la versión nueva.

**Qué haces tú, una vez:**

1. Actualiza: `make deploy`. Ya se hizo el 19 de noviembre de 2026 (versión `4765056`).
2. Pide a cada modelador que recargue Mi repositorio 3D una vez (F5, o cerrar y abrir la aplicación). Las próximas actualizaciones ya se aplican solas.
3. Recupera lo que se haya borrado por error:
   - **Archivos:** abre cada proyecto → **Papelera** y pulsa **Recuperar**. En **Actividad** ves quién borró qué y cuándo.
   - **Carpetas vacías:** no van a la Papelera. Pregunta qué carpetas faltan y créalas con **Nueva carpeta** en el proyecto. Se crean solas en todas las PCs.
4. Si alguien todavía no ve algo, revisa con esa persona **Carpetas…** en Mi repositorio 3D: puede tenerla desmarcada.
