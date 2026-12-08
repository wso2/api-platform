FROM golang:1.26.5-alpine AS builder
WORKDIR /app
COPY go.mod ./
RUN go mod download
COPY main.go page.go ./
RUN CGO_ENABLED=0 GOOS=linux go build -o dashboard .

FROM alpine:3.24
RUN apk --no-cache add ca-certificates
WORKDIR /app
COPY --from=builder /app/dashboard .
EXPOSE 8090
CMD ["./dashboard"]
