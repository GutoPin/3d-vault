"""Núcleo del complemento: protocolo de 3D-Vault sin bpy, para poder probarlo.

Habla con la API del servidor. El contenido vive en Google Drive: se sube
directamente a Google, con una sesión que crea el servidor, y se baja a través
del servidor en un solo flujo que se reanuda si se corta.
"""

import base64
import http.client
import hashlib
import json
import os
import re
import shutil
import ssl
import time
import unicodedata
import urllib.error
import urllib.parse
import urllib.request

# Lo que se envía por petición a Drive: múltiplo de 256 KiB, como pide Google.
PIECE = 64 << 20
READ_BLOCK = 8 << 20
RETRIES = 5


class VaultError(Exception):
    def __init__(self, message, status=0, body=None):
        super().__init__(message)
        self.status = status
        self.body = body or {}


# ---------- archivos ----------

ZSTD_MAGIC = b"\x28\xb5\x2f\xfd"


def is_compressed(path):
    """Si el .blend se guardó con Comprimir. Medido en Blender 5.2: comprimido,
    una edición de geometría cambia casi todo el archivo; sin comprimir, ~1 %."""
    with open(path, "rb") as f:
        return f.read(4) == ZSTD_MAGIC


def file_sha256(path, progress=None):
    h = hashlib.sha256()
    done = 0
    with open(path, "rb") as f:
        for block in iter(lambda: f.read(READ_BLOCK), b""):
            h.update(block)
            done += len(block)
            if progress:
                progress(done)
    return h.hexdigest()


def _received(headers):
    """Cuánto tiene ya una sesión de Drive, según la cabecera Range de un 308."""
    got = headers.get("Range")
    return int(got.rsplit("-", 1)[1]) + 1 if got else 0


def _drive_put(session, data, content_range, ctx, timeout):
    """Una petición a la sesión de Drive. Devuelve (archivo, recibido): archivo
    cuando la subida terminó; si no, cuántos bytes tiene Google."""
    req = urllib.request.Request(session, data=data, method="PUT", headers={"Content-Range": content_range})
    try:
        with urllib.request.urlopen(req, timeout=timeout, context=ctx) as res:
            return json.loads(res.read()), None
    except urllib.error.HTTPError as err:
        if err.code == 308:  # Falta el resto.
            return None, _received(err.headers)
        if 400 <= err.code < 500:
            raise VaultError(f"Google Drive rechazó la subida ({err.code}).", err.code) from err
        raise


def upload_to_drive(session, path, size, progress=None, ctx=None, timeout=300):
    """Sube el archivo a una sesión resumable creada por el servidor, sin token:
    la URL basta. Si una pieza falla, pregunta cuánto llegó y sigue desde ahí."""
    offset, retries = 0, 0
    with open(path, "rb") as f:
        while True:
            try:
                f.seek(offset)
                data = f.read(PIECE)
                rng = f"bytes {offset}-{offset + len(data) - 1}/{size}" if size else "bytes */0"
                done, got = _drive_put(session, data, rng, ctx, timeout)
                if done is not None:
                    if progress:
                        progress(size)
                    return done
                offset, retries = got, 0
                if progress:
                    progress(offset)
                continue
            except (urllib.error.URLError, TimeoutError, OSError):
                retries += 1
                if retries > RETRIES:
                    raise VaultError("No se pudo subir a Google Drive. Revisa la conexión y prueba otra vez.")
            time.sleep(retries)
            try:
                done, got = _drive_put(session, None, f"bytes */{size}", ctx, timeout)
                if done is not None:
                    return done
                offset = got
            except (urllib.error.URLError, TimeoutError, OSError):
                pass  # Se vuelve a intentar desde el último punto conocido.


def manifest_version(text):
    """La versión de un blender_manifest.toml."""
    m = re.search(r'(?m)^version\s*=\s*"([^"]+)"', text)
    return m.group(1) if m else ""


def own_version():
    with open(os.path.join(os.path.dirname(os.path.abspath(__file__)), "blender_manifest.toml"), encoding="utf-8") as f:
        return manifest_version(f.read())


def user_agent():
    ua = "3D-Vault Blender/" + (own_version() or "0")
    try:
        import bpy  # noqa: PLC0415: fuera de Blender (pruebas) no está

        ua += f" (Blender {bpy.app.version_string})"
    except (ImportError, AttributeError):
        pass
    return ua


# ---------- conexión ----------

CODE_PREFIX = "3DV1:"


