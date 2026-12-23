# syntax=docker/dockerfile:1

ARG GO_IMAGE=mcr.microsoft.com/oss/go/microsoft/golang:1.27.5-azurelinux3.0@sha256:42dd2305459cb81b280e8948ee529446bc331023be00904f5c1f1c71d44f4f52
FROM --platform=$BUILDPLATFORM ${GO_IMAGE} AS build
ARG TARGETOS TARGETARCH
ARG VERSION=dev
WORKDIR /src
COPY go.mod ./
COPY *.go ./
COPY internal ./internal
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH \
    go build -trimpath -ldflags "-s -w -X main.version=${VERSION}" -o /out/console-xconnect .
# The scratch image has no dynamic loader or libraries. Microsoft Go links a
# binary dynamically if it uses crypto (systemcrypto), even without cgo.
RUN headers=$(readelf -lW /out/console-xconnect) && dynamic=$(readelf -dW /out/console-xconnect) && \
    if printf '%s\n' "$headers" | grep -q INTERP || printf '%s\n' "$dynamic" | grep -q NEEDED; then \
        echo "console-xconnect is dynamically linked; the scratch image needs a static binary" >&2; \
        exit 1; \
    fi

FROM scratch
COPY --from=build /out/console-xconnect /console-xconnect
ENTRYPOINT ["/console-xconnect"]
