ARG DOCKER_PROXY=docker.io

FROM ${DOCKER_PROXY}/library/golang:1.27-alpine AS build
ARG VERSION=dev
# CI passes GODEBUG=tlsmlkem=0: its network drops the post-quantum TLS
# handshake, so go mod download would time out. Empty elsewhere.
ARG GODEBUG
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -trimpath \
    -ldflags "-s -w -X gitlab.com/yagizkambak/glabby/internal/app.Version=${VERSION}" \
    -o /out/glabby ./cmd/glabby

FROM ${DOCKER_PROXY}/library/alpine:3.22
RUN apk add --no-cache ca-certificates git \
    && adduser -D -h /home/app app
COPY --from=build /out/glabby /usr/local/bin/glabby
USER app
ENV HOME=/home/app
WORKDIR /home/app
ENTRYPOINT ["/usr/local/bin/glabby"]
