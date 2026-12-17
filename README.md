# 3D-Vault

Sistema interno y autohospedado para guardar archivos 3D con historial de versiones, bloqueos y sincronización automática. El contenido vive en Google Drive; el servidor guarda la historia y reparte una app de Windows privada.

- **Especificación:** [`PLAN.md`](PLAN.md)
- **Decisiones y mediciones:** [`docs/DECISIONES.md`](docs/DECISIONES.md)

## Estado

**En piloto: producción (`3drepositorio.codeadevelopment.com`) corre la versión con Drive y los modeladores empiezan a probar la app.** Lo pendiente está en [`docs/DECISIONES.md`](docs/DECISIONES.md), «Estado y pendientes».

- **Almacenamiento:** Google Drive, un archivo entero por versión. Solo el servidor tiene la llave; las PCs suben a una sesión de subida y bajan a través del servidor, con Range.
- **App de escritorio** (`3D-Vault.exe`): es lo único que sincroniza. Se baja de la web con sesión, se instala sola sin permisos de administrador, vive junto al reloj, sincroniza con la ventana cerrada y se actualiza sola. Dentro tiene las solicitudes, los avisos (también como avisos de Windows) y las versiones de cada archivo. Probada con dos PCs en Linux (`make e2e-desktop`) y en un Windows 11 real (subir, recibir, bloquear, actualizar sobre una copia en marcha). Falta en Windows: la primera instalación con un `.exe` bajado del navegador, el arranque al iniciar sesión y Blender.
- **Web:** App de escritorio (bajar la app y el complemento, tus PCs y tus solicitudes), proyectos con subida de archivos, historial, visor 3D, miniaturas, `.zip`, actividad, la barra «Buscar o ir a…», papelera, bloqueos, notas, solicitudes, avisos, Mi trabajo (horas), usuarios y Espacio. El administrador tiene además el Panel y los reportes de todos.
- **Roles:** admin, modelador y desarrollador. Todos trabajan igual con los archivos; admin y desarrollador crean y asignan solicitudes y editan el plan de un proyecto; solo el admin administra.
- **Complemento de Blender** (tecla N → 3D-Vault): bloquear, guardar y subir, actualizar y pedir que lo liberen.

Guías: [`docs/3D-Vault-guia-modeladores.pdf`](docs/3D-Vault-guia-modeladores.pdf) (para repartir; se regenera con `make guia-pdf`), [`docs/GUIA_USUARIO.md`](docs/GUIA_USUARIO.md) para modeladores, [`docs/ADMIN.md`](docs/ADMIN.md) para el administrador y [`docs/DESPLIEGUE_VPS.md`](docs/DESPLIEGUE_VPS.md) para instalar.

## Desplegar

Resumen; el paso a paso está en [`docs/DESPLIEGUE_VPS.md`](docs/DESPLIEGUE_VPS.md).

```sh
cd deploy
cp .env.example .env    # SECRET_KEY, DOMAIN y GOOGLE_DRIVE_OAUTH_*
docker compose build
docker compose run --rm -it server drive-connect   # REFRESH_TOKEN y FOLDER_ID para .env
docker compose up -d
docker compose exec -it server 3dvault-server create-admin --username admin
```

## Probar sin Docker

```sh
make build-server
SECRET_KEY=$(openssl rand -base64 32) DATA_DIR=./data LISTEN_ADDR=127.0.0.1:8080 \
  INSECURE_COOKIES=true ./bin/3dvault-server serve
```

## Medir dos guardados de un archivo

Requiere Go 1.27.

```sh
make build-measure
./bin/cdcmeasure guardado-1.blend guardado-2.blend
```

## Desarrollo

```sh
make check                              # go vet y tests, con 2 núcleos y prioridad baja
make test-race PKG=./internal/vault     # detector de carreras: pesado, mejor por paquete
make test-web                           # subida web y barra «Buscar o ir a…», con Node
make e2e-desktop                        # dos apps de escritorio contra un servidor real
make e2e-desktop-lote                   # solo subir y borrar varios a la vez desde Cambios
make build-desktop-windows              # bin/3D-Vault.exe (SERVER=https://... para otro servidor)
make test-blender PY=...                # núcleo del complemento (Python con numpy)
make test-blender-e2e PY=...            # el complemento dentro de Blender (módulo bpy) contra el servidor
```
