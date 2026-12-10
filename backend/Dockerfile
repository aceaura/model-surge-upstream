FROM alpine:3.21 AS mihomo
ARG MIHOMO_VERSION=v1.19.34
ARG MIHOMO_COMMIT=0455d0d28c4526937380505153e65a843d8612e8
ARG MIHOMO_SHA256=2763f5b414527f7baf6dc57e3f82f3ab561eedf34bfd7c2f2cde1f7e592efe06
RUN apk add --no-cache curl
RUN curl -fSL "https://github.com/MetaCubeX/mihomo/releases/download/${MIHOMO_VERSION}/mihomo-linux-amd64-compatible-${MIHOMO_VERSION}.gz" -o /tmp/mihomo.gz \
    && echo "${MIHOMO_SHA256}  /tmp/mihomo.gz" | sha256sum -c - \
    && gunzip /tmp/mihomo.gz && chmod 0755 /tmp/mihomo
RUN curl -fSL "https://raw.githubusercontent.com/MetaCubeX/mihomo/${MIHOMO_COMMIT}/LICENSE" -o /tmp/MIHOMO_LICENSE

FROM golang:1.26-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -o /out/server ./cmd/server

FROM alpine:3.21
RUN adduser -D -u 10001 msu && mkdir -p /var/lib/msu/egress && chown msu:msu /var/lib/msu/egress && chmod 0700 /var/lib/msu/egress
COPY --from=build /out/server /usr/local/bin/server
COPY --from=mihomo /tmp/mihomo /usr/local/bin/mihomo
COPY --from=mihomo /tmp/MIHOMO_LICENSE /usr/share/licenses/mihomo/LICENSE
COPY MIHOMO_NOTICE /usr/share/licenses/mihomo/NOTICE
USER msu
EXPOSE 12344
ENTRYPOINT ["/usr/local/bin/server"]
