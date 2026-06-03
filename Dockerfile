FROM golang:1.25-alpine AS builder
WORKDIR /app

RUN apk add --no-cache git gcc musl-dev

ENV GOPROXY=https://proxy.golang.org,direct
ENV CGO_ENABLED=0

COPY go.mod go.sum ./
RUN go mod download

COPY . .
RUN go build -ldflags="-s -w" -o go-im-demo ./main.go

FROM alpine:3.21
WORKDIR /app

RUN apk add --no-cache ca-certificates tzdata && \
    cp /usr/share/zoneinfo/Asia/Shanghai /etc/localtime && \
    echo "Asia/Shanghai" > /etc/timezone

COPY --from=builder /app/go-im-demo /app/
COPY --from=builder /app/config ./config
COPY --from=builder /app/public ./public

EXPOSE 8080 50051

ENTRYPOINT ["/app/go-im-demo"]
