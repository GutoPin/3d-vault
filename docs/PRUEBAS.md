# Cómo probar 3D-Vault

Guía para probarlo a mano antes de dárselo al equipo. Cada prueba dice qué hacer y qué debe pasar. Al final están los errores posibles y las pruebas automáticas.

## Preparación

1. **Servidor local**, en WSL, desde la carpeta del repositorio:

   ```sh
   make build-server build-drivefake
   ./bin/drivefake &          # imprime su dirección, por ejemplo http://127.0.0.1:40123
   DRIVE=http://127.0.0.1:40123
   set -a; . data/.env-local; set +a
   GOOGLE_DRIVE_OAUTH_CLIENT_ID=id GOOGLE_DRIVE_OAUTH_CLIENT_SECRET=s GOOGLE_DRIVE_OAUTH_REFRESH_TOKEN=r \
   GOOGLE_DRIVE_FOLDER_ID=carpeta-3dvault GOOGLE_DRIVE_API_BASE=$DRIVE GOOGLE_DRIVE_TOKEN_URL=$DRIVE/token \
   DATA_DIR=./data LISTEN_ADDR=127.0.0.1:8080 INSECURE_COOKIES=true SESSION_HOURS=168 ./bin/3dvault-server serve
   ```

   El servidor no arranca sin las variables de Drive. Con el Drive falso, los archivos viven en memoria: se pierden al cerrarlo. Para el Drive real, usa `data/drive.env` después de `drive-connect`.

   Si `data/.env-local` no existe, créalo con `echo "SECRET_KEY=$(openssl rand -base64 48)" > data/.env-local`, y crea el admin con `./bin/3dvault-server create-admin --username admin` (con las mismas variables).

2. **Archivos de prueba:** `C:\Users\Augusto\Documents\3D-Vault-archivos-prueba`. Para generarlos de nuevo: `python web/blender/generar_pruebas.py CARPETA`, con el módulo `bpy` (ver "Pruebas automáticas").

3. **Dos PCs:** solo la app sincroniza, así que cada "PC" es una app. **PC A** es la app en Windows (sección 0). **PC B** es otra PC con Windows o, en WSL, una segunda app con sus propios datos: `make build-desktop` y `./bin/3dvault-desktop -datos ./data/pc-b -sin-ventana`, que muestra la dirección de su ventana para abrirla en el navegador. Cada una entra con su usuario.

4. Abre `http://localhost:8080`, entra como `admin` y:
   - En **Usuarios**, crea `ana` con rol **Modelador** y `dev` con rol **Desarrollador**.
   - En **Todos los proyectos**, crea el proyecto `Camiones`.

## 0. App de escritorio (Windows)

La app solo acepta `https://` o `localhost`. Contra el servidor de WSL, activa la red espejada para que Windows llegue a `localhost:8080`: en `%UserProfile%\.wslconfig` pon `[wsl2]` y `networkingMode=mirrored`, y ejecuta `wsl --shutdown`. O prueba contra el VPS ya desplegado, que es lo más fiel.

