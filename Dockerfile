# syntax=docker/dockerfile:1
# TODO(L-6): pin both base images by digest (could not be resolved offline). Run, then append @sha256:<digest>:
#   docker buildx imagetools inspect golang:1.26.11
#   docker buildx imagetools inspect gcr.io/distroless/static:nonroot
FROM golang:1.26.11 AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
# CGO off: static binary (SQLite is only imported by tests). time/tzdata is embedded by the binary itself.
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/api ./cmd/api

FROM gcr.io/distroless/static:nonroot
COPY --from=build /out/api /api
# SQL migrations ship with the image so a pre-deploy job can use them
# (e.g. migrate/migrate -path /migrations/postgres). The app never migrates on start.
COPY --from=build /src/migrations /migrations
USER nonroot:nonroot
EXPOSE 8080
ENTRYPOINT ["/api"]
