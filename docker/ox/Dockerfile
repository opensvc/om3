# syntax=docker/dockerfile:1

FROM golang:1.27.5-alpine3.24@sha256:73ccbb50bd7aee45389a12248d61e76f144a841429551fd6208201b535b09868 AS builder

WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download

COPY . .

RUN --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /opt/ox ./cmd/ox/

FROM alpine:3.24.1@sha256:28bd5fe8b56d1bd048e5babf5b10710ebe0bae67db86916198a6eec434943f8b

COPY --from=builder /opt/ox /usr/bin/ox

# ox is a client of the cluster api, and needs no privilege of the host: it
# runs as a user of its own, its contexts in /home/ox/.config/opensvc.
RUN adduser -D -u 65532 -h /home/ox ox
USER ox
ENV HOME=/home/ox

ENTRYPOINT ["/usr/bin/ox"]
CMD ["mon"]
