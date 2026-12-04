FROM golang:1.26 AS build
WORKDIR /source
COPY . .
# Dependencies come from vendor/: the build needs no access to the private baseveo-go repo.
RUN CGO_ENABLED=0 go build -mod=vendor -trimpath -ldflags="-s -w" -o /out/storage ./cmd/storage
# The image has no shell to create the data directory: build it here, owned by nonroot, so a
# volume mounted on it starts writable.
RUN mkdir -p /out/data

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/storage /storage
COPY --from=build --chown=65532:65532 /out/data /data
EXPOSE 8004
ENTRYPOINT ["/storage"]
