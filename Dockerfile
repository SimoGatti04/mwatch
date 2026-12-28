FROM golang:1.24-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/mwatch ./cmd/mwatch

FROM alpine:3.21
RUN apk add --no-cache ca-certificates tzdata && adduser -D -u 1000 mwatch && mkdir -p /data && chown 1000:1000 /data
COPY --from=build /out/mwatch /usr/local/bin/mwatch
USER 1000:1000
EXPOSE 8080
VOLUME ["/data"]
ENTRYPOINT ["/usr/local/bin/mwatch"]
