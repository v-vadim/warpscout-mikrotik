FROM --platform=$BUILDPLATFORM docker.io/library/golang:1.26-alpine AS build-base
ARG TARGETOS=linux
ARG TARGETARCH=arm64
RUN apk add --no-cache git ca-certificates

FROM build-base AS original
ARG WARPSCOUT_REF=master
WORKDIR /src
RUN git init . && git remote add origin https://github.com/vernette/warpscout.git \
    && git fetch --depth=1 origin "$WARPSCOUT_REF" && git checkout --detach FETCH_HEAD \
    && git rev-parse HEAD > /source-commit-original.txt
RUN GODEBUG=http2client=0 go mod download -x
RUN CGO_ENABLED=0 GOMAXPROCS=2 GOOS=$TARGETOS GOARCH=$TARGETARCH go build -p 1 -trimpath -ldflags="-s -w" -o /warpscout .

FROM build-base AS telegram
ARG WARPSCOUT_TG_REF=master
WORKDIR /src
RUN git init . && git remote add origin https://github.com/niklzz/warpscout-tg.git \
    && git fetch --depth=1 origin "$WARPSCOUT_TG_REF" && git checkout --detach FETCH_HEAD \
    && git rev-parse HEAD > /source-commit-tg.txt
RUN GODEBUG=http2client=0 go mod download -x
RUN CGO_ENABLED=0 GOMAXPROCS=2 GOOS=$TARGETOS GOARCH=$TARGETARCH go build -p 1 -trimpath -ldflags="-s -w" -o /warpscout-tg .

FROM build-base AS runner
COPY runner.go runner_test.go /runner/
RUN cd /runner && GO111MODULE=off go test -v -p 1 .
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH go build -trimpath -ldflags="-s -w" -o /runner-bin /runner/runner.go
RUN mkdir -p /runtime-dirs/output /runtime-dirs/state /runtime-dirs/tmp && chmod 1777 /runtime-dirs/tmp

FROM docker.io/library/busybox:1.37.0-musl
COPY --from=build-base /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/ca-certificates.crt
COPY --from=original /warpscout /usr/local/bin/warpscout
COPY --from=telegram /warpscout-tg /usr/local/bin/warpscout-tg
COPY --from=original /source-commit-original.txt /app/source-commit-original.txt
COPY --from=telegram /source-commit-tg.txt /app/source-commit-tg.txt
COPY --from=runner /runner-bin /app/runner
COPY --from=runner /runtime-dirs/output /output
COPY --from=runner /runtime-dirs/state /state
COPY --from=runner /runtime-dirs/tmp /tmp
ENV RUN_MODE=auto
WORKDIR /state
ENTRYPOINT ["/app/runner"]

