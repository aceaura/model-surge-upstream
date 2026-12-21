FROM ghcr.io/cirruslabs/flutter:stable AS web
WORKDIR /app
COPY frontend/pubspec.yaml frontend/pubspec.lock ./
RUN flutter pub get
COPY frontend/ ./
RUN flutter build web --release --pwa-strategy=none

FROM golang:1.26-alpine AS build
WORKDIR /src/backend
ARG GOPROXY
ENV GOPROXY=${GOPROXY}
COPY backend/go.mod backend/go.sum ./
RUN go mod download
COPY backend/ ./
COPY --from=web /app/build/web/ ./httpapi/adminweb/dist/
RUN CGO_ENABLED=0 go build -o /out/server ./cmd/server

FROM alpine:3.21
RUN adduser -D -u 10001 msu \
    && mkdir -p /etc/msu /var/log/msu \
    && chown msu:msu /etc/msu /var/log/msu \
    && chmod 0700 /var/log/msu
COPY --from=build /out/server /usr/local/bin/server
USER msu
EXPOSE 12344
ENTRYPOINT ["/usr/local/bin/server"]
