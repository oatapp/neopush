# Hardened distroless container image for the NeoPush Offline Vendor Dispatcher component.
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

LABEL org.opencontainers.image.title="neopush-dispatcher" \
      org.opencontainers.image.component="dispatcher" \
      org.opencontainers.image.source="https://github.com/oatapp/neopush"

COPY --from=builder /out/neopush /usr/local/bin/neopush
COPY --chown=65532:65532 deploy/config/dispatcher.toml /etc/neopush/dispatcher.toml

USER 65532:65532
EXPOSE 9090
ENTRYPOINT ["/usr/local/bin/neopush"]
CMD ["--mode=dispatcher", "--config=/etc/neopush/dispatcher.toml"]
