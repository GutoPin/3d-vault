# Administración de 3D-Vault

Para quien instala y mantiene el servidor. La guía de los modeladores está en [`GUIA_USUARIO.md`](GUIA_USUARIO.md) (y en PDF, [`3D-Vault-guia-modeladores.pdf`](3D-Vault-guia-modeladores.pdf)). El paso a paso de la instalación está en [`DESPLIEGUE_VPS.md`](DESPLIEGUE_VPS.md).

## Cómo funciona

| Pieza | Qué hace |
|---|---|
| **Servidor** (`3dvault-server`) | Un programa en Docker, detrás de Caddy, que pone HTTPS. Guarda en su volumen `data` la base de datos: usuarios, proyectos, versiones, bloqueos y actividad |
| **Google Drive** | Guarda el contenido de los archivos: cada versión es un archivo entero en la carpeta **3D-Vault** de una sola cuenta de Google, la dueña. Solo el servidor tiene la llave (el refresh token); las PCs suben a una sesión de subida que abre el servidor y bajan a través del servidor |
| **App de escritorio** (`3D-Vault.exe`, Windows) | Mantiene una carpeta de cada PC igual que el servidor, aunque la ventana esté cerrada. Es lo único que sincroniza. También muestra solicitudes, avisos y versiones. Se baja de la web con sesión iniciada |
| **Web** | Proyectos, historial, vistas previas, `.zip`, subir archivos sueltos, actividad, solicitudes, horas, panel, usuarios y espacio. **App de escritorio** (`/sync`) baja la app y el complemento de Blender. La web no sincroniza carpetas |
| **Complemento de Blender** | Bloquear, guardar, subir y actualizar sin salir de Blender |

`3dvault-cli` es una herramienta de comandos para pruebas. Los modeladores no la necesitan.

## Instalar

Requisitos: un VPS con Docker, los puertos 80 y 443 abiertos, un dominio apuntando a su IP, y la cuenta de Google dueña del Drive. Resumen (el detalle, en [`DESPLIEGUE_VPS.md`](DESPLIEGUE_VPS.md)):

```sh
cd deploy
cp .env.example .env          # SECRET_KEY, DOMAIN, TZ, BACKUP_PATH y los tres GOOGLE_DRIVE_OAUTH_*
sudo docker compose build
sudo docker compose run --rm -it server drive-connect     # imprime REFRESH_TOKEN y FOLDER_ID para .env
sudo docker compose run --rm server drive-check --origin https://TU_DOMINIO
sudo docker compose up -d
sudo docker compose exec -it server 3dvault-server create-admin --username admin --name "Admin"
```

Sin las variables de Drive el servidor no arranca.

## Usuarios y proyectos

