# syntax=docker/dockerfile:1
FROM golang:1.25-bookworm AS build
WORKDIR /src

# Cache module downloads separately from source changes.
COPY go.mod go.sum ./
RUN go mod download

COPY . .
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/flowtrade-api ./cmd/api

# Distroless: no shell, no package manager, nothing an attacker who gets
# code execution could use to pull in more tools.
FROM gcr.io/distroless/static-debian12:nonroot AS runtime
WORKDIR /app
COPY --from=build /out/flowtrade-api /app/flowtrade-api

USER nonroot:nonroot
EXPOSE 3000
ENTRYPOINT ["/app/flowtrade-api"]
