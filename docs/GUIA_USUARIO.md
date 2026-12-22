# Guía de 3D-Vault para modeladores

3D-Vault guarda los archivos de cada proyecto, con todas sus versiones, en el almacenamiento de la empresa. La app **3D-Vault** mantiene una carpeta de tu PC igual que el servidor: lo que sube un compañero te llega solo, y lo tuyo lo subes con un comentario.

## Las 4 reglas

1. **Bloquea antes de editar.** Así nadie más cambia ese archivo a la vez.
2. **Sube con un comentario** cuando termines: «Más detalle en la cabina».
3. **Libera** el archivo cuando acabes, para que otro pueda tomarlo.
4. **No borres carpetas en el Explorador para ganar espacio.** En **Proyectos**, desmarca el proyecto o pulsa **Carpetas** y desmarca las que no uses.

## Lo que necesitas

- Una PC con **Windows 10 u 11**. En Mac no hay app: desde la web puedes mirar, bajar y subir archivos (ver [Sin la app](#sin-la-app-mac-u-otra-pc)).
- La dirección de 3D-Vault, tu usuario y tu contraseña. Te los da el administrador.

## Instalar la app (una sola vez)

1. Entra a la dirección de 3D-Vault con tu usuario. La primera vez, cambia tu contraseña en **Mi cuenta** (tu nombre, abajo a la izquierda).
2. En el menú de la izquierda abre **App de escritorio** y pulsa **Descargar 3D-Vault**. Solo se puede bajar con la sesión iniciada.
3. Abre `3D-Vault.exe` desde Descargas.
   - Como el programa es interno y no lleva firma digital, Windows puede avisar **«Windows protegió tu PC»**. Pulsa **Más información → Ejecutar de todas formas**. Si Windows no te da esa opción (por ejemplo, **Control inteligente de aplicaciones** lo bloquea) o el antivirus lo detiene, no desactives nada: avisa al administrador.
4. Se instala sola en tu usuario, sin pedir permisos de administrador. Crea el acceso directo **3D-Vault** en el Escritorio y en el menú Inicio, y queda configurada para abrirse al encender la PC.
5. Se abre la ventana de 3D-Vault. Escribe tu usuario y tu contraseña y pulsa **Entrar**.
6. En **Proyectos**, marca los que quieres tener en esta PC y pulsa **Guardar**. Se bajan en segundo plano. Si un proyecto es muy grande, antes pulsa **Carpetas** y deja marcadas solo las que usas (ver [Elegir carpetas](#elegir-qué-carpetas-bajar)).

Para empezar un proyecto que todavía no existe, pulsa **Nuevo proyecto** en **Proyectos**, escribe el nombre y pulsa **Crear**. Se crea para todo el equipo y su carpeta aparece en tu PC: pon ahí los archivos y súbelos desde **Cambios**.

![Entrar](guia-modeladores/img/entrar.png)

Tus proyectos quedan en `C:\Users\TU_USUARIO\3D-Vault`, una carpeta por proyecto. Para cambiarla de lugar **en el mismo disco**, ve a **Ajustes → Carpeta de 3D-Vault en esta PC** y pulsa **Cambiar carpeta**: lo que ya está se mueve a la nueva, que no debe existir todavía. Para pasarla a otro disco, pide ayuda al administrador.

## Dónde está y cómo se ve

- **Junto al reloj de Windows** hay un cubo. Su color dice cómo va todo: **verde**, al día; **azul**, subiendo o bajando; **naranja**, tienes cambios sin subir; **rojo**, hay un problema; **gris**, en pausa o sin conectar.
- **Clic** en el cubo abre la ventana. **Clic derecho**: **Abrir 3D-Vault**, **Abrir la carpeta** y **Cerrar 3D-Vault**.
- **Cerrar la ventana no detiene nada.** La app sigue recibiendo los cambios. Solo deja de sincronizar si eliges **Cerrar 3D-Vault**.
- El acceso directo del Escritorio abre la ventana de la app que ya está en marcha.

La ventana tiene siete pantallas. Mientras sube o baja algo, arriba, en todas, se ve el avance, la velocidad y cuánto falta.

| Pantalla | Para qué |
|---|---|
| **Inicio** | El estado en grande, **Sincronizar ahora**, **Pausar**, **Abrir carpeta** y lo último que pasó. **Sincronizar ahora** baja lo nuevo, pero no sube lo tuyo: si tienes algo sin subir, Inicio lo dice y el botón **Subir mis cambios** te lleva a **Cambios** |
| **Cambios** | Lo que hay en tu PC y no en 3D-Vault. Marcas qué subir, escribes qué cambiaste y pulsas **Subir** |
| **Archivos** | Tus `.blend` en sus carpetas: quién los edita, cuándo cambiaron y quién los subió. **Bloquear**, **Liberar**, **Pedir que lo libere** y las versiones (el reloj). Marca varios para borrarlos de una vez. En la fila del proyecto, cuánto pesa en tu PC y dónde está |
| **Proyectos** | Qué proyectos tener en esta PC, qué carpetas de cada uno, y **Nuevo proyecto** |
| **Solicitudes** | Lo que te piden: tomar una libre, marcar tu avance, **Terminé: enviar a revisión** y los mensajes |
| **Avisos** | Menciones, cambios en tus solicitudes y archivos que alguien te pide liberar. También salen como avisos de Windows |
| **Ajustes** | La carpeta, el código de Blender, **Abrir 3D-Vault al encender la PC**, pausar y cerrar |

![Inicio](guia-modeladores/img/inicio.png)

## Editar un archivo, paso a paso

1. En **Archivos**, busca el archivo y pulsa **Bloquear**. Dice **Lo editas tú**. El botón de carpeta abre su carpeta en el Explorador.
2. Ábrelo en Blender. Si ya lo tenías abierto, usa **Archivo → Revertir** para cargar la última versión.
3. Trabaja y guarda como siempre (Ctrl+S).
4. Ve a **Cambios**. El archivo aparece como **Cambiado** y marcado.
5. En **¿Qué cambiaste?** escribe en pocas palabras lo que hiciste. Deja marcado **Liberar los bloqueos al terminar** si ya acabaste.
6. Pulsa **Subir 1 archivo**. Al terminar, el aviso dice cuántos se subieron.

![Cambios](guia-modeladores/img/cambios.png)

Si olvidaste bloquear y nadie más lo tenía, al subir la app lo bloquea un momento y lo libera. Si otra persona lo tiene bloqueado, o subió una versión más nueva mientras tanto, no te deja subirlo: avísale.

Puedes subir varias versiones seguidas sin liberar: desmarca la casilla y pulsa **Liberar** en **Archivos** al terminar el día.

**Para tener varias variantes** (baja, media y alta en detalle, por ejemplo), guárdalas como archivos distintos: `camion_bajo.blend`, `camion_alto.blend`. Las **versiones** de un mismo archivo son su historia: v1, v2, v3…

## Qué significa cada estado

En **Archivos**:

| Estado | Qué significa | Qué haces |
|---|---|---|
| **Al día** | Tienes la última versión | Nada. Para editarlo, **Bloquear** |
| **Lo editas tú** | Lo bloqueaste en esta PC | Trabaja, súbelo en **Cambios** y libéralo |
| **Lo editas en otra PC** | Lo bloqueaste tú, pero en otra PC | **Traer aquí** pasa el bloqueo a esta PC; en la otra queda de solo lectura |
| **Lo edita Ana** | Lo tiene otra persona | Ábrelo para mirar, pero no lo edites. En esta PC queda de solo lectura |
| **Bajando…** | Está llegando una versión nueva | Espera unos segundos |

En **Cambios**:

| Estado | Qué significa | Qué haces |
|---|---|---|
| **Nuevo** | Un archivo que solo está en tu PC | Márcalo y súbelo si es del proyecto |
| **Cambiado** | Lo guardaste y el servidor aún no lo tiene | Súbelo |
| **Borrado en esta PC** | Lo borraste o lo moviste en el Explorador | **Recuperar** lo trae de vuelta. **Borrar en 3D-Vault** lo borra para todos (queda en la Papelera del proyecto). Para varios a la vez, márcalos y pulsa **Borrar N archivos en 3D-Vault** |
| **Renombrado o movido** | Le cambiaste el nombre o la carpeta | **Mover también en 3D-Vault**: conserva su historial y llega así a todos |

Borrar un archivo en tu PC **nunca** lo borra del servidor por sí solo: la app espera a que lo confirmes.

## Archivos nuevos

Copia o guarda el archivo dentro de la carpeta del proyecto. En **Cambios** aparece como **Nuevo**, ya marcado: escribe un comentario y pulsa **Subir**. Si no lo quieres subir, desmárcalo. Desde ese momento lo tienen todos.

Los archivos de respaldo de Blender (`.blend1`, `.blend2`…) y los temporales se ignoran solos.

## Si algo choca

Si cambias un archivo que no habías bloqueado y mientras tanto otra persona sube una versión nueva, 3D-Vault **no borra tu trabajo**: guarda tu copia con un nombre como `camion.conflicto-20261106-1043.blend`, junto al original, y baja la versión del servidor. **Inicio** lo avisa; pulsa **Entendido** cuando lo hayas visto. Habla con tu compañero para decidir qué cambios quedan.

Para evitarlo: **bloquea siempre antes de editar**.

## Trabajar desde Blender (recomendado)

Con el complemento de 3D-Vault bloqueas, guardas y subes sin salir de Blender. Se instala una sola vez:

1. En la web, en **App de escritorio**, pulsa **Complemento de Blender**.
2. En Blender: **Editar → Preferencias → Complementos**, menú **⌄** arriba a la derecha → **Instalar desde el disco**, y elige el archivo descargado.
3. En la app, ve a **Ajustes → Blender** y pulsa **Generar código**. Se copia solo. Pégalo en **Código de conexión**, en las preferencias del complemento, y pulsa **Probar conexión**.
4. Si Blender dice que no tiene permiso para conectarse: **Preferencias → Sistema → Red → Permitir acceso en línea**.

Con el código de la app, Blender y la app son **la misma PC**: lo que bloqueas en una lo puedes subir desde la otra.

Después, en la vista 3D pulsa **N** y abre la pestaña **3D-Vault**. Con un archivo de tu carpeta abierto verás:

- El nombre del archivo, su versión (**Versión 5 · al día**, **Versión 3 · ya hay v5 de Juan** o **con cambios sin subir**) y quién lo tiene bloqueado.
- **Bloquear** y **Liberar**.
- **Guardar y subir**: guarda, te pide el comentario y sube la versión nueva.
- **Actualizar a v5**: baja la versión nueva y la abre. Si tenías cambios que el servidor no tiene, primero guarda tu copia como `*.conflicto-*`.
- **Pedir que lo libere**, si lo tiene otra persona.

No hay más botones: enlazar, anexar, purgar y buscar texturas ya están en los menús de Blender, y las versiones anteriores están en la app (el reloj de cada archivo en **Archivos**).

**Texturas:** si el archivo usa imágenes que están fuera de la carpeta del proyecto (por ejemplo en Descargas) o con ruta absoluta, en las PCs de tus compañeros se verían rosas. Cópialas a la carpeta del proyecto, usa en Blender **Archivo → Datos externos → Buscar archivos faltantes** y **Hacer relativas las rutas** (*File → External Data → Find Missing Files* y *Make Paths Relative*), y sube la imagen y el `.blend`.

Con Blender abierto, cada medio minuto revisa solo si alguien subió una versión nueva del archivo que tienes abierto o cambió su bloqueo, y te avisa.

Si el complemento se queda viejo, el panel lo avisa con un botón para bajar el nuevo: instálalo igual que la primera vez.

Además te avisa **al abrir** un archivo si hay una versión más nueva o si lo tiene otra persona, y **al guardar** si lo estás editando sin bloquearlo.

## Archivos maestros y enlazados

Un **archivo maestro** guarda objetos que se reutilizan en muchas escenas: el camión, la grúa, la cabina. Las escenas no los copian: los **enlazan** (en Blender, **Archivo → Enlazar**). Así, cuando alguien mejora el maestro, todas las escenas que lo usan ven el cambio.

Para que funcione en todas las PCs:

1. **Guarda el maestro dentro de un proyecto** de 3D-Vault, por ejemplo en `maestros/camion.blend`, y súbelo. Si lo comparten varios proyectos, puede vivir en un proyecto propio, como «Biblioteca»: el enlace entre proyectos funciona si tienes los dos marcados en **Proyectos**.
2. **Enlaza con Archivo → Enlazar**, con **Ruta relativa** (*Relative Path*) marcada. Entra al `.blend`, luego a `Collection` u `Object`, y elige lo que quieras.
3. **Sube la escena** como siempre.

La ficha de la escena en la web, en **Archivos enlazados**, dice si cada maestro se verá en las demás PCs:

- **Falta subirlo:** el maestro está en tu PC pero no en 3D-Vault. Súbelo en **Cambios**, o tus compañeros no lo verán.
- **Ruta absoluta:** el enlace solo funciona en tu PC. En Blender, **Archivo → Datos externos → Hacer relativas las rutas** (*Make Paths Relative*), guarda y sube.
- **Fuera de 3D-Vault:** cópialo a un proyecto y vuelve a enlazarlo.

Si un maestro cambió con la escena abierta: en el *Outliner*, vista *Blender File*, clic derecho en el maestro → **Recargar**.

**Para editar un maestro**, ábrelo desde tu carpeta, bloquéalo, cambia lo que necesites, guarda y súbelo como cualquier archivo. Su ficha en la web muestra **Lo usan** con las escenas que lo enlazan: son las que verán tu cambio.

En la web, la ficha de un `.blend` tiene **Archivos enlazados**: lo que usa (maestros, texturas, sonidos, cachés…) y si cada uno está en 3D-Vault, y en un maestro, **Lo usan**. **Descargar con todo lo que usa (.zip)** baja la escena con sus maestros y texturas en sus carpetas, lista para abrir. En la lista del proyecto, los `.blend` con enlaces rotos llevan un aviso y tienen su propia pestaña, **Con enlaces rotos**.

## La web

Todo lo que no es tu carpeta se hace en la web, desde cualquier navegador.

### Ver versiones anteriores

**En la app:** en **Archivos**, el reloj junto al archivo muestra sus versiones. **Guardar una copia** deja esa versión junto al archivo, como `camion (v3).blend`, sin tocar el tuyo. **Volver a esta versión** crea una versión nueva igual a esa, sin borrar nada.

**En la web:** pulsa el nombre de un archivo para abrir su ficha. Ahí ves la miniatura de los `.blend` (si se guardaron con vista previa), las imágenes, y los `.glb`, `.gltf`, `.fbx`, `.obj` y `.stl` en 3D: arrastra para girar, rueda para acercar y **Encuadrar** para volver a la vista inicial. También está el historial con quién subió cada versión, cuándo, su comentario y cuánto cambió. Puedes **Descargar** cualquier versión o **Restaurarla**, lo que crea una versión nueva igual a la antigua, sin borrar nada.

### Descargar y comparar

- En la página de un proyecto, **Descargar todo (.zip)** baja la última versión de cada archivo con sus carpetas, por ejemplo para entregar a un cliente. Cada carpeta tiene su propio **Descargar .zip**. Para bajar solo algunos, márcalos en la lista y pulsa **Descargar .zip**.
- En el historial de un `.blend`, cada versión muestra su miniatura: púlsala para verla grande y comparar.

### Mi cuenta, actividad y búsqueda

- **Mi cuenta** (tu nombre, abajo a la izquierda): cambia tu contraseña la primera vez que entres. En **Perfil** pones el nombre que ven los demás y tu teléfono (para recibir los avisos por WhatsApp). También ves tus **conexiones de Blender** (puedes revocar la de una PC que ya no uses) y **todos tus bloqueos**, de todos los proyectos, con un botón para liberarlos. Al cambiar la contraseña, Blender deja de estar conectado: genera un código nuevo en la app (**Ajustes → Blender**).
- **Actividad**: quién subió, bloqueó, liberó o movió qué y cuándo. Puedes filtrar por proyecto y por persona.
- **Buscar o ir a…** (arriba; atajo **Ctrl K** o **/**): busca a la vez archivos, proyectos, personas y solicitudes, sin importar mayúsculas ni tildes. También entiende palabras como «clave» o «informe» y te lleva a esa pantalla. Al lado, la campana muestra tus avisos.

### Proyectos, carpetas y papelera

- **Agregar archivos o carpetas** en la página del proyecto sube desde el navegador, sin la app. En la ficha de un archivo, **Subir nueva versión**.
- **Varios a la vez:** en la lista del proyecto marca archivos (o todos) y pulsa **Descargar .zip** o **Mover a la papelera**. Lo bloqueado por otra persona no se toca. En la **Papelera**, marca los que quieras y pulsa **Recuperar los marcados**.
- **Renombrar y borrar carpetas:** en la página del proyecto o en el menú de la izquierda. Al renombrar, los archivos se mueven con su historial y la app los cambia de lugar en cada PC sin volver a bajarlos. Al borrar una carpeta con archivos, van a la **Papelera** del proyecto, desde donde se recuperan.
- **Carpetas vacías:** se crean desde el menú de la izquierda y llegan a cada PC.
- **Borrar un proyecto:** en su página, **Borrar proyecto** (un proyecto del equipo lo borran el administrador o un desarrollador; tu carpeta privada, tú). Se recupera en **Todos los proyectos → Proyectos borrados**. Desaparece también de la app; las copias que ya están en las PCs no se tocan.

### Carpetas privadas

- **Para qué:** tus trabajos locales o lo que ya no usas, sin mezclarlo con los proyectos del equipo. Solo la ves tú (y los administradores).
- **Crear una:** en el menú de la izquierda, **Nueva carpeta privada** (o, al crear un proyecto, marca **Privada: solo para mí**). Sale en **Mis carpetas privadas** y la app la sincroniza como cualquier proyecto.
- **Compartirla:** en su página, **Compartir**: elige a la persona y el permiso. **Visor** la ve y la baja, pero no la cambia; **Editor** además sube, bloquea, mueve y borra. A esa persona le llega un aviso y la ve en **Compartidas conmigo**. Ahí mismo cambias el permiso o **Quitas** a alguien; lo que ya bajó a su PC se queda allí.
- **En la app:** en **Proyectos** cada carpeta privada lleva su etiqueta («Privada», «Compartida por Ana · Visor»). Si eres visor, sus archivos quedan de solo lectura: no hay **Bloquear**, y lo que copies ahí sale en **Cambios** como «Solo lectura» y no se sube: elige otro proyecto tuyo al lado y pulsa **Mover allí**, y ahí ya lo subes. Si te quitan el acceso, la app la deja de sincronizar y avisa; la copia en tu PC se queda.
- Solo quien la creó (o un administrador) la comparte o la borra. Las horas en carpetas privadas cuentan como en cualquier proyecto.

## Notas, solicitudes y avisos

- **Notas.** En un proyecto, cada carpeta tiene **Notas** y cada archivo un botón **Notas** en su ficha. Sirven para dejar indicaciones: «usa la escala real», «la cabina va aparte». Las del proyecto entero están en el botón **Notas** de arriba.
- **Menciones.** Escribe **@** y elige a la persona de la lista (por ejemplo `@ana`). Le llega un aviso. Tu nombre aparece resaltado.
- **Solicitudes.** Son los modelos que te piden. Las crea y las asigna el administrador o un desarrollador; cada una puede tener horas estimadas, fecha de entrega, y el proyecto y la carpeta donde se hace. Si una está libre, pulsa **Tomarla**. Mientras trabajas, marca cuánto llevas (en %). Cuando termines, pulsa **Terminé: enviar a revisión**. Solo quien la pidió (o el administrador) la marca **Resuelta** o la **Devuelve** si falta algo. Si pasa la fecha, sale **Atrasada**. Dentro de cada solicitud se pueden escribir mensajes.
- **Avisos.** Te llega uno cuando te mencionan, cuando te asignan o cambian una solicitud y cuando alguien te pide que liberes un archivo. En la web están en la campana de arriba; en la app, en **Avisos**, y además salen como aviso de Windows. Un pedido de liberar sale arriba, con su botón **Liberar**.
- **Todo esto está también en la app**, en **Solicitudes** y **Avisos**, sin abrir el navegador.
- **Por WhatsApp.** Llegan desde el **+51 982 544 258** (guárdalo como «3D-Vault»). Si pones tu teléfono en **Mi cuenta → Perfil** (con +51), los avisos de solicitudes y menciones también te llegan por WhatsApp. Si pediste una solicitud, además te avisa cuando alguien sube archivos a su carpeta. **Responde (desliza a la derecha) sobre un aviso** y tu respuesta se escribe en esa solicitud. Cuando una que pediste queda por revisar, el mensaje trae los botones **Aprobar** y **Devolver**. Para dejar de recibirlos, quita la marca **Recibir avisos por WhatsApp**. Con **Enviarme un mensaje de prueba** compruebas que llega. Si le escribes al número sin responder a un aviso, te contesta con tus solicitudes abiertas y sus enlaces.
- Las carpetas muestran cuándo se subió lo último que tienen dentro, en la web (**Última subida**) y en la app (**modificado**).

## Mi trabajo: tus horas

Tus horas se cuentan solas: corren mientras tienes un archivo bloqueado, y solo dentro de la jornada (de lunes a viernes, de 9:00 a 18:00, salvo que el administrador la cambie). Si tienes varios bloqueados a la vez, el tiempo se reparte entre ellos. Si el archivo está en la carpeta de una solicitud tuya, las horas se cargan a esa solicitud.

En la web, **Mi trabajo** muestra tu semana por proyecto y por día, y tus solicitudes abiertas con las horas usadas contra las estimadas. Si algo no cuadra (una reunión, trabajo sin bloquear), en **Correcciones** elige el día y el proyecto, escribe las horas (con `-` delante para quitar) y el motivo. Se corrige hoy o un día pasado, no uno que aún no llega. **Mi reporte** muestra tu semana o tu mes.

Por eso también conviene **liberar al terminar**: mientras un archivo siga bloqueado, suma horas cada día de la jornada.

## Sin la app (Mac u otra PC)

Solo la app sincroniza una carpeta. Sin ella, desde la web puedes ver los proyectos y el historial, bajar archivos o un `.zip`, subir archivos con **Agregar archivos o carpetas** en el proyecto o con **Subir nueva versión** en la ficha, y usar solicitudes, avisos y Mi trabajo. Antes de subir una versión nueva, bloquea el archivo en su ficha.

## Preguntas frecuentes

**¿Puedo cerrar la ventana?** Sí. La app sigue en marcha junto al reloj. Para detenerla del todo: clic derecho en el cubo → **Cerrar 3D-Vault**.

**Blender no deja guardar: dice que el archivo es de solo lectura.** No lo tienes bloqueado: los archivos que no editas quedan de solo lectura para que no los cambies sin querer. En **Archivos**, pulsa **Bloquear** y en Blender usa **Archivo → Revertir**.

**El cubo está rojo.** Abre la ventana: **Inicio** dice qué pasa. Si es la red, se reintenta sola.

**Me pide entrar de nuevo.** Tu sesión ya no es válida (cambiaste la contraseña o el administrador desactivó la cuenta). Escribe tu usuario y contraseña. Tus archivos siguen en tu carpeta.

**Borré un archivo sin querer.** En **Cambios**, pulsa **Recuperar**.

**Quiero borrarlo de verdad.** Bórralo de tu carpeta y en **Cambios** pulsa **Borrar en 3D-Vault**; si son varios, márcalos (o **Marcar todo**) y pulsa **Borrar N archivos en 3D-Vault**. Desaparece para todos y queda en la **Papelera** del proyecto.

**Le cambié el nombre a un archivo.** En **Cambios**, pulsa **Mover también en 3D-Vault**: conserva todas sus versiones.

**Antes sincronizaba desde el navegador. ¿Qué pasa con esa carpeta?** El navegador ya no sincroniza y la app no mira esa carpeta, pero no se borra. Si quieres que la app use esa misma carpeta, pide ayuda al administrador: lo que es igual al servidor se queda sin volver a bajarse, lo que cambiaste se guarda como copia `*.conflicto-*` y lo que no está en el servidor sale en **Cambios** como **Nuevo**. **No copies la carpeta anterior encima de la nueva**: podrías subir versiones antiguas.

**¿Cómo actualizo la app?** No hace falta: se actualiza sola mientras está abierta. Si tu app es anterior al 16 de diciembre de 2026, baja el `3D-Vault.exe` nuevo de **App de escritorio** y ábrelo una vez: cierra la versión anterior y la reemplaza, y desde ahí se actualiza sola.

**Se me llena el disco.** En **Proyectos**, desmarca los proyectos que no uses o pulsa **Carpetas** y desmarca las carpetas que no uses. Siguen en el servidor.

### Elegir qué carpetas bajar

1. En **Proyectos** (o en **Archivos**, en la fila del proyecto), pulsa **Carpetas**.
2. Desmarca las carpetas que no usas, por ejemplo los renders. Junto a cada una ves lo que pesa, y abajo cuánto quedará en tu PC.
3. Pulsa **Guardar**. Lo desmarcado no se baja, y si ya estaba en tu PC se quita en unos segundos. Los archivos con cambios sin subir o bloqueados por ti se quedan hasta que los subas.

Cada PC elige las suyas. Para volver a tener una carpeta, márcala otra vez. Si guardas un archivo nuevo en una carpeta desmarcada, sale en **Cambios**; cuando lo subes, se quita de tu PC como el resto de esa carpeta (sigue en 3D-Vault).

**¿Funciona en Mac?** La app es solo para Windows. En Mac, usa la web: ver [Sin la app](#sin-la-app-mac-u-otra-pc).
