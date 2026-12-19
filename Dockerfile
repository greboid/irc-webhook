FROM docker.io/library/golang:1.27.5 AS builder

WORKDIR /app
COPY . /app
RUN CGO_ENABLED=0 GOOS=linux go build -a -ldflags '-extldflags "-static"' -trimpath -ldflags=-buildid= -o main ./cmd/webhook
RUN mkdir /data

FROM alpine:3.25.1 AS secret-env

ARG SECRET_ENV_TAG="v0.2.0"

RUN apk add --no-cache git=2.56.1-r0 rust=1.100.1-r0 cargo=1.100.1-r0 musl-dev=1.2.6-r7
RUN git clone --depth=1 -b $SECRET_ENV_TAG https://git.mouse-lake.ts.net/greboid/secret-env /src
WORKDIR /src
RUN RUSTFLAGS='-C target-feature=+crt-static' cargo build --release --locked

FROM ghcr.io/greboid/dockerbase/nonroot:1.20261204.0

COPY --from=builder /app/main /usr/libexec/secret-env/irc-webhook
COPY --from=secret-env /src/target/release/secret-env /irc-webhook
COPY secret-env.conf /etc/secret-env/irc-webhook.conf
COPY --from=builder --chown=65532:65532 /data /data
CMD ["/irc-webhook"]
