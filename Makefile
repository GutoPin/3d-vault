.PHONY: test test-race vet build-server build-drivefake build-desktop build-desktop-windows e2e-desktop e2e-desktop-lote build-measure check test-web e2e test-blender test-blender-e2e guia-pdf deploy

# Limitado a 2 núcleos y prioridad baja: la máquina de desarrollo es modesta.
LIMITS := GOMAXPROCS=2 nice -n 19
GOBUILD := CGO_ENABLED=0 $(LIMITS) go build -p 1

test:
	$(LIMITS) go test -p 1 -parallel 2 ./...

# Pesado: compila todo con el detector de carreras. Pasa PKG=./internal/vault para
# limitarlo a un paquete.
PKG ?= ./...
test-race:
	$(LIMITS) go test -race -p 1 -parallel 2 $(PKG)

vet:
	$(LIMITS) go vet ./...

build-server:
	$(GOBUILD) -o bin/3dvault-server ./cmd/3dvault-server

build-desktop:
	$(GOBUILD) -o bin/3dvault-desktop ./cmd/3dvault-desktop

# La app de escritorio para Windows. -H windowsgui: sin consola negra detrás.
# SERVER fija la dirección que se propone al entrar.
VERSION ?= $(shell git describe --always --dirty 2>/dev/null || echo dev)
SERVER ?= https://3drepositorio.codeadevelopment.com
build-desktop-windows:
	GOOS=windows GOARCH=amd64 $(GOBUILD) -trimpath -ldflags="-s -w -H windowsgui -X main.version=$(VERSION) -X main.defaultServer=$(SERVER)" -o bin/3D-Vault.exe ./cmd/3dvault-desktop

e2e-desktop: build-server build-drivefake build-desktop
	cd web/e2e && npm ci --silent && nice -n 19 node desktop.e2e.mjs

# Solo subir y borrar varios a la vez desde Cambios (más corta que e2e-desktop).
e2e-desktop-lote: build-server build-drivefake build-desktop
	cd web/e2e && npm ci --silent && nice -n 19 node desktop-lote.e2e.mjs

# Google Drive falso para las pruebas de extremo a extremo.
build-drivefake:
	$(GOBUILD) -o bin/drivefake ./cmd/drivefake

build-measure:
	$(GOBUILD) -o bin/cdcmeasure ./cmd/cdcmeasure

# Núcleo de la sincronización web (SHA-256 y subida a Drive). Requiere Node.
test-web:
	node --test web/sync_test.mjs

# Dos navegadores contra un servidor real. Requiere Node y Chromium (ver web/e2e).
e2e: build-server build-drivefake
	cd web/e2e && npm ci --silent && nice -n 19 node sync.e2e.mjs

# Complemento de Blender. PY necesita numpy; la prueba dentro de Blender, además,
# el módulo bpy (pip install bpy, Python 3.13).
PY ?= python3
test-blender:
	$(PY) -m unittest web/blender/test_vault.py

test-blender-e2e: build-server build-drivefake
	nice -n 19 $(PY) web/blender/test_addon_blender.py

# PDF de la guía para modeladores, desde docs/guia-modeladores/guia.html.
guia-pdf:
	cd web/e2e && npm ci --silent && node guia-pdf.mjs

check: vet test

# Actualiza el VPS con lo que está en main en GitHub: copia de seguridad, git pull y
# reconstrucción. El .env, el override y los datos del VPS no se tocan, y se detiene
# si un paso falla o si Drive no está conectado en el .env. Otro servidor: make deploy VPS=usuario@ip
VPS ?= root@3drepositorio.codeadevelopment.com
deploy:
	ssh -t $(VPS) 'set -e; cd ~/3d-vault/deploy; grep -q "^GOOGLE_DRIVE_OAUTH_REFRESH_TOKEN=." .env || { echo "Falta conectar Google Drive: sigue docs/DESPLIEGUE_VPS.md, Pasar a Google Drive"; exit 1; }; docker compose exec -T server 3dvault-server backup --to /backup; git pull --ff-only origin main; docker compose up -d --build; docker compose ps'