| Paso | Debe pasar |
|---|---|
| Baja `3D-Vault.exe` desde **App de escritorio** y ábrelo desde Descargas | Anota el aviso de Windows (SmartScreen, Control inteligente de aplicaciones, antivirus). Tras **Ejecutar de todas formas**, se instala sin pedir administrador |
| Mira el Escritorio y el menú Inicio | Acceso directo **3D-Vault** con el icono del cubo |
| Se abre la ventana | Ventana propia de Edge, sin pestañas ni barra de direcciones, con **Entra con tu usuario** |
| Entra (en **Servidor**, `http://localhost:8080` si pruebas en local) y marca un proyecto en **Proyectos** | El proyecto baja a `C:\Users\TU_USUARIO\3D-Vault` |
| Mira **Inicio** y cambia de pestaña mientras baja | Arriba, en todas las pestañas, porcentaje, GB, velocidad y tiempo restante (`42 % · 1,2 GB de 3,0 GB · 8,5 MB/s · quedan 4 min`), que avanzan dentro de un mismo archivo grande |
| Mira **Archivos** | Carpetas como en la web, solo `.blend`. **Bloquear** y **Liberar** en cada fila; la casilla muestra las texturas |
| El reloj de un archivo con varias versiones → **Guardar una copia** de la v1 | Aparece `nombre (v1).blend` junto al archivo; el archivo no cambia |
| **Volver a esta versión** en la v1 | Pregunta, crea una versión nueva con el contenido de la v1 y llega a las demás PCs |
| Marca dos archivos (o **Seleccionar todo**) → **Borrar en 3D-Vault (2)** | Una sola pregunta y un resumen por archivo. Van a la Papelera del proyecto |
| **Proyectos** → **Carpetas** en un proyecto → desmarca una carpeta → **Guardar** | Sus archivos se quitan de la PC salvo los que tienen cambios sin subir; no aparecen en **Cambios** ni como borrados. Al marcarla otra vez vuelven a bajar |
| En **Archivos**, mira la fila del proyecto y la de un archivo | El proyecto dice cuánto pesa y su carpeta (`C:\Users\...\3D-Vault\...`); cada archivo, **modificado** con fecha y quién |
| **Nuevo proyecto** → nombre → **Crear** | Aparece en la web para todos y su carpeta se crea en la PC |
| Borra en la web un proyecto que no uses | Desaparece de **Proyectos** en la app; su carpeta local, si existía, queda igual |
| Cierra la ventana | El cubo sigue junto al reloj. Clic lo vuelve a abrir; clic derecho muestra **Abrir 3D-Vault**, **Abrir la carpeta** y **Cerrar 3D-Vault** |
| Copia un `.blend` en la carpeta del proyecto | **Cambios** lo muestra como **Nuevo**; el cubo se pone naranja |
| Comentario → **Subir 1 archivo** | El aviso confirma; en la web aparece como v1 |
| En otra PC (o en la web) sube una versión nueva, con la ventana de la app cerrada | Llega sola en segundos |
| **Bloquear**, edita en Blender, guarda y sube desde **Cambios** | v2, y el bloqueo se libera si dejaste la casilla |
| **Ajustes → Blender → Generar código** y pégalo en el complemento | **Probar conexión** funciona; lo bloqueado en la app sale como **Bloqueado por ti** en Blender |
| Reinicia Windows | La app arranca sola, sin abrir la ventana |
| Abre otra vez el `.exe` descargado | Reemplaza la copia instalada sin perder la configuración |
| En la web, desactiva la cuenta | La app pide entrar de nuevo; los archivos siguen en la carpeta |

## 1. Primera sincronización

| Paso | Debe pasar |
|---|---|
| PC A: en **Proyectos**, marca `Camiones` → **Guardar** | Se crea la carpeta `Camiones` dentro de la carpeta de 3D-Vault |
| Copia `modelos`, `exportados` y `render` de `3D-Vault-archivos-prueba\proyecto-camiones` dentro de `Camiones` | **Cambios** muestra 6 archivos **Nuevo**, sin `camion.blend1` ni `~bloqueo.tmp` |
| Escribe un comentario y sube los 6 | El aviso dice cuántos se subieron; en la web salen como v1 |
| PC B (usuario `ana`): marca `Camiones` | Bajan los 6 y quedan **Al día** |

## 1b. Elegir carpetas

| Paso | Debe pasar |
|---|---|
| PC B: **Proyectos → Carpetas** en `Camiones` | Cada carpeta con lo que pesa y, abajo, cuánto quedará en la PC |
| Desmarca `render` → **Guardar** | Se quita de PC B. En el servidor y en PC A sigue igual |
| PC A sube un archivo a `render` | No se baja en PC B |
| PC B edita un archivo sin subirlo y desmarca su carpeta | Ese archivo se queda; los demás de la carpeta se quitan de PC B |
| Vuelve a marcar `render` | Se baja otra vez |

## 2. Vistas previas

Abre cada archivo desde **Camiones** en el menú, o con su nombre en la tabla.

| Archivo | Debe pasar |
|---|---|
| `modelos/camion.blend` | Miniatura del camión amarillo y el historial |
| `exportados/camion.glb` | Visor 3D con el camión en color. Arrastrar gira, la rueda acerca y **Encuadrar** vuelve a la vista inicial |
| `exportados/tolva.obj` | Visor 3D, con el aviso de que usa archivos aparte (el `.mtl`) |
| `exportados/rueda.stl` | Visor 3D con la rueda |
| `render/camion_render.png` | La imagen |

## 3. Versión nueva: bloquear, editar, subir

| Paso | Debe pasar |
|---|---|
| PC A: **Archivos** → **Bloquear** en `modelos/camion.blend` | **Lo editas tú**. En PC B, en segundos y sin tocar nada: **Lo edita** con tu nombre, y el archivo queda de solo lectura |
| PC A: copia `para-versiones\camion_v2_mas_detalle.blend` encima de `Camiones\modelos\camion.blend` | **Cambios** lo muestra como **Cambiado** y el cubo se pone naranja |
| Comentario "Más detalle", deja marcado **Liberar los bloqueos al terminar** y sube | v2 en la web y el bloqueo se libera |
| PC B, sin hacer nada | En unos segundos, `camion.blend` pasa a v2. La ficha web muestra la miniatura con faros |

