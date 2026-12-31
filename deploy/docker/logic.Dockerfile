# Hardened distroless container image for the NeoPush Logic & /v1 S2S API component.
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

LABEL org.opencontainers.image.title="neopush-logic" \
      org.opencontainers.image.component="logic" \
      org.opencontainers.image.source="https://github.com/oatapp/neopush"

COPY --from=builder /out/neopush /usr/local/bin/neopush
COPY --chown=65532:65532 deploy/config/logic.toml /etc/neopush/logic.toml

USER 65532:65532
EXPOSE 8080 9090
ENTRYPOINT ["/usr/local/bin/neopush"]
CMD ["--mode=logic", "--config=/etc/neopush/logic.toml"]
