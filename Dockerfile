FROM node:22-alpine AS web-builder
WORKDIR /app
COPY web/package*.json ./
RUN npm ci
COPY web/ ./
RUN npm run build

FROM golang:1.24-alpine AS host-builder
RUN apk add --no-cache gcc musl-dev
WORKDIR /app
COPY host/go.mod host/go.sum ./host/
RUN cd host && go mod download
COPY host/ ./host/
COPY --from=web-builder /app/dist ./host/cmd/zigprobe-host/dist
RUN cd host && CGO_ENABLED=1 GOOS=linux go build -ldflags="-s -w" -o /app/zigprobe-host ./cmd/zigprobe-host

FROM alpine:latest
RUN apk add --no-cache tzdata ca-certificates
WORKDIR /app
COPY --from=host-builder /app/zigprobe-host .
VOLUME ["/app/data"]
ENV ZIGPROBE_DB_PATH=/app/data/zigprobe.db
ENV ZIGPROBE_ADDR=:8080
EXPOSE 8080
CMD ["./zigprobe-host"]