# Repository Guidelines

## Project Structure & Module Organization

`host/` contains the Go control plane (`cmd/zigprobe-host`, `internal/app`). `agent/` contains the Zig probe runtime (`src/`, built via `build.zig`). `web/` contains the Vite console (`src/`, tests in `src/*.test.tsx`). `docs/` holds product and architecture notes. Keep host-side APIs, schedulers, and persistence in `host/internal/app`; keep probe protocol handling and module execution in `agent/src`; keep UI and API clients in `web/src`.

## Build, Test, and Development Commands

- `cd host && go build ./cmd/zigprobe-host` builds the Go host binary.
- `cd host && GOMAXPROCS=1 go test -p=1 ./internal/app` runs the host test suite.
- `cd agent && zig build test && zig build` tests and builds the Zig agent.
- `cd web && npm run lint && npm test && npm run build` lints, tests, and builds the console.
- `cd host && go run ./cmd/zigprobe-host` runs the host locally.
- `cd agent && zig build run -- agent.json` runs the agent with a config file.

## Coding Style & Naming Conventions

Use Go defaults with `gofmt`; use Zig’s standard formatting and idiomatic `camelCase`/`PascalCase`; use TypeScript with ESLint and existing React patterns. Prefer clear module boundaries over cross-layer shortcuts. Name tests `TestXxx` in Go and `*.test.tsx` in web. Keep JSON and API field names stable once exposed.

## Testing Guidelines

Every meaningful host change should add or update `go test` coverage in `host/internal/app/app_test.go`. Agent protocol or module changes must keep `zig build test` green. UI changes must keep `npm test` and `npm run build` green. Validate with real process smoke tests when touching WebSocket, task, monitor, alert, or terminal flows.

## Commit & Pull Request Guidelines

Follow the repository’s existing commit style: `feat(scope): summary` (for example, `feat(agent): add long-lived websocket session`). Keep commits focused. PRs should explain the behavior change, list verification commands, link issues when available, and include screenshots for visible UI changes.

## Agent-Specific Instructions

This repository requires `pua` skill to be active for execution-oriented work. Do not pause for mid-task progress reports or partial “checkpoint” summaries. Work must continue until the plan is fully executed end to end, with verification evidence. Treat incomplete implementation as unfinished work, not as a handoff point.

When there are two or more independent workstreams, use subagents in parallel instead of serializing everything through one thread. Delegate bounded tasks with clear ownership, then integrate and verify in the main thread. Parallel subagent use is the default expectation for larger feature, platform, terminal, monitor, alert, or UI work in this repository.