def parse_code(code):
    """Lee el código de conexión que genera Mi repositorio 3D."""
    code = code.strip()
    if not code.startswith(CODE_PREFIX):
        raise VaultError("El código no es de 3D-Vault. Cópialo de nuevo desde Mi repositorio 3D.")
    try:
        raw = code[len(CODE_PREFIX):]
        data = json.loads(base64.urlsafe_b64decode(raw + "=" * (-len(raw) % 4)))
        return {"server": data["s"].rstrip("/"), "token": data["t"], "client_id": data["c"], "client_name": data["n"]}
    except (ValueError, KeyError) as err:
        raise VaultError("El código está incompleto. Cópialo de nuevo desde Mi repositorio 3D.") from err


def _ssl_context():
    try:
        import certifi  # Blender lo incluye

        return ssl.create_default_context(cafile=certifi.where())
    except ImportError:
        return ssl.create_default_context()


class Api:
    def __init__(self, server, token, client_id, client_name, timeout=60):
        self.server = server.rstrip("/")
        self.headers = {
            "Authorization": "Bearer " + token,
            "X-Client-Id": client_id,
            "X-Client-Name": urllib.parse.quote(client_name),
            # El servidor lee de aquí la versión, para mostrar en la web quién tiene
            # el complemento desactualizado.
            "User-Agent": user_agent(),
        }
        self.timeout = timeout
        self.ctx = _ssl_context() if self.server.startswith("https:") else None
        # Google siempre va por https; en las pruebas, el Drive falso va por http.
        self.drive_ctx = _ssl_context()

    @classmethod
    def from_code(cls, code):
        c = parse_code(code)
        return cls(c["server"], c["token"], c["client_id"], c["client_name"])

    def request(self, method, path, body=None, raw=False):
        headers = dict(self.headers)
        data = None
        if isinstance(body, (bytes, bytearray)):
            data = bytes(body)
            headers["Content-Type"] = "application/octet-stream"
        elif body is not None:
            data = json.dumps(body).encode()
            headers["Content-Type"] = "application/json"
        req = urllib.request.Request(self.server + path, data=data, method=method, headers=headers)
        try:
            with urllib.request.urlopen(req, timeout=self.timeout, context=self.ctx) as res:
                payload = res.read()
        except urllib.error.HTTPError as err:
            raise self.error(err) from err
        except (urllib.error.URLError, TimeoutError, OSError) as err:
            raise VaultError(f"No se pudo conectar con {self.server}: {getattr(err, 'reason', err)}") from err
        if raw:
            return payload
        return json.loads(payload) if payload else None

    def error(self, err):
        """El VaultError de una respuesta de error del servidor."""
        try:
            info = json.loads(err.read() or b"{}")
        except ValueError:
            info = {}
        if err.code == 401:
            return VaultError("La conexión ya no es válida. Genera un código nuevo en Mi repositorio 3D.", 401, info)
        return VaultError(info.get("message") or f"Error {err.code} del servidor.", err.code, info)

    def download(self, version_id, offset=0):
        """Abre la descarga de una versión desde el byte offset."""
        headers = dict(self.headers)
        if offset:
            headers["Range"] = f"bytes={offset}-"
        req = urllib.request.Request(f"{self.server}/api/versions/{version_id}/download", headers=headers)
        return urllib.request.urlopen(req, timeout=self.timeout, context=self.ctx)


# ---------- archivos del proyecto ----------

def key_of(path):
    """Aproxima path_key del servidor: NFC y sin mayúsculas."""
    return unicodedata.normalize("NFC", path).casefold()


def safe_name(name):
    """El nombre de la carpeta de un proyecto, igual que safeName en app.js."""
    out = "".join("_" if c in '<>:"/\\|?*' or ord(c) < 32 else c for c in name).rstrip(". ")
    return out or "proyecto"


def locate(filepath, projects):
    """Proyecto y ruta dentro de él de un archivo de la carpeta sincronizada.

    El proyecto es la carpeta antepasada más alta que se llama como uno.
    """
    parts = os.path.normpath(os.path.abspath(filepath)).split(os.sep)
    by_folder = {key_of(safe_name(p["name"])): p for p in projects if not p.get("archived")}
    for i, part in enumerate(parts[:-1]):
        project = by_folder.get(key_of(part))
        if project:
            return project, "/".join(parts[i + 1:])
    return None, None


def project_root_of(filepath, asset_path):
    """La carpeta del proyecto en esta PC: la ruta del archivo sin su ruta en el proyecto."""
    full = os.path.normpath(os.path.abspath(filepath))
    rel = os.path.normpath(asset_path.replace("/", os.sep))
    return full[: len(full) - len(rel)].rstrip(os.sep)


def inside(path, folder):
    """Si path está dentro de folder, sin distinguir mayúsculas en Windows."""
    path = os.path.normcase(os.path.normpath(os.path.abspath(path)))
    folder = os.path.normcase(os.path.normpath(os.path.abspath(folder)))
    return path.startswith(folder.rstrip(os.sep) + os.sep)


