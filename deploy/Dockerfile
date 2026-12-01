# Se construye desde la raíz del repositorio; docker-compose.yml ya lo indica.
FROM golang:1.27-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd ./cmd
COPY internal ./internal
COPY web ./web
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/3dvault-server ./cmd/3dvault-server
# La app de escritorio para Windows, que el servidor ofrece en /descargar.
ARG APP_SERVER=https://3drepositorio.codeadevelopment.com
RUN CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -trimpath -ldflags="-s -w -H windowsgui -X main.defaultServer=${APP_SERVER}" -o /out/3D-Vault.exe ./cmd/3dvault-desktop
# Las carpetas se crean aquí porque la imagen final no tiene shell. Un volumen nuevo
# hereda este dueño, de modo que el servidor no necesita ejecutarse como root.
RUN mkdir -p /out/data /out/backup && chown 65532:65532 /out/data /out/backup

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/3dvault-server /usr/local/bin/3dvault-server
COPY --from=build /out/3D-Vault.exe /usr/local/share/3dvault/3D-Vault.exe
COPY --from=build --chown=65532:65532 /out/data /data
COPY --from=build --chown=65532:65532 /out/backup /backup
ENV DATA_DIR=/data LISTEN_ADDR=:8080 DESKTOP_APP=/usr/local/share/3dvault/3D-Vault.exe
EXPOSE 8080
HEALTHCHECK --interval=30s --timeout=6s --start-period=10s CMD ["/usr/local/bin/3dvault-server", "healthcheck"]
ENTRYPOINT ["/usr/local/bin/3dvault-server"]
CMD ["serve"]