- **Usuarios** (menú Administración): crear cuentas, desactivarlas y cambiar contraseñas. Cambiar una contraseña cierra las sesiones de esa persona y desconecta sus apps y su Blender. En la fila de cada persona cambias su nombre y su rol; siempre queda al menos un administrador activo.
- **Roles:** **modelador**, **desarrollador** y **admin**. Los tres trabajan igual con los archivos. Desarrollador y admin además crean y asignan solicitudes y editan el plan de un proyecto (descripción, horas estimadas y fecha de entrega). Solo el admin ve el Panel, los reportes de todos y el menú Administración. Al crear una cuenta se elige el rol; por defecto, modelador.
- **Perfil:** cada persona pone su nombre visible y su teléfono en **Mi cuenta → Perfil**. El teléfono es para los avisos por WhatsApp (ver más abajo).
- **Contraseñas:** no tienen mínimo de caracteres. Tras 20 intentos fallidos con una cuenta (o 60 en total) desde la misma conexión, hay que esperar unos 2 minutos. Conviene poner contraseñas largas igualmente: la web es pública.
- **Quién tiene la app:** toda cuenta activa puede bajarla. Al **desactivar** una cuenta, se liberan sus bloqueos (así no siguen sumando horas ni frenan a nadie), su app deja de sincronizar y pide entrar de nuevo. Los archivos que ya estaban en esa PC **no se borran**: si alguien se va, pídele que borre su carpeta de 3D-Vault.
- **Proyectos:** cualquiera puede crearlos desde **Todos los proyectos**. El nombre del proyecto es el nombre de su carpeta en cada PC.
- **Carpetas privadas:** cada persona puede crear las suyas; solo las ven ella, a quienes las comparta (como **visor**, solo lectura, o **editor**) y los admins. Los admins las ven en el menú, en **Privadas de otros**, y pueden compartirlas o borrarlas. Los nombres siguen siendo únicos en todo 3D-Vault (son carpetas en las PCs), así que quien elige un nombre ya usado por una carpeta privada ajena verá «ya existe». Sus horas cuentan en el Panel y los reportes como las de cualquier proyecto. Quien no tiene acceso no la ve en ninguna lista, búsqueda ni actividad, y sus enlaces le dan «no existe».
- **Super admin:** un admin con más poder (para el jefe). Ve todo, como cualquier admin, y además solo otro super admin puede cambiar su cuenta, su rol o su contraseña. Se nombra en **Usuarios → Hacer super admin**: mientras no haya ninguno, cualquier admin nombra al primero; después, solo un super admin nombra o quita a otro, y siempre queda uno.
- **Desbloqueo forzado:** la página **Bloqueos** (menú Administración) lista los bloqueos de todos los proyectos, con persona, PC y desde cuándo; los de más de 2 días aparecen destacados. **Forzar desbloqueo** está ahí y en la ficha del archivo, y queda registrado. Úsalo solo si la persona no puede liberarlo; si tenía cambios sin subir, quedan solo en su PC.
- **Descargar un proyecto:** en la página del proyecto, **Descargar todo (.zip)** baja la última versión de cada archivo con sus carpetas; cada carpeta tiene su propio **Descargar .zip**. El .zip se arma mientras baja, así que el navegador no muestra el tamaño total.

## Solicitudes, horas y panel

- **Solicitudes:** cada una tiene horas estimadas, fecha de entrega y el % de avance que marca quien la hace (al pasarla a «por revisar» o resolverla queda en 100 %). Pasado el día de entrega sale **Atrasada**. Estados: abierta → en curso → por revisar → resuelta. Cualquiera puede tomar una libre. La marca «por revisar» quien la hace o quien la pidió; solo quien la pidió, o el admin, la da por resuelta o la devuelve.
- **Avisos:** llegan por menciones con @, por solicitudes asignadas o cambiadas y cuando alguien pide que le liberen un archivo. Se ven en la campana de la web y en la app, que además los muestra como avisos de Windows.
- **Horas (Mi trabajo):** se miden solas mientras una persona tiene un archivo bloqueado, y solo dentro de la jornada. Si tiene varios archivos bloqueados a la vez, el tiempo se reparte entre ellos. Cada rato se carga a la solicitud de esa persona cuya carpeta contiene el archivo. Un bloqueo olvidado fuera de la jornada no suma; lo que no se mide (una reunión, trabajo sin bloquear) cada uno lo corrige por día, con un motivo; solo hoy o días pasados. El admin elige a quién mirar y corrige a cualquiera.
- **Jornada:** de lunes a viernes, de 9:00 a 18:00 por defecto. Se cambia en **Panel → Jornada**, y el cambio recalcula también las semanas pasadas. La jornada se cuenta en la zona horaria `TZ` del `.env` (por ejemplo `TZ=America/Lima`): con `TZ=UTC`, el horario de 9:00 a 18:00 cae en otras horas y las cuentas salen mal. **Antes de desplegar, comprueba que el `.env` de producción tiene `TZ`.**
- **Panel** (`/panel`, solo admin): horas del equipo, versiones subidas y solicitudes resueltas, comparadas con la semana pasada hasta el mismo momento. Cada proyecto con su avance, horas usadas contra estimadas, entrega y semáforo; cada persona con sus horas, versiones y solicitudes; **Trabajos**: cada solicitud abierta o resuelta en los últimos 30 días con sus horas, y las horas sin solicitud de cada persona en cada proyecto; se ordena con un clic en Persona, Proyecto, Horas, Avance o Entrega, y se baja en CSV; gráficos de horas por día y de subidas por semana, y las últimas subidas.
- **Semáforo:** **Atrasado** si pasó la fecha de entrega sin llegar al 100 %. **En riesgo** si alguna solicitud abierta está atrasada, o si el tiempo transcurrido desde que se creó el proyecto va más de 15 puntos por delante del avance. Si no, **A tiempo**. Un proyecto sin fecha sale **Sin fecha** (o **En riesgo** si tiene solicitudes atrasadas), y uno sin fecha ni solicitudes, **Sin solicitudes**. El avance del proyecto es el de sus solicitudes, pesado por sus horas estimadas.
- **Reportes** (`/reportes`, desde el Panel o desde **Mi trabajo → Mi reporte**): una semana o un mes, por persona y por proyecto, con el periodo anterior al lado. Se bajan en CSV para Excel o se imprimen. Cada persona ve solo lo suyo; el admin, todo.

