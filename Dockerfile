FROM golang:1.26 AS build
WORKDIR /source
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/storage ./cmd/storage

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/storage /storage
EXPOSE 8004
ENTRYPOINT ["/storage"]
