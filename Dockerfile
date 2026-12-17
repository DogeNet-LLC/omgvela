FROM --platform=$BUILDPLATFORM golang:1.27-bookworm AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd ./cmd
COPY internal ./internal
ARG TARGETOS TARGETARCH VERSION=0.0.1 COMMIT=dev
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH go build -trimpath -ldflags "-s -w -X main.version=$VERSION -X main.commit=$COMMIT" -o /omgvela ./cmd/omgvela && install -d -o 65532 -g 65532 -m 0700 /rootfs/data /rootfs/run/omgvela

FROM scratch
COPY --from=build /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/
COPY --from=build /omgvela /omgvela
COPY --from=build /rootfs/ /
USER 65532:65532
ENV OMGVELA_HOME=/data OMGVELA_LISTEN=0.0.0.0:22333 OMGVELA_CONTAINER=1 TMPDIR=/run/omgvela
VOLUME ["/data"]
EXPOSE 22333
HEALTHCHECK --interval=30s --timeout=5s CMD ["/omgvela","status","--quiet"]
ENTRYPOINT ["/omgvela"]
CMD ["run"]