## 4. Bloqueos y conflictos

| Paso | Debe pasar |
|---|---|
| Con `camion.blend` libre, PC B lo cambia sin bloquear. PC A lo bloquea, lo cambia y sube | En PC B, su copia queda como `camion.conflicto-…blend` junto al original, que pasa a la versión de A. **Inicio** lo avisa con **Entendido** |
| PC A bloquea. PC B intenta subir un cambio a ese archivo | No le deja: "Bloqueado por …". No se crea versión |
| PC B, en **Archivos**: **Pedir que lo libere** | En PC A: aviso de Windows en menos de un minuto y, en **Avisos**, el pedido arriba con **Liberar**. Repetirlo antes de 5 minutos da error |
| Admin: **Forzar desbloqueo** en la ficha | Se libera y queda en Actividad |

## 5. Renombrar, borrar, recuperar

| Paso | Debe pasar |
|---|---|
| PC B: renombra en el Explorador `rueda.stl` → `rueda_trasera.stl` | **Cambios**: **Renombrado o movido** |
| **Mover también en 3D-Vault** | La ficha conserva el historial. En PC A, `rueda.stl` pasa a `rueda_trasera.stl` |
| PC B: borra `render\camion_render.png` | **Cambios**: **Borrado en esta PC**. En el servidor y en PC A sigue estando |
| **Recuperar** | Vuelve a la carpeta |
| Bórralo otra vez → **Borrar en 3D-Vault** | Desaparece para todos y queda en la Papelera del proyecto |

## 6. Solicitudes, avisos, horas y panel

