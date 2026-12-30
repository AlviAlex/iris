FROM golang:1.27-alpine AS builder
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -o /out/iris-server ./cmd/iris-server

FROM alpine:3.21
RUN adduser -D -u 10001 iris
USER iris
WORKDIR /app
COPY --from=builder /out/iris-server /usr/local/bin/iris-server
EXPOSE 8080
ENTRYPOINT ["iris-server"]

