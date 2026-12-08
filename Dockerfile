FROM node:22-alpine AS ui-builder
WORKDIR /src/ui
COPY ui/package*.json ./
RUN npm ci
COPY ui/ ./
RUN npm run build

FROM golang:alpine AS go-builder
ENV GOTOOLCHAIN=auto \
    CGO_ENABLED=0
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd/ ./cmd/
COPY internal/ ./internal/
COPY --from=ui-builder /src/internal/mcpserver/ui/index.html ./internal/mcpserver/ui/index.html
RUN mkdir -p /out/data && go build -trimpath -ldflags="-s -w" -o /out/metrics-server ./cmd/server

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=go-builder /out/metrics-server /metrics-server
COPY --from=go-builder --chown=65532:65532 /out/data /data
EXPOSE 8080
HEALTHCHECK --interval=10s --timeout=3s --start-period=5s CMD ["/metrics-server", "healthcheck"]
ENTRYPOINT ["/metrics-server", "serve"]