## Avisos por WhatsApp

Los avisos de la campana también salen por WhatsApp, desde el número de la empresa, a quien tenga su teléfono en el perfil y no lo haya apagado: solicitud asignada, menciones, cambios y mensajes en una solicitud, y «por revisar» (con botones **Aprobar** y **Devolver**). A quien pidió una solicitud le llega también cuando alguien sube archivos a su carpeta, agrupados (espera un minuto por si siguen llegando). Al empezar la jornada, cada modelador recibe un recordatorio de lo que vence hoy o mañana o ya venció; al terminarla, los admins reciben un resumen del día. «Te piden que liberes un archivo» se queda solo en la campana.

Las respuestas vuelven: responder (deslizar) sobre un aviso de una solicitud lo escribe en ella como esa persona, con sus permisos. Se reconoce a la persona por el teléfono de su perfil. Un mensaje suelto, que no responde a un aviso, no es de 3D-Vault: se deja para la otra app del número (ver el paso 3).

**Puesta en marcha (una vez):**

1. En **WhatsApp Manager → Plantillas de mensajes**, crea estas tres, categoría **Utilidad**, idioma **Español (es)**, con el texto exacto (los saltos de línea son párrafos). Ya están creadas en la cuenta «metalurgia» (1921887628694414); Meta no acepta una plantilla que termine en variable ni con pocas palabras por variable:
   - `vault_aviso`: `Hola {{1}}, {{2}}.` / `Ábrelo aquí para ver todo el detalle: {{3}}` / `Es un aviso automático de 3D-Vault, el repositorio de modelos 3D del equipo.` Pie: `Responde a este mensaje para escribir en la solicitud`.
   - `vault_por_revisar`: `Hola {{1}}, {{2}} terminó «{{3}}» y está lista para revisar.` / `Puedes verla aquí: {{4}}` / `Usa los botones de abajo para aprobarla o devolverla desde aquí mismo.` Botones de respuesta rápida: `Aprobar` y `Devolver`, en ese orden.
   - `vault_resumen`: `Resumen de 3D-Vault del {{1}}: {{2}} de trabajo, {{3}} versiones subidas, {{4}} solicitudes resueltas y {{5}} atrasadas.` / `Detalle: {{6}}` / `Este resumen te llega al terminar cada jornada de trabajo.`
