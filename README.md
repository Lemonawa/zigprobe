# ZigProbe

ZigProbe is a comprehensive, three-part monitoring and operations platform inspired by Nezha. It provides a full-featured control plane, a lightweight Zig-based agent, and a dense, operation-focused React console.

## Architecture

The system is organized into three primary components:

- **Host (`host/`)**: The Go-based control plane. It uses an SQLite-backed storage layer and is responsible for agent ingestion (via WebSocket), state aggregation, fleet monitoring, alert engines, task dispatch, terminal proxying, and providing a JSON API for the web console.
- **Agent (`agent/`)**: The Zig probe runtime. It connects to the host via a long-lived WebSocket connection, authenticated with a pre-shared token. It includes built-in modules for host info, system health, task execution, and a pseudo-terminal bridge.
- **Web (`web/`)**: The Vite-based React operations console. It provides a dense operations UI including a dashboard, agent lists, live monitoring, alerts, task management, and a web terminal.

## Key Features

- **Real-time Monitoring**: System health (CPU, Memory, Disk, Load) reported periodically and stored in short-term historical buckets.
- **Web Terminal**: A fully functional pseudo-terminal in the browser. The browser connects via WebSocket to the host, which securely proxies the byte stream over the agent's WebSocket connection.
- **Task Execution**: The host can dispatch tasks (commands) to agents. The agent executes them securely (subject to configured policies) and returns stdout, stderr, and exit codes asynchronously.
- **Alerting & Dispatch**: Built-in alert rules, triggering mechanics, and delivery systems for incidents.
- **SQLite Persistence**: Self-contained, single-file database for easy deployment of the host.

## Build & Deployment

The web console is fully embedded inside the Go Host via `go:embed`. This allows deploying the entire control plane as a single binary.

**Building:**
Use the top-level Makefile to build the project. The output binaries are placed in `build/`.
```bash
make all      # Builds web console, host, and agent
make host     # Builds only the web console and Go host
```

**Deploying the Host:**
1. Copy `build/zigprobe-host` to your server.
2. Execute the binary. It serves both the API and the embedded React frontend.

**Deploying the Agent:**
The Zig agent is designed to fail fast on disconnects. Use the provided systemd service to handle reconnects.
1. Copy `build/zigprobe-agent` to `/usr/local/bin/`.
2. Create your config at `/etc/zigprobe/agent.json`.
3. Install and start the service:
```bash
cp deploy/zigprobe-agent.service /etc/systemd/system/
systemctl daemon-reload
systemctl enable --now zigprobe-agent
```

## Quick Start & Development

### Host (Go Control Plane)

**Running Locally:**
```bash
cd host
go run ./cmd/zigprobe-host
```
*Default settings:*
- Listen address: `:8080`
- Admin user: `admin`
- Admin password: `admin123!`
- Agent token: `agent-secret`

**Testing:**
```bash
cd host
GOMAXPROCS=1 go test -p=1 ./internal/app/...
```

### Web (React Console)

**Running Locally:**
```bash
cd web
npm install
npm run dev
```
*Optional environment:*
- `VITE_API_BASE_URL=http://localhost:8080` (If the host API is on a different port)

**Testing & Building:**
```bash
cd web
npm run lint
npm test
npm run build
```

### Agent (Zig Probe)

**Running Locally:**
```bash
cd agent
zig build run -- agent.json
```
*Alternatively, build the binary directly:*
```bash
cd agent
zig build
./zig-out/bin/agent agent.json
```

**Testing:**
```bash
cd agent
zig build test
```

## Agent Configuration & Reconnect Logic

An example `agent.json` configuration file:
```json
{
  "host_ws_url": "ws://localhost:8080/ws/agent",
  "agent_id": "agent-001",
  "token": "agent-secret",
  "heartbeat_interval": 15,
  "enabled_modules": ["host_info", "system_health", "task_executor", "terminal_bridge"],
  "site_probe_concurrency": 4,
  "task_exec_policy": "whitelist",
  "terminal_enabled": true
}
```

**Agent Reconnect Logic:**
The Zig agent establishes a long-lived WebSocket connection with the host. If the connection drops, encounters a protocol error, or the host becomes unavailable, the agent will cleanly exit. **For production deployments, the agent is designed to be managed by an external process manager (such as `systemd`, `supervisor`, or Docker) configured with `Restart=always`.** This offloads complex reconnect backoff logic from the probe itself, ensuring highly resilient and predictable restart behavior.

## Task Execution Pipeline

Tasks are dispatched from the web console through the Go host, which routes commands to the target agent:
1. The host sends a `task_assign` envelope containing a unique `task_id` and the `command`.
2. The agent's `task_executor` module intercepts the envelope and spawns a process to run the command based on local policy restrictions.
3. Upon completion (or failure), the agent packages the `exit_code`, `stdout`, and `stderr` into a `task_result` envelope and transmits it back to the host.
4. The host records the execution result in its SQLite database (`task_runs` table) and pushes real-time updates to the web UI.

## Web Terminal Architecture

The Web Terminal provides browser-based shell access to any connected agent securely:
1. The user initiates a terminal session from the web console UI.
2. The Go host establishes a proxy session and sends a `terminal_open` envelope to the designated agent.
3. The agent's `terminal_bridge` module spawns a pseudo-terminal (PTY) session locally.
4. Keystrokes from the browser are routed as `terminal_input` through the host down to the agent.
5. Live PTY output is streamed as `terminal_data` from the agent, through the host, back to the browser's terminal emulator (e.g., xterm.js).
6. Window resizing in the browser triggers `terminal_resize` events, dynamically adjusting the remote agent's PTY dimensions.
