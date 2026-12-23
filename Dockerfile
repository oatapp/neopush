# Multi-stage production Dockerfile for NeoPush (single binary supporting all service roles).
FROM golang:1.26-alpine AS builder

WORKDIR /src
RUN apk add --no-cache ca-certificates tzdata

COPY go.mod go.sum ./
RUN go mod download

COPY . .
ARG TARGETOS=linux
ARG TARGETARCH=amd64
RUN CGO_ENABLED=0 GOOS=${TARGETOS} GOARCH=${TARGETARCH} \
    go build -trimpath -ldflags="-s -w" -o /out/neopush ./cmd/neopush

FROM alpine:3.21

RUN apk add --no-cache ca-certificates tzdata \
    && addgroup -S neopush && adduser -S -G neopush neopush

COPY --from=builder /out/neopush /usr/local/bin/neopush

USER neopush
EXPOSE 8080 9090
ENTRYPOINT ["/usr/local/bin/neopush"]
