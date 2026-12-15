FROM golang:1.27-alpine AS builder

WORKDIR /app

COPY go.mod go.sum ./
RUN go mod download

COPY . .
# Migrations are embedded in both binaries, so nothing else needs copying.
RUN CGO_ENABLED=0 GOOS=linux go build -o finny-api ./cmd/api \
 && CGO_ENABLED=0 GOOS=linux go build -o finny-seed ./cmd/seed

FROM alpine:latest

WORKDIR /app

COPY --from=builder /app/finny-api /app/finny-seed ./
RUN mkdir -p data/documents

EXPOSE 8080

CMD ["./finny-api"]
