# Hardened distroless container image for running NeoPush database schema migrations.
FROM golang:1.26-alpine AS builder

WORKDIR /src
RUN apk add --no-cache ca-certificates

COPY go.mod go.sum ./
RUN go mod download

COPY . .
ARG TARGETOS=linux
ARG TARGETARCH=amd64
RUN CGO_ENABLED=0 GOOS=${TARGETOS} GOARCH=${TARGETARCH} \
    go build -trimpath -tags timetzdata -ldflags="-s -w" -o /out/migrate ./cmd/migrate

FROM gcr.io/distroless/static-debian12:nonroot

LABEL org.opencontainers.image.title="neopush-migrate" \
      org.opencontainers.image.component="migrate" \
      org.opencontainers.image.source="https://github.com/oatapp/neopush"

COPY --from=builder /out/migrate /usr/local/bin/migrate
COPY --chown=65532:65532 deploy/config/migrate.toml /etc/neopush/migrate.toml

USER 65532:65532
ENTRYPOINT ["/usr/local/bin/migrate"]
CMD ["up", "--config=/etc/neopush/migrate.toml"]