def link_problem(raw, absolute, sync_root):
    """Por qué un archivo enlazado no se verá en otra PC, o None si está bien.

    raw es la ruta tal como la guarda Blender ("//" si es relativa) y absolute,
    la misma ya resuelta. sync_root es la carpeta de 3D-Vault de esta PC, que
    contiene una carpeta por proyecto: un enlace a otro proyecto también vale.
    """
    if not inside(absolute, sync_root):
        return "outside"
    if not os.path.isfile(absolute):
        return "missing"
    if not raw.startswith("//"):
        return "absolute"
    return None


def conflict_name(path, username):
    folder, name = os.path.split(path)
    stem, ext = os.path.splitext(name)
    return os.path.join(folder, f"{stem}.conflicto-{username}-{time.strftime('%Y%m%d-%H%M')}{ext}")


class Vault:
    """Operaciones sobre un archivo local, con la misma identidad que Mi repositorio 3D."""

    def __init__(self, api):
        self.api = api
        self._me = None
        self._sha = {}  # ruta → (tamaño, fecha, sha): un .blend grande no se recalcula sin cambios

    def me(self):
        if self._me is None:
            self._me = self.api.request("GET", "/api/me")
        return self._me

    def local_sha(self, path):
        st = os.stat(path)
        hit = self._sha.get(path)
        if hit and hit[:2] == (st.st_size, st.st_mtime_ns):
            return hit[2]
        sha = file_sha256(path)
        self._sha[path] = (st.st_size, st.st_mtime_ns, sha)
        return sha

    def status(self, path):
        """Estado de un archivo frente al servidor."""
        projects = self.api.request("GET", "/api/projects")["projects"]
        project, asset_path = locate(path, projects)
        if not project:
            names = ", ".join(safe_name(p["name"]) for p in projects) or "ninguno"
            raise VaultError(f"Este archivo no está en la carpeta de un proyecto. Proyectos: {names}.")
        snap = self.api.request("GET", f"/api/projects/{project['id']}/snapshot")
        key = key_of(asset_path)
        asset = next((a for a in snap["assets"] if key_of(a["path"]) == key), None)
        st = {"project": project, "path": asset_path, "asset": asset, "lock": None, "local_version": None,
              "compressed": path.lower().endswith(".blend") and is_compressed(path)}
        if not asset:
            st["state"] = "new"
            return st
        me = self.me()
        lock = asset.get("lock")
        st["lock"] = lock
        st["locked_by_me"] = bool(lock and lock["user_id"] == me["id"] and lock["client_id"] == self.api.headers["X-Client-Id"])
        st["locked_by_me_elsewhere"] = bool(lock and lock["user_id"] == me["id"] and not st["locked_by_me"])
        sha = self.local_sha(path)
        versions = self.api.request("GET", f"/api/assets/{asset['id']}/versions")["versions"]
        st["versions"] = sorted(versions, key=lambda v: -v["number"])
        if sha == asset["file_sha256"]:
            st["state"] = "current"
            st["local_version"] = asset["head_version"]
            st["local_version_id"] = asset["head_version_id"]
            return st
        older = next((v for v in versions if v["file_sha256"] == sha), None)
        if older:
            st["state"] = "outdated"
            st["local_version"] = older["number"]
            st["local_version_id"] = older["id"]
        else:
            st["state"] = "modified"
        return st

    def links(self, asset_id):
        """Lo que usa un archivo y quién lo usa, según el servidor."""
        return self.api.request("GET", f"/api/assets/{asset_id}/links")

    def libraries(self, st, filepath, libs):
        """Estado de los .blend enlazados por el archivo abierto.

        libs es una lista de (nombre, ruta como la guarda Blender, ruta absoluta).
        Cada resultado lleva "problem" (ver link_problem) y, si el archivo está
        en una carpeta de 3D-Vault, "status" con su estado frente al servidor.
        """
        sync_root = os.path.dirname(project_root_of(filepath, st["path"]))
        out = []
        for name, raw, absolute in libs:
            item = {"name": name, "raw": raw, "path": absolute, "problem": link_problem(raw, absolute, sync_root), "status": None, "error": None}
            if item["problem"] in (None, "absolute"):
                try:
                    item["status"] = self.status(absolute)
                except VaultError as err:
                    item["error"] = str(err)
            out.append(item)
        return out

    def addon_update(self):
        """La versión del complemento que entrega el servidor, si es otra."""
        server = self.api.request("GET", "/blender/version", raw=True).decode().strip()
        return server if server and server != own_version() else None

    def download_addon(self, dest):
        """Baja el complemento que entrega el servidor a dest (un .zip)."""
        data = self.api.request("GET", "/blender/3dvault.zip", raw=True)
        if not data.startswith(b"PK"):
            raise VaultError("El servidor no devolvió el complemento. Bájalo desde Mi repositorio 3D en la web.")
        with open(dest, "wb") as f:
            f.write(data)
        return dest

    def request_unlock(self, st):
        return self.api.request("POST", f"/api/assets/{st['asset']['id']}/request-unlock")

    def lock(self, st, takeover=False):
        return self.api.request("POST", f"/api/assets/{st['asset']['id']}/lock", {"takeover": takeover})

    def unlock(self, st):
        return self.api.request("DELETE", f"/api/assets/{st['asset']['id']}/lock")

    def upload(self, path, st, comment, release, progress=None):
        """Sube el archivo a Drive, salvo que el servidor ya tenga ese contenido,
        y confirma la versión."""
        if len(comment.strip()) < 3:
            raise VaultError("Escribe un comentario de al menos 3 letras.")
        asset = st["asset"]
        if asset and not st.get("locked_by_me"):
            raise VaultError("Bloquea el archivo antes de subirlo, para no reemplazar el trabajo de otro.")
        size = os.path.getsize(path)
        sha = file_sha256(path, lambda n: progress and progress("Analizando", n, size))
        content = {"sha256": sha, "size_bytes": size}
        up = self.api.request("POST", "/api/uploads", {**content, "path": st["path"]})
        if not up["exists"]:
            f = upload_to_drive(up["session_url"], path, size, lambda n: progress and progress("Subiendo", n, size), self.api.drive_ctx)
            # Por ejemplo, si Blender guardó justo durante la subida.
            if f.get("sha256Checksum") and f["sha256Checksum"] != sha:
                raise VaultError("El archivo cambió mientras se subía. Vuelve a intentarlo.")
            content["drive_file_id"] = f["id"]

        if asset:
            # Con el bloqueo nadie pudo subir encima, así que la base es la última.
            result = self.api.request("POST", f"/api/assets/{asset['id']}/versions", {
                **content, "base_version": asset["head_version"], "comment": comment.strip(), "release_lock": release,
            })
        else:
            result = self.api.request("POST", "/api/assets", {
                **content, "project_id": st["project"]["id"], "path": st["path"], "comment": comment.strip(),
            })
        self._sha[path] = (os.stat(path).st_size, os.stat(path).st_mtime_ns, sha)
        return {"version": result["version"]["number"], "no_changes": result["no_changes"], "uploaded": not up["exists"]}

    def update(self, path, st, progress=None):
        """Baja la última versión en lugar del archivo local. Si el local tiene
        cambios que el servidor no tiene, antes lo guarda como *.conflicto-*.
        Devuelve la ruta de esa copia."""
        asset = st["asset"]
        copy = None
        if st["state"] == "modified":
            copy = conflict_name(path, self.me()["username"])
            shutil.copy2(path, copy)
        self._write(asset["head_version_id"], asset["file_sha256"], asset["size_bytes"], path, progress)
        return copy

    def download_version(self, path, st, version, dest, progress=None):
        """Baja una versión cualquiera a dest, para abrirla aparte sin tocar el
        archivo de trabajo."""
        os.makedirs(os.path.dirname(dest), exist_ok=True)
        self._write(version["id"], version["file_sha256"], version["size_bytes"], dest, progress)
        return dest

    def _write(self, version_id, sha, size, dest, progress):
        """Baja una versión a dest de forma atómica. Si la conexión se corta,
        sigue desde donde quedó."""
        tmp = dest + ".descarga.tmp"
        file_hash = hashlib.sha256()
        done, retries = 0, 0
        try:
            with open(tmp, "wb") as out:
                while True:
                    try:
                        with self.api.download(version_id, done) as res:
                            if done and res.status != 206:
                                raise VaultError("El servidor no siguió la descarga donde quedó.")
                            for block in iter(lambda: res.read(1 << 20), b""):
                                file_hash.update(block)
                                out.write(block)
                                done += len(block)
                                retries = 0
                                if progress:
                                    progress("Descargando", done, size)
                        if done >= size:
                            break
                    # Un cuerpo cortado llega como IncompleteRead, que no es OSError.
                    except (urllib.error.URLError, TimeoutError, OSError, http.client.HTTPException) as err:
                        if isinstance(err, urllib.error.HTTPError) and err.code < 500:
                            raise self.api.error(err) from err
                    retries += 1
                    if retries > RETRIES:
                        raise VaultError("La descarga se cortó varias veces. Revisa la conexión y prueba otra vez.")
                    time.sleep(retries)
                out.flush()
                os.fsync(out.fileno())
            if done != size or file_hash.hexdigest() != sha:
                raise VaultError("El archivo descargado no coincide con el del servidor.")
            os.replace(tmp, dest)
        finally:
            if os.path.exists(tmp):
                os.remove(tmp)
