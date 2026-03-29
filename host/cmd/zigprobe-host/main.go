package main

import (
	"context"
	"embed"
	"log"
	"net/http"
	"os"

	"zigprobe/host/internal/app"
)

//go:embed dist/*
var distFS embed.FS

func main() {
	cfg := app.Config{
		DBPath:     envOr("ZIGPROBE_DB_PATH", "zigprobe.db"),
		AdminUser:  envOr("ZIGPROBE_ADMIN_USER", "admin"),
		AdminPass:  envOr("ZIGPROBE_ADMIN_PASS", "admin123!"),
		AgentToken: envOr("ZIGPROBE_AGENT_TOKEN", "agent-secret"),
		StaticFS:   distFS,
	}
	application, err := app.New(context.Background(), cfg)
	if err != nil {
		log.Fatal(err)
	}
	defer application.Close()
	addr := envOr("ZIGPROBE_ADDR", ":8080")
	log.Printf("zigprobe-host listening on %s", addr)
	if err := http.ListenAndServe(addr, application.Handler()); err != nil {
		log.Fatal(err)
	}
}

func envOr(key, fallback string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return fallback
}