2. En el `.env` del servidor: `WHATSAPP_CLOUD_API_TOKEN`, `WHATSAPP_PHONE_NUMBER_ID`, `FB_APP_SECRET` y `WHATSAPP_VERIFY_TOKEN` (ver `deploy/.env.example`). Reinicia con `docker compose up -d`. El log dice «WhatsApp activo».
3. Webhook, para recibir las respuestas: apúntalo **solo para este número**, sin tocar el de la app (que puede usar otro sistema):
   ```
   curl -X POST "https://graph.facebook.com/v21.0/PHONE_NUMBER_ID" \
     -H "Authorization: Bearer TOKEN" -H "Content-Type: application/json" \
     -d '{"webhook_configuration":{"override_callback_uri":"https://TU_DOMINIO/webhooks/whatsapp","verify_token":"WHATSAPP_VERIFY_TOKEN"}}'
   ```
   La app de Meta debe estar suscrita al campo `messages` de la cuenta de WhatsApp Business.

   **Si otra app usa el mismo número** (hoy, la de metalurgia), pon su webhook en `WHATSAPP_FORWARD_URL` **antes** de este paso. Desde ese momento todo lo que llega al número pasa por 3D-Vault: se queda solo con las respuestas a sus avisos y con los estados de sus mensajes, y reenvía el resto tal cual, con la firma de Meta, a esa app. Si esa app no responde, 3D-Vault le dice a Meta que reintente. Para deshacerlo, borra el `override_callback_uri` del número (mismo `curl` con `"override_callback_uri":""`) y vuelve a recibir la otra app directamente.

   **Interruptor:** `WHATSAPP_FORWARD=off` en el `.env` apaga el reenvío sin borrar la URL. El número queda solo para 3D-Vault: a quien es del equipo y escribe suelto le contesta la ayuda con sus solicitudes; a números desconocidos no les contesta. Para volver a compartirlo, quita esa línea y reinicia.

   **Si varias apps van a compartir el número (recomendado, aún pendiente):** el reenvío de arriba encadena las apps, y sumar otra obliga a tocar las demás. En vez de eso, dale a 3D-Vault **su propia app de Meta**. Meta entrega a cada app suscrita a la cuenta de WhatsApp su propia copia de lo que llega, y 3D-Vault solo toma las respuestas a sus avisos e ignora el resto:
   1. En developers.facebook.com crea una app tipo **Negocio** (por ejemplo «3D-Vault») en el portafolio codea.uni, agrégale el producto **WhatsApp** y conéctala a la cuenta «metalurgia» (1921887628694414).
   2. En WhatsApp → Configuración → Webhook: URL `https://3drepositorio.codeadevelopment.com/webhooks/whatsapp`, token de verificación = `WHATSAPP_VERIFY_TOKEN`, y suscribe el campo **messages**.
   3. En el `.env`: `FB_APP_SECRET` = el App Secret de **esa** app nueva (con él se comprueba la firma), y borra `WHATSAPP_FORWARD_URL`. El token para enviar no cambia. Reinicia.

   Así no se usa el `override_callback_uri` del número y cada app se agrega sin tocar las otras. Ojo: cada app recibe también las respuestas a los avisos de las demás; su bot debe ignorar los mensajes que responden (`context.id`) a uno que él no envió.

   **Estado hoy (22/12/2026):** plantillas aprobadas; el número tiene `override_callback_uri` hacia 3D-Vault y `WHATSAPP_FORWARD=off`: el número es solo de 3D-Vault y metalurgia ya no recibe nada por él.
4. En **Mi cuenta**, pon tu teléfono y pulsa **Enviarme un mensaje de prueba**.

**Si a alguien no le llega:** en **Usuarios**, bajo su teléfono, sale el estado del último mensaje (enviado, entregado, leído o «no llegó», con el motivo de Meta al pasar el ratón). Lo más común: el número sin código de país (los de 9 dígitos que empiezan con 9 se toman como de Perú) o una plantilla aún no aprobada. El Panel cuenta los mensajes de la semana.

**Costos y límites:** Meta cobra cada conversación de utilidad que inicia la empresa y limita cuántas personas distintas se pueden escribir por día según el nivel del número.

## Sesiones

`SESSION_HOURS` en `.env` fija cuánto dura una sesión **de la web**. La app y Blender usan un token propio que no vence: se corta al cambiar la contraseña, al desactivar la cuenta o al revocarlo en **Mi cuenta → Mis conexiones**.

## Qué entregar a cada modelador

Por un canal privado:

1. La dirección: `https://TU_DOMINIO`
2. Su usuario y su contraseña.
3. El PDF [`3D-Vault-guia-modeladores.pdf`](3D-Vault-guia-modeladores.pdf). Empieza por instalar la app.

## App de escritorio

