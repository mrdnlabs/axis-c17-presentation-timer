# Builds the C17 Presenter Timer .eap.
#   docker build --no-cache --target export --output dist \
#     --build-arg ARCH=aarch64 --build-arg SDK_VERSION=12.11.1 --build-arg VERSION=1.0.0 .
# The SDK image sets the install floor (compatibleOsVersions.min): use 12.11.1
# for AXIS OS 12.11 devices, 13.0.0 (UBUNTU_VERSION=26.04) for AXIS OS 13.
ARG ARCH=aarch64
ARG SDK_VERSION=12.11.1
ARG UBUNTU_VERSION=24.04
ARG GO_VERSION=1.27

FROM golang:${GO_VERSION}-bookworm AS build
ARG ARCH
ARG VERSION=dev
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd ./cmd
COPY internal ./internal
COPY web ./web
RUN set -eu; \
    case "$ARCH" in \
      aarch64) export GOARCH=arm64 ;; \
      armv7hf) export GOARCH=arm GOARM=7 ;; \
      *) echo "unsupported ARCH $ARCH" >&2; exit 1 ;; \
    esac; \
    go test ./... && \
    CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags "-s -w -X main.version=${VERSION}" -o /out/c17timer ./cmd/c17timer

FROM axisecp/acap-native-sdk:${SDK_VERSION}-${ARCH}-ubuntu${UBUNTU_VERSION} AS package
ARG ARCH
ARG VERSION=dev
ARG VENDOR="Unsigned development build"
ARG VENDOR_ID=c17d000001
# Application ID from the ACAP Service Portal; needed only for a package that is
# going to be signed. Left empty, the appId line is dropped from the manifest.
ARG APP_ID=
COPY acap/ /opt/app/
COPY LICENSE /opt/app/LICENSE
COPY --from=build /out/c17timer /opt/app/c17timer
WORKDIR /opt/app
# Fill manifest placeholders; fix permissions (WSL/Windows sources are 777,
# which silently prevents the reverse-proxy rules from being created).
RUN if [ -n "${APP_ID}" ]; then sed -i "s/@APP_ID@/${APP_ID}/" manifest.json; else sed -i '/"appId": "@APP_ID@"/d' manifest.json; fi && \
    sed -i -e "s/@VERSION@/${VERSION}/" -e "s/@VENDOR@/${VENDOR}/" -e "s/@VENDOR_ID@/${VENDOR_ID}/" -e "s/@ARCH@/${ARCH}/" manifest.json && \
    find . -type f -exec chmod 644 {} + && find . -type d -exec chmod 755 {} + && chmod 755 c17timer
RUN . /opt/axis/acapsdk/environment-setup* && acap-build --build no-build ./

FROM scratch AS export
COPY --from=package /opt/app/*.eap /
COPY --from=package /opt/app/manifest.json /manifest.packaged.json
