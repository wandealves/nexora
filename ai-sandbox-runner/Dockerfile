# syntax=docker/dockerfile:1
FROM golang:1.27.5-alpine AS build
WORKDIR /src
COPY go.mod ./
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/runner ./cmd/runner \
 && mkdir -p /out/workspaces

FROM gcr.io/distroless/static-debian13:nonroot
COPY --from=build /out/runner /usr/local/bin/runner
# Ponto de montagem do volume dos workspaces, com dono 1000: um volume novo
# herda essa permissão e o sandbox (também usuário 1000) grava nele.
COPY --from=build --chown=1000:1000 /out/workspaces /workspaces
USER 1000:1000
EXPOSE 8100
ENTRYPOINT ["/usr/local/bin/runner"]