- **Se baja** en `https://TU_DOMINIO/descargar` (botón **Descargar 3D-Vault** en la página **App de escritorio**), solo con sesión. La imagen de Docker la compila con `DOMAIN` como servidor por defecto.
- **Se instala sola** al abrirla, sin permisos de administrador:
  - el programa, en `%LOCALAPPDATA%\Programs\3D-Vault\`;
  - sus datos, en `%LOCALAPPDATA%\3D-Vault\`: `agente.db` (configuración, token y estado) y `3d-vault.log` (el registro, útil para diagnosticar);
  - accesos directos **3D-Vault** en el Escritorio y el menú Inicio;
  - inicio automático: el valor **3D-Vault** en `HKCU\Software\Microsoft\Windows\CurrentVersion\Run`. Se apaga en **Ajustes**.
- **La carpeta de proyectos** es `C:\Users\NOMBRE\3D-Vault` por defecto; cada uno puede cambiarla en **Ajustes**.
- **Avisos de Windows:** el `.exe` no lleva firma digital. SmartScreen avisa la primera vez («Más información → Ejecutar de todas formas»). En PCs con **Control inteligente de aplicaciones** activado, Windows puede bloquearlo sin opción de abrirlo; el antivirus también puede detenerlo, porque se copia a sí mismo, arranca al iniciar sesión y crea accesos directos con PowerShell. La solución de fondo es firmar el `.exe` con un certificado de firma de código. No pidas a nadie que desactive protecciones.
- **El token** de cada PC se guarda sin cifrar en `agente.db`, dentro del perfil del usuario de Windows.
- **Actualizar:** se actualiza sola. Con la app abierta y sesión iniciada, a los 2 minutos de arrancar y después cada hora pregunta al servidor si tiene otro `.exe`; si lo tiene, lo baja y, cuando no hay nada sincronizándose, se reemplaza y vuelve a arrancar sin abrir la ventana. Tras `make deploy`, todas quedan al día en menos de una hora. **Versiones** (y **Mi cuenta** de cada persona) muestra qué versión tiene cada PC. Las apps bajadas antes del 16 de diciembre de 2026 no tienen esto: hay que bajar el `.exe` en esa PC una última vez y abrirlo. También sirve para forzarlo: abrir un `.exe` nuevo cierra la versión en marcha y la reemplaza. La versión instalada se ve en **Ajustes**.
- **Desinstalar:** no hay desinstalador. Clic derecho en el cubo junto al reloj → **Cerrar 3D-Vault**; apaga antes **Abrir 3D-Vault al encender la PC** en Ajustes (o borra el valor del registro); borra `%LOCALAPPDATA%\Programs\3D-Vault`, `%LOCALAPPDATA%\3D-Vault` y los dos accesos directos. La carpeta de proyectos se borra aparte, si se quiere.

## Complemento de Blender

El servidor lo entrega en `/blender/3dvault.zip` (botón **Complemento de Blender** en **App de escritorio**), siempre en la versión del servidor. Si cambió, el panel de Blender lo avisa con un botón para bajar el nuevo.

- Se conecta con un **código** que genera la app (**Ajustes → Blender**): lleva la dirección del servidor, un token propio y la identidad de esa PC. Un bloqueo hecho en la app vale en Blender y al revés. Blender no guarda contraseñas.
- Cada código es un token («Blender · PC»), visible y revocable en **Mi cuenta → Mis conexiones** de esa persona.
- Necesita *Permitir acceso en línea* (Preferencias → Sistema → Red) y Blender 4.2 o posterior.
- Para subir, exige tener el bloqueo: así nunca reemplaza una versión de otro.

## Vistas previas

- **Miniaturas de `.blend`:** salen del propio archivo, si se guardó con *Save Preview Images*. Se generan al subir y se guardan en `DATA_DIR/thumbs`, que no entra en la copia porque se regenera sola.
- **Visor 3D:** `.glb`, `.gltf`, `.fbx`, `.obj` y `.stl`, en la ficha del archivo. Por encima de 200 MB pide confirmación antes de cargarlo.

## Google Drive

- Todo el contenido está en la carpeta `GOOGLE_DRIVE_FOLDER_ID` de la cuenta dueña, con nombres legibles (`camion.blend · a1b2c3d4`). No muevas ni borres archivos ahí a mano: el servidor los busca por su id.
- **Espacio** (menú Administración) muestra lo guardado en Drive, lo libre en la cuenta y el uso por proyecto.
- La pantalla de consentimiento del proyecto de Google debe estar **En producción**. En **Prueba**, el acceso caduca a los 7 días y nada se puede subir ni bajar. Si pasa, publica la app y repite `drive-connect`.
- Si cambias la contraseña de la cuenta de Google o revocas el acceso de la app en esa cuenta, repite `drive-connect` y reinicia el servidor.
- `drive-check --origin https://TU_DOMINIO` prueba la cuenta en cualquier momento, sin tocar los datos.

