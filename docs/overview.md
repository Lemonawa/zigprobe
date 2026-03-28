# ZigProbe Overview

ZigProbe is a monorepo with three main deliverables designed to form a complete, end-to-end monitoring and operations platform. 

- `host/`: Go control-plane service. Handles SQLite persistence, authentication, agent ingestion via WebSockets, alerting, task dispatch, web terminal proxying, and serves the JSON API for the console.
- `agent/`: Zig agent runtime. Connects to the host using a pre-shared token over a WebSocket. Includes a configuration loader, protocol envelope handling, built-in module registry (for metrics, terminal bridge, and tasks), and execution stubs. Designed to exit gracefully on disconnect, expecting external managers (e.g., `systemd`) to handle reconnect logic via restarts.
- `web/`: Vite React control console. Provides a dense, operations-focused UI with real-time data loading, live monitoring dashboards, task management interfaces, and a browser-based web terminal.

Default local credentials:

- Console user: `admin`
- Console password: `admin123!`
- Agent token: `agent-secret`

## Core Concepts

* **Web Terminal**: Enables a browser-based terminal using a PTY session on the agent, with the Go host acting as a WebSocket-to-WebSocket byte stream proxy.
* **Task Execution**: Agents securely execute host-assigned commands (bounded by local policies) and report execution results (exit code, stdout/stderr) back to the central host.
* **Resilience**: The host is the central state authority; the agent is stateless and relies on the host for instructions and process managers for reconnection on connection loss.
