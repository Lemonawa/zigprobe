# ZigProbe

ZigProbe is a comprehensive, high-performance distributed monitoring and operations platform. It features a control plane written in **Go**, a lightweight, highly efficient agent written in **Zig**, and a dense, operation-focused console built with **React** and **Vite**.

## Architecture & Components

- **Host (`host/`)**: The Go-based control plane. It handles agent connections (via WebSocket), state aggregation, fleet monitoring, alert engines, task dispatch, terminal proxying, and provides a JSON API for the web console.
- **Agent (`agent/`)**: The Zig probe runtime. It connects to the host via a long-lived WebSocket connection. It has a tiny memory footprint and includes built-in modules for host info, system health, task execution, and a pseudo-terminal bridge.
- **Web (`web/`)**: The Vite-based React operations console. It provides a dense operations UI including a dashboard, agent lists, live monitoring, alerts, task management, and a web terminal.

## Key Features

- **Real-time Monitoring**: System health (CPU, Memory, Disk, Load) reported periodically and stored in short-term historical buckets.
- **Web Terminal**: A fully functional pseudo-terminal in the browser. The browser connects via WebSocket to the host, which securely proxies the byte stream over the agent's WebSocket connection.
- **Task Execution**: The host can dispatch tasks (commands) to agents. The agent executes them securely and returns stdout, stderr, and exit codes asynchronously.
- **Alerting & Dispatch**: Built-in alert rules, triggering mechanics, and delivery systems for incidents.
- **Self-contained**: The Go host embeds the React frontend and uses SQLite for persistence, allowing you to deploy the entire control plane as a single binary or container.

## Deployment

### Deploying the Host (Docker Compose)

The easiest way to run the Go Host and the Web Console is via Docker Compose. Create a `docker-compose.yml` file:

```yaml
version: '3.8'
services:
  zigprobe-host:
    image: ghcr.io/yourusername/zigprobe-host:latest
    container_name: zigprobe-host
    ports:
      - "8080:8080"
    volumes:
      - ./data:/app/data
    environment:
      - ZIGPROBE_ADDR=:8080
      - ZIGPROBE_DB_PATH=/app/data/zigprobe.db
    restart: unless-stopped
```

Then start the host:
```bash
docker-compose up -d
```

*(By default, the host listens on port 8080. Access the web console at `http://your-host:8080`. Default admin login is `admin` / `admin123!`)*

### Deploying the Agent (One-Click Install)

Deploying the Zig agent to your target Linux machines is as simple as running our one-click install script. This script will download the latest agent binary and set it up as a systemd service automatically.

```bash
curl -fsSL https://raw.githubusercontent.com/yourusername/zigprobe/main/install.sh | sudo bash -s -- -h ws://your-host:8080/ws/agent -i web-01 -t your-secret
```

**Parameters:**
- `-h`: The WebSocket URL of your Go Host.
- `-i`: The ID or Name for this agent instance (e.g., `web-01`).
- `-t`: The authentication token/secret (default host token is `agent-secret`).

The agent is designed to fail fast on disconnects and relies on systemd (or another process manager) for robust restart and reconnect behavior.

## Local Development

For building from source or running locally, please refer to the internal directory READMEs or explore the codebase:
- `cd host && go run ./cmd/zigprobe-host` runs the host locally.
- `cd agent && zig build run -- agent.json` runs the agent locally.
- `cd web && npm run dev` runs the web console in dev mode.
