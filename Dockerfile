# Relais hub image. The agent binary is not in it: it is published separately.
FROM golang:1.27.4-alpine AS build
ARG VERSION=dev
ENV CGO_ENABLED=0 GOFLAGS=-p=2
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN go build -trimpath \
      -ldflags "-s -w -X github.com/Ops-Lorva/relais/internal/app.Version=${VERSION}" \
      -o /out/relais-hub ./cmd/relais-hub

FROM alpine:3.22
RUN apk add --no-cache ca-certificates \
 && addgroup -S -g 10001 relais \
 && adduser -S -u 10001 -G relais -h /data -H relais \
 && install -d -o relais -g relais -m 0700 /data /backup \
 && install -d -o root -g relais -m 0770 /run/relais-screen
COPY --from=build /out/relais-hub /usr/local/bin/relais-hub
ENV TZ=Europe/Paris
USER relais
VOLUME /data /backup
EXPOSE 8470 51820/udp 2222
HEALTHCHECK --interval=30s --timeout=5s --start-period=15s --retries=3 CMD ["relais-hub", "sante"]
ENTRYPOINT ["relais-hub"]
CMD ["serve"]
