# Hardened distroless container image for the NeoPush Scheduler component.
FROM golang:1.26-alpine AS builder

WORKDIR /src
RUN apk add --no-cache ca-certificates

COPY go.mod go.sum ./
RUN go mod download

COPY . .
ARG TARGETOS=linux
ARG TARGETARCH=amd64
RUN CGO_ENABLED=0 GOOS=${TARGETOS} GOARCH=${TARGETARCH} \
    go build -trimpath -tags timetzdata -ldflags="-s -w" -o /out/neopush ./cmd/neopush

FROM gcr.io/distroless/static-debian12:nonroot

LABEL org.opencontainers.image.title="neopush-scheduler" \
      org.opencontainers.image.component="scheduler" \
      org.opencontainers.image.source="https://github.com/oatapp/neopush"

COPY --from=builder /out/neopush /usr/local/bin/neopush
COPY --chown=65532:65532 deploy/config/scheduler.toml /etc/neopush/scheduler.toml

USER 65532:65532
EXPOSE 9090
ENTRYPOINT ["/usr/local/bin/neopush"]
CMD ["--mode=scheduler", "--config=/etc/neopush/scheduler.toml"]