## Copias de seguridad

**El servidor copia la base de datos cada día** en `BACKUP_DIR` (en Docker, `/backup`, que es la carpeta `BACKUP_PATH` del `.env`), a la hora `BACKUP_HOUR` (por defecto las 3, en la zona horaria `TZ`). Con `BACKUP_DIR` vacío no hay copias automáticas. La página **Espacio** muestra la última copia correcta, cuánto tardó, la próxima y, si la última falló, el motivo.

El contenido de los archivos no entra en la copia: vive en Google Drive, que tiene su propia papelera de 30 días. La base es lo que sabe qué archivo de Drive es cada versión de cada archivo, así que sin ella el historial se pierde.

A mano, por ejemplo antes de purgar:

```sh
sudo docker compose exec -T server 3dvault-server backup --to /backup
```

**Una copia dentro del VPS no sirve si se pierde el VPS.** Tráela a otra máquina, por ejemplo cada noche desde la oficina, después de la hora de la copia:

```sh
rsync -a --rsync-path="sudo rsync" USUARIO@IP_DEL_VPS:/srv/3d-vault-backup/ ~/copias-3d-vault/
```

## Restaurar

Con el servidor detenido. Regenera la época del servidor, así que las apps piden el estado completo al reconectar. Después de restaurar, comprueba en una PC con la app que lo que muestra coincide con la web.

```sh
sudo docker compose stop server
sudo docker compose run --rm -v /ruta/de/la/copia:/restore server restore --from /restore
sudo docker compose run --rm server check
sudo docker compose up -d server
```

`check` comprueba que el contenido de cada versión está en Drive, con su tamaño y su SHA-256. También sirve con el servidor en marcha.

## Espacio en Drive

Cada versión es un archivo entero: con `.blend` de 1 a 3 GB, Drive se llena. Para liberar espacio, con el servidor detenido y después de una copia:

```sh
cd ~/3d-vault/deploy
sudo docker compose stop server
sudo docker compose run --rm server purge --keep-last 10 --older-than 180d          # simula
sudo docker compose run --rm server purge --keep-last 10 --older-than 180d --apply  # borra
sudo docker compose up -d server
```

- `purge` conserva siempre la versión actual de cada archivo, las N más nuevas y las de los últimos días indicados, y quita del todo los archivos borrados hace más de ese tiempo.
- Lo que queda sin uso va a la **papelera de Drive**: durante 30 días se puede recuperar desde Drive; después Google lo borra y el espacio se libera.
- Sin `--apply`, solo muestra cuánto liberaría.
- **No vacía proyectos borrados**: «Borrar proyecto» solo lo archiva y sus archivos siguen en Drive. Para eso está `purge --project` (abajo). No bajes `--older-than` para eso: recortaría también el historial de los proyectos activos.

### Vaciar proyectos borrados

`purge --project` quita **todas** las versiones de los proyectos borrados que indiques y manda a la papelera de Drive el contenido que **no comparte otro proyecto** (los archivos iguales se guardan una sola vez y lo compartido se queda). No toca nada de los proyectos activos. Cada proyecto se indica con su **nombre exacto** (mayúsculas, espacios y tildes cuentan; entre comillas) o con su id, un `--project` por proyecto. Rechaza un proyecto que no esté borrado.

Antes de vaciar, revisa que ninguna escena de un proyecto activo enlace archivos de esos proyectos: la simulación lo dice, y con `--apply` se niega si hay alguno (o si quedan `.blend` sin analizar) salvo con `--ignore-links`.

**Después ya no se pueden recuperar**: en Proyectos borrados aparecen como «Vaciado», sin botón Recuperar, y la web y la app explican que sus archivos ya no existen. Durante 30 días el contenido sigue en la papelera de Drive, pero la base ya no sabe qué archivo era cada versión: solo se recuperaría restaurando la copia de la base hecha antes (paso 1) y sacando los archivos de la papelera a mano. El nombre del proyecto queda libre para uno nuevo.

Con el código ya actualizado en el VPS (`git pull --ff-only` en `~/3d-vault`):

