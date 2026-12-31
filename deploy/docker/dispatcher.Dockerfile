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
    go build -trimpath -tags timetzdata -ldflags="-s -w" -o /out/dispatcher ./cmd/dispatcher

FROM gcr.io/distroless/static-debian12:nonroot

LABEL org.opencontainers.image.title="neopush-dispatcher" \
      org.opencontainers.image.component="dispatcher" \
      org.opencontainers.image.source="https://github.com/oatapp/neopush"

COPY --from=builder /out/dispatcher /usr/local/bin/dispatcher
COPY --chown=65532:65532 deploy/config/dispatcher.toml /etc/neopush/dispatcher.toml

USER 65532:65532
EXPOSE 9090
ENTRYPOINT ["/usr/local/bin/dispatcher"]
CMD ["--config=/etc/neopush/dispatcher.toml"]
