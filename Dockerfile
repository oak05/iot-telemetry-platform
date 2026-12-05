# ---- Build stage: full Go toolchain ----
FROM golang:1.24-alpine AS build
WORKDIR /src

# Cache dependencies separately from source so rebuilds are fast.
COPY go.mod go.sum ./
RUN go mod download

COPY . .
# Static binary, no debug symbols → small image, runs on distroless.
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/ingest-svc ./cmd/ingest-svc

# ---- Run stage: no shell, no package manager, non-root ----
FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/ingest-svc /ingest-svc
EXPOSE 8080
USER nonroot:nonroot
ENTRYPOINT ["/ingest-svc"]
