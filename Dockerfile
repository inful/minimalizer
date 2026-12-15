# minimalizer packaged as an image of its own, so a build stage can copy the
# binary out of it:
#
#   COPY --from=ghcr.io/inful/minimalizer:latest /minimalizer /usr/local/bin/minimalizer
#
# The binary is statically linked (CGO_ENABLED=0), so it runs in any stage,
# whatever its libc is.
FROM golang:1.26-alpine AS build
WORKDIR /src
COPY . .
# The version the tool prints. It is a build argument, because the git
# folder is not in the build context:
#
#   docker build --build-arg VERSION="$(git describe --tags --always --dirty)" -t minimalizer-tool .
ARG VERSION=dev
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w -X main.version=${VERSION}" -o /minimalizer .

FROM scratch
COPY --from=build /minimalizer /minimalizer
# So the image can be run, not only copied from.
ENTRYPOINT ["/minimalizer"]
LABEL org.opencontainers.image.source="https://github.com/inful/minimalizer"