```sh
cd ~/3d-vault/deploy
# 1. Copia de la base, con el servidor en marcha
sudo docker compose exec -T server 3dvault-server backup --to /backup
# 2. Imagen nueva y servidor detenido
sudo docker compose build server
sudo docker compose stop server
# 3. Simular: por proyecto, archivos, versiones y GB que se liberan de verdad
sudo docker compose run --rm server purge --project "Prueba1" --project "Prueba2"
# 4. Aplicar, con la misma lista
sudo docker compose run --rm server purge --project "Prueba1" --project "Prueba2" --apply
# 5. Comprobar y arrancar
sudo docker compose run --rm server check
sudo docker compose up -d server
```

Si dos proyectos que se vacían juntos comparten un archivo, su espacio cuenta en el último de la lista; el total es exacto.

## Actualizar

Sube tus cambios a `main` en GitHub y, desde la laptop, un solo comando hace en el VPS una copia de seguridad, `git pull` y la reconstrucción:

```sh
make deploy
```

La web no necesita nada: cada página que se abre ya es la nueva. La app de escritorio se actualiza sola en menos de una hora (las bajadas antes del 16 de diciembre de 2026, una última vez a mano). Detalle en `DESPLIEGUE_VPS.md`, «Para actualizar más adelante».

## Problemas frecuentes

| Síntoma | Causa y solución |
|---|---|
| Windows no deja abrir `3D-Vault.exe` | SmartScreen: **Más información → Ejecutar de todas formas**. Control inteligente de aplicaciones o el antivirus: no hay forma limpia sin firmar el `.exe` |
| La app pide entrar de nuevo | Cambió la contraseña, se desactivó la cuenta o se revocó su conexión |
| El cubo junto al reloj está rojo | La ventana dice qué pasa en **Inicio**. El detalle está en `%LOCALAPPDATA%\3D-Vault\3d-vault.log` |
| No se sube ni se baja nada, en ninguna PC | Drive: ejecuta `drive-check`. Si la pantalla de consentimiento quedó en Prueba, el acceso caducó |
| La app no acepta una carpeta que ya existe, o hay que pasarla a otro disco | Ver «Cambiar la carpeta de una PC», abajo |
| Archivos `*.conflicto-*` en una PC | Alguien editó sin bloquear. La copia es su trabajo: decidan qué conservar y borren la copia |
| Alguien no puede subir: «Bloqueado por X» | X tiene el bloqueo. Que lo libere, o fuerza el desbloqueo |
| Las horas de alguien no cuadran | Se miden con los archivos bloqueados dentro de la jornada. Que corrija el día en **Mi trabajo**, o corrígelo tú. Si todas salen corridas unas horas, revisa `TZ` en `.env` |
| Un modelador no puede crear una solicitud | Es lo esperado: crean y asignan solo desarrollador y admin. Cámbiale el rol en **Usuarios** si hace falta |

## Cambiar la carpeta de una PC

La app usa `C:\Users\USUARIO\3D-Vault` desde que se entra. **Cambiar carpeta** (Ajustes) mueve lo que hay a una carpeta que no exista, y solo dentro del mismo disco.

Para usar una carpeta que ya tiene archivos (por ejemplo, la que alguien sincronizaba antes desde el navegador) o pasarla a otro disco:

1. Sube todo lo pendiente de la carpeta de la app, libera los bloqueos y cierra Blender.
2. En la app, **Ajustes → Pausar la sincronización**.
3. Para otro disco: mueve la carpeta con el Explorador. Para usar una que ya existe: comprueba que en la de la app no quede trabajo y **cámbiale el nombre** (por ejemplo `3D-Vault-app`), sin borrarla.
4. En **Ajustes**, escribe la ruta que quieres y pulsa **Cambiar carpeta**. Quita la pausa.

La app solo acepta una carpeta existente si la que tenía ya no está en su sitio. Los archivos iguales a los del servidor se adoptan sin bajarlos; los distintos se apartan como `*.conflicto-*` y baja la versión del servidor. Los que no están en el servidor salen en **Cambios** como **Nuevo**. Dentro de la carpeta debe haber una carpeta por proyecto, con su mismo nombre.

La adopción está probada en Linux (`internal/agent/agent_test.go`); los pasos completos **no se han hecho en Windows**. Si el Explorador no deja mover o renombrar la carpeta, cierra la app, hazlo y vuelve a abrirla.
