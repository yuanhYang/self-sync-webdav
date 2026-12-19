FROM node:22-alpine AS web
WORKDIR /web
COPY frontend/package.json frontend/package-lock.json ./
RUN npm ci
COPY frontend/ ./
RUN npm test
RUN npm run build

FROM golang:1.26-alpine AS build
WORKDIR /src
ENV CGO_ENABLED=0
COPY backend/ ./
RUN rm -rf ./internal/web/dist
COPY --from=web /web/dist ./internal/web/dist
RUN go test -count=1 ./...
RUN go build -trimpath -o /out/self-sync-webdav ./cmd/server

FROM scratch
COPY LICENSE /LICENSE
COPY --from=build /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/
COPY --from=build /out/self-sync-webdav /self-sync-webdav
USER 10001:10001
EXPOSE 8080
HEALTHCHECK --interval=5s --timeout=3s --start-period=120s --retries=3 CMD ["/self-sync-webdav", "healthcheck"]
ENTRYPOINT ["/self-sync-webdav"]
