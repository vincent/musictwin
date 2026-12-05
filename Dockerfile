FROM golang:1.23-alpine AS builder
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -ldflags="-s -w" -o /musictwin .

FROM alpine:3.20
RUN apk add --no-cache ca-certificates tzdata
WORKDIR /app
COPY --from=builder /musictwin /app/musictwin
VOLUME ["/data"]
EXPOSE 7331
ENTRYPOINT ["/app/musictwin", "-database", "/data/musictwin.sqlite", "-addr", ":7331"]
