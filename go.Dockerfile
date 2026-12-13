# The Go version of blipwatch as a container that holds one program and nothing else: no shell, no
# package manager, no Python. Build:  docker build -f go.Dockerfile -t blipwatch-go .
# Data (accounts, rules, flow grid, encounters) lives in /app/data, as in the Python image, and is
# owned by the same user number (10001), so the same volume can be handed from one to the other.
# Pinned by digest, so a rebuild cannot pick up a changed base without a commit here. To update:
#   docker buildx imagetools inspect golang:1.27-alpine
FROM golang:1.27-alpine@sha256:116c17d8c68fa18fe4d06e6701246279c4640780f2b45d91282fa33b3bc8e3b1 AS build

WORKDIR /src
# Dependencies first, so a code change does not download them again.
COPY go.mod go.sum ./
RUN go mod download
COPY assets.go ./
COPY cmd ./cmd
COPY internal ./internal
COPY shared ./shared
ARG VERSION=dev
# No C code anywhere (SQLite included), so the program needs nothing from the system it runs on.
RUN CGO_ENABLED=0 go build -trimpath -ldflags "-s -w -X main.version=${VERSION}" -o /out/blipwatch ./cmd/blipwatch
RUN mkdir -p /out/data /out/tmp

FROM scratch
# Certificates, to check who the feeds are.
COPY --from=build /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/ca-certificates.crt
COPY --from=build /out/blipwatch /blipwatch
COPY --from=build --chown=10001:10001 /out/data /app/data
COPY --from=build --chown=10001:10001 --chmod=1777 /out/tmp /tmp
WORKDIR /app
USER 10001:10001
ENV BLIPWATCH_HOST=0.0.0.0 BLIPWATCH_PORT=8377
VOLUME /app/data
EXPOSE 8377
HEALTHCHECK --interval=30s --timeout=6s --start-period=10s --retries=3 CMD ["/blipwatch", "health"]
ENTRYPOINT ["/blipwatch"]
