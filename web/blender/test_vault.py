"""Pruebas del núcleo del complemento de Blender, sin Blender.

Uso: make test-blender.
"""

import hashlib
import http.server
import json
import os
import sys
import tempfile
import threading
import unittest

sys.path.insert(0, os.path.join(os.path.dirname(__file__), "three_d_vault"))
import vault  # noqa: E402


class Session(http.server.BaseHTTPRequestHandler):
    """Imita una sesión resumable de Drive: la primera pieza guarda la mitad y falla."""

    stored = b""
    failed = False

    def do_PUT(self):
        body = self.rfile.read(int(self.headers.get("Content-Length") or 0))
        rng = self.headers["Content-Range"]
        total = int(rng.split("/")[1])
        if not rng.startswith("bytes */"):
            if int(rng.split(" ")[1].split("-")[0]) != len(Session.stored):
                return self._send(400)
            if not Session.failed:
                Session.failed = True
                Session.stored += body[: len(body) // 2]
                return self._send(503)
            Session.stored += body
        if len(Session.stored) < total:
            return self._send(308, {"Range": f"bytes=0-{len(Session.stored) - 1}"} if Session.stored else {})
        self._send(200, {"Content-Type": "application/json"}, json.dumps({"id": "f1", "sha256Checksum": hashlib.sha256(Session.stored).hexdigest()}).encode())

    def _send(self, code, headers=None, body=b""):
        self.send_response(code)
        for k, v in (headers or {}).items():
            self.send_header(k, v)
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)

    def log_message(self, *args):
        pass


class UploadTest(unittest.TestCase):
    def test_pieces_and_resume_after_cut(self):
        old, vault.PIECE = vault.PIECE, 256 << 10
        srv = http.server.ThreadingHTTPServer(("127.0.0.1", 0), Session)
        threading.Thread(target=srv.serve_forever, daemon=True).start()
        try:
            data = os.urandom((256 << 10) * 2 + 1000)
            with tempfile.NamedTemporaryFile(delete=False) as f:
                f.write(data)
            seen = []
            got = vault.upload_to_drive(f"http://127.0.0.1:{srv.server_port}/s", f.name, len(data), seen.append)
            self.assertEqual(got["sha256Checksum"], hashlib.sha256(data).hexdigest())
            self.assertEqual(Session.stored, data)
            self.assertEqual(seen[-1], len(data))
        finally:
            vault.PIECE = old
            srv.shutdown()
            os.remove(f.name)


class Download(http.server.BaseHTTPRequestHandler):
    """Sirve una versión; la primera respuesta se corta a la mitad."""

    data = b""
    ranges = []

    def do_GET(self):
        rng = self.headers.get("Range") or ""
        Download.ranges.append(rng)
        start = int(rng[6:-1]) if rng else 0
        body = Download.data[start:]
        self.send_response(206 if start else 200)
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        if len(Download.ranges) == 1:
            self.wfile.write(body[: len(body) // 2])
            self.wfile.flush()
            self.connection.shutdown(2)
            return
        self.wfile.write(body)

    def log_message(self, *args):
        pass


class DownloadTest(unittest.TestCase):
    def test_resumes_cut_download(self):
        Download.data = os.urandom(3 << 20)
        srv = http.server.ThreadingHTTPServer(("127.0.0.1", 0), Download)
        threading.Thread(target=srv.serve_forever, daemon=True).start()
        old_sleep, vault.time.sleep = vault.time.sleep, lambda _s: None
        try:
            with tempfile.TemporaryDirectory() as tmp:
                v = vault.Vault(vault.Api(f"http://127.0.0.1:{srv.server_port}", "t", "pc", "PC"))
                dest = os.path.join(tmp, "a.blend")
                v._write(1, hashlib.sha256(Download.data).hexdigest(), len(Download.data), dest, None)
                with open(dest, "rb") as f:
                    self.assertEqual(f.read(), Download.data)
                self.assertEqual(Download.ranges, ["", f"bytes={(3 << 20) // 2}-"])
                self.assertEqual(os.listdir(tmp), ["a.blend"])
        finally:
            vault.time.sleep = old_sleep
            srv.shutdown()


class HelpersTest(unittest.TestCase):
    def test_code_round_trip(self):
        import base64
        raw = json.dumps({"s": "https://x.example/", "t": "tok", "c": "id", "n": "PC de Ana"}).encode()
        code = "3DV1:" + base64.urlsafe_b64encode(raw).decode().rstrip("=")
        self.assertEqual(vault.parse_code(code), {"server": "https://x.example", "token": "tok", "client_id": "id", "client_name": "PC de Ana"})
        with self.assertRaises(vault.VaultError):
            vault.parse_code("hola")

    def test_locate(self):
        projects = [{"id": 1, "name": "Camiones"}, {"id": 2, "name": "Mina: Norte"}]
        root = tempfile.gettempdir()
        p, path = vault.locate(os.path.join(root, "3D-Vault", "camiones", "modelos", "a.blend"), projects)
        self.assertEqual((p["id"], path), (1, "modelos/a.blend"))
        p, path = vault.locate(os.path.join(root, "3D-Vault", "Mina_ Norte", "b.blend"), projects)
        self.assertEqual((p["id"], path), (2, "b.blend"))
        self.assertEqual(vault.locate(os.path.join(root, "otro", "c.blend"), projects), (None, None))

    def test_project_root_of(self):
        root = os.path.join(tempfile.gettempdir(), "3D-Vault", "Camiones")
        self.assertEqual(vault.project_root_of(os.path.join(root, "escenas", "a.blend"), "escenas/a.blend"), root)

    def test_link_problem(self):
        with tempfile.TemporaryDirectory() as tmp:
            sync = os.path.join(tmp, "3D-Vault")
            master = os.path.join(sync, "Camiones", "maestros", "camion.blend")
            other = os.path.join(sync, "Biblioteca", "roca.blend")
            for p in (master, other):
                os.makedirs(os.path.dirname(p))
                open(p, "wb").close()
            self.assertIsNone(vault.link_problem("//../maestros/camion.blend", master, sync))
            self.assertIsNone(vault.link_problem("//../../Biblioteca/roca.blend", other, sync))
            self.assertEqual(vault.link_problem(master, master, sync), "absolute")
            self.assertEqual(vault.link_problem("//../maestros/grua.blend", os.path.join(sync, "Camiones", "maestros", "grua.blend"), sync), "missing")
            self.assertEqual(vault.link_problem("//../../../fuera.blend", os.path.join(tmp, "fuera.blend"), sync), "outside")


if __name__ == "__main__":
    unittest.main()