| Prueba | Debe pasar |
|---|---|
| Como `ana` (modelador): **Solicitudes** | No hay **Nueva solicitud**. `/solicitudes/nueva` dice que solo un desarrollador o el administrador pueden crearlas |
| Como `dev`: **Nueva solicitud** para `ana`, en `Camiones` carpeta `modelos`, 4 h estimadas y fecha de ayer | A `ana` le llega el aviso en la campana de la web y en la app (**Avisos** y aviso de Windows). La solicitud dice **Atrasada** |
| PC de `ana`, pestaña **Solicitudes**: avance 50 → **Guardar avance** | `dev` ve 50 % en la web |
| `ana`: **Marcar por revisar** | Queda en 100 % y a `dev` le llega un aviso. `ana` no tiene **Resolver** ni **Devolver** |
| `dev`: **Devolver**, y luego `ana` termina y `dev` la marca **Resuelta** | Vuelve a en curso; después, resuelta |
| `ana` bloquea `modelos/camion.blend` un día laborable dentro de la jornada, espera unos minutos y lo libera | **Mi trabajo** muestra esos minutos en `Camiones`, cargados a la solicitud |
| Bloquea dos archivos a la vez durante un rato | El tiempo se reparte entre los dos, sin contar doble |
| **Mi trabajo → Correcciones**: día, proyecto, `1,5` y un motivo | Suma 1,5 h ese día. Con una fecha de mañana, error |
| Admin: **Usuarios** → desactiva a `ana` con un archivo bloqueado | Sus bloqueos se liberan; su app pide entrar de nuevo |
| Admin: **Panel** | KPIs contra la semana pasada, `Camiones` con avance, horas contra estimadas y semáforo, personas, gráficos y últimas subidas. En **Jornada**, cambia la hora de salida: se recalculan también las semanas pasadas |
| **Reportes**: semana y mes, **Bajar CSV**, imprimir | Por persona y por proyecto, con el periodo anterior al lado. Como `ana`, solo lo suyo |
| Arriba, **Ctrl K** (o **/**) → `clave`, `informe`, `camion` | Lleva a **Cambiar contraseña** y a **Reportes**, y encuentra `camion.blend` |
| Proyecto: marca dos archivos → **Descargar .zip**; después **Mover a la papelera** | El .zip trae los dos. Van a la papelera, salvo los bloqueados por otra persona, que el aviso nombra |
| **Papelera**: marca los dos → **Recuperar los marcados** | Vuelven a su carpeta y a las PCs |
| Ficha de un archivo → **Subir nueva versión**, en cualquier navegador | La app de PC A baja la versión nueva |

## 7. Complemento de Blender

| Paso | Debe pasar |
|---|---|
| Web: **App de escritorio → Complemento de Blender** | Se baja el `.zip` del complemento |
| Blender: Editar → Preferencias → Complementos → ⌄ → **Instalar desde el disco** → el `.zip` | Aparece "3D-Vault" activado |
| App de PC A: **Ajustes → Blender → Generar código** → pegar en "Código de conexión" → **Probar conexión** | "Conectado como …". Si dice que no tiene permiso: Preferencias → Sistema → Red → Permitir acceso en línea |
| Abrir `Camiones\modelos\camion.blend` desde la carpeta de PC A, tecla **N** → pestaña **3D-Vault** | `camion.blend`, "Versión 2 · al día" y el estado del bloqueo. Sin botones de revisar, enlazar, arreglar ni versiones |
| Si en PC B hay una versión más nueva o el archivo está bloqueado por B | Al abrirlo, una ventana avisa |
| **Bloquear**, mover un objeto, **Guardar y subir** | Pide el comentario, guarda y sube. La app de PC A lo muestra como suyo (misma PC) y PC B recibe la versión |
| Guardar (Ctrl+S) sin tener el bloqueo | Aviso: "guardaste sin bloquear" |
| Con una versión más nueva en el servidor: **Actualizar a vN** | Baja la versión y la abre. Si tenías cambios propios, antes guarda la copia `*.conflicto-*` |
| Con el archivo bloqueado por otro: **Pedir que lo libere** | Le llega el aviso en su app (**Avisos** y aviso de Windows) y en la campana de la web |
| Con el archivo abierto en Blender, subir una versión desde la otra PC y esperar medio minuto | Ventana en Blender: "… subió la vN de este archivo" |
| Bloquear en la app con el archivo abierto en Blender | El panel lo muestra solo en medio minuto |

## 8. Carpetas y archivos enlazados

| Paso | Debe pasar |
|---|---|
| En la página de `Camiones`, **Elegir una carpeta** → una carpeta con una escena, `texturas/` y `maestros/` | Resumen con los archivos nuevos y los temporales que se omiten (`.blend1`). Al subir, aparecen con sus subcarpetas |
| Repetirlo tras cambiar una textura | El resumen dice que ya existen; la textura cambiada queda en v2 y el resto "sin cambios" |
| Arrastrar una carpeta desde el Explorador sobre la página del proyecto | Igual que elegirla. **Agregar aquí** en una carpeta de la lista la pone como destino |
| En Blender: maestro `maestros/camion.blend` con una colección, subido. Escena nueva → **Archivo → Enlazar** con ruta relativa → la colección del maestro | Se ve el camión |
| Enlazar también un `.blend` de Descargas | Se ve solo en esta PC |
| Subir la escena y abrir su ficha en la web | **Archivos enlazados**: el maestro **En 3D-Vault**, el de Descargas **Fuera de 3D-Vault**. En la lista, "1 enlace roto" y la pestaña **Con enlaces rotos** |
| Ficha del maestro | **Lo usan**: la escena |
| **Descargar con todo lo que usa (.zip)** y abrir la escena descomprimida | Se ve el camión enlazado |
| PC B cambia el maestro y lo sube, con la escena abierta en PC A | En A, en el Outliner, vista Blender File: clic derecho en el maestro → **Recargar** muestra el cambio sin cerrar la escena |
| Menú de la izquierda: flecha junto a `Camiones` | Se despliegan sus carpetas y archivos; el archivo abierto queda marcado |
| Ícono de carpeta con + sobre `Camiones` → `ASSETS` → Enter | `ASSETS` aparece "vacía" en el menú y en la tabla, y en segundos en la carpeta de PC A y PC B |
| Web: **Renombrar** `ASSETS` → `MAQUINAS` | El diálogo dice cuántos archivos se mueven y qué escenas pierden sus enlaces. En PC A y B se mueve la carpeta sin descargar nada |
| Web: **Borrar** `MAQUINAS` | Los archivos van a la **Papelera** del proyecto y se quitan de las PCs. **Recuperar** uno lo devuelve a su carpeta y a las PCs |
| Con un archivo de dentro bloqueado por otra persona: **Renombrar** o **Borrar** | El diálogo lo avisa y no deja continuar |
| PC B: borra en el Explorador una carpeta con archivos | **Cambios** muestra sus archivos como **Borrado en esta PC**; en la web siguen hasta confirmarlo |

## 9. Cuenta, actividad y búsqueda

| Prueba | Debe pasar |
|---|---|
| Como `ana`: tu nombre abajo → **Mi cuenta** → cambiar contraseña con la actual mal | Error. Con 5 fallos seguidos, espera obligatoria |
| Cambiarla bien | Sigues dentro. Avisa de generar un código nuevo para Blender, y el de antes deja de funcionar |
| **Mis conexiones** → Revocar | Desaparece. Blender con ese código dice que la conexión ya no es válida |
| **Mis bloqueos** | Todos tus bloqueos de todos los proyectos; "Liberar" vuelve a Mi cuenta |
| **Actividad**, filtrar por proyecto y por persona; "Ver más" | Subidas, bloqueos, movimientos, pedidos de liberar… en español |
| Buscar `CAMION` y `camion` | Encuentra `camion.blend` y cualquier `Camión…` |

## 10. Administración

| Prueba | Debe pasar |
|---|---|
| **Espacio** | Guardado, libre y uso por proyecto |
| Detener el servidor (Ctrl+C) y ejecutar `./bin/3dvault-server purge --keep-last 1 --older-than 0d`, con `DATA_DIR=./data` | Solo simula: dice cuántas versiones quitaría. Con `--apply` las quita; luego `gc --apply` libera los trozos |
| `./bin/3dvault-server check` | 0 corruptos, 0 faltantes |
| **Bloqueos** (admin) | Todos los bloqueos, con "Hace N días" en los viejos. **Forzar desbloqueo** lo libera y queda en Actividad |
| Proyecto → **Descargar todo (.zip)** y el **Descargar .zip** de una carpeta | El .zip abre en Windows con las carpetas y la última versión de cada archivo |
| Historial de `camion.blend` | Miniatura en cada versión; al pulsarla se ve grande |
| Arrancar el servidor con `BACKUP_DIR=/tmp/copias BACKUP_HOUR=<la hora siguiente>` | A esa hora hace la copia; Espacio muestra la última copia correcta y cuánto tardó |
| `./bin/3dvault-server backup --to /tmp/copia` y luego `restore` en otra carpeta | Restaura y `check` sale limpio |

## Errores posibles y qué significan

| Lo que ves | Causa | Qué hacer |
|---|---|---|
| La app no acepta `http://192.168.x.x:8080` | Solo acepta `https://` o `localhost` | Para probar con compañeros hace falta HTTPS: el VPS con dominio |
| `http://localhost:8080` no abre desde Windows | WSL no reenvía el puerto | Reinicia WSL (`wsl --shutdown`) o revisa `localhostForwarding` en `.wslconfig` |
| **Lo editas en otra PC** en la app | Bloqueaste desde la **ficha** web, que cuenta como otra PC | **Traer aquí**. Para el día a día, bloquea desde la app o Blender |
| Un archivo en "Error: … caracteres no permitidos / nombre reservado" | Nombres que Windows o el servidor rechazan: terminados en punto o espacio, `CON`, `NUL`… | Renómbralo |
| Dos archivos que solo difieren en mayúsculas | El servidor los trata como el mismo | Renombra uno |
| "Un archivo está en uso" | Otro programa lo tiene abierto mientras se reemplaza | Se reintenta solo |
| "Tu sesión terminó" en la web | Venció `SESSION_HOURS` | Entrar de nuevo; vuelve a la página donde estabas |
| Blender: "La conexión ya no es válida" | Se cambió la contraseña de ese usuario (revoca los tokens) | Generar un código nuevo |
| El visor pide "Cargar de todos modos" | El modelo pasa de 200 MB | Es un aviso, no un error |
| Un `.gltf` muestra error "la geometría está en un archivo .bin aparte" | El visor no pide archivos aparte | Exporta como `.glb` |

## Pruebas automáticas

```sh
make check                    # go vet y todos los tests de Go
make test-web                 # SHA-256 y subida web, y las palabras de «Buscar o ir a…» (Node)
make e2e-desktop              # dos apps de escritorio contra un servidor real
make e2e-desktop-lote         # solo subir y borrar varios a la vez desde Cambios
make test-blender PY=...      # núcleo del complemento: cortes idénticos (Python con numpy)
make test-blender-e2e PY=...  # el complemento dentro de Blender contra el servidor
```

Para las de Blender: `uv venv -p 3.13 bpyenv && VIRTUAL_ENV=bpyenv uv pip install bpy==5.2.3` y `PY=bpyenv/bin/python`. En WSL, `bpy` necesita librerías de X11 (`libsm6`, `libxi6`, `libxxf86vm1`, `libxkbcommon0`, `libgl1`…): con `sudo apt install` o, sin sudo, extrayendo los `.deb` y usando `LD_LIBRARY_PATH`.
