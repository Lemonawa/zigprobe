# ZigProbe

ZigProbe 是一个全面、高性能的分布式监控和运维平台。它的控制平面由 **Go** 编写，拥有一个轻量级、高效率的 **Zig** 代理（Agent），以及一个由 **React** 和 **Vite** 构建的高密度运维控制台。

## 架构与组件

- **Host（服务端，`host/`）**：基于 Go 的控制平面。负责处理 Agent 连接（通过 WebSocket）、状态聚合、集群监控、告警引擎、任务分发、终端代理，并为 Web 控制台提供 JSON API。
- **Agent（代理端，`agent/`）**：Zig 编写的探针运行时。通过长连接 WebSocket 与 Host 通信。内存占用极小，内置主机信息、系统健康状况、任务执行和伪终端桥接等模块。
- **Web（前端，`web/`）**：基于 Vite 和 React 的运维控制台。提供包含仪表盘、主机列表、实时监控、告警、任务管理和 Web 终端等在内的高密度运维 UI。

## 主要特性

- **实时监控**：定期上报系统健康状况（CPU、内存、磁盘、负载）并将其存储在短期历史记录中。
- **Web 终端**：在浏览器中提供功能完整的伪终端。浏览器通过 WebSocket 连接到 Host，Host 会安全地通过 Agent 的 WebSocket 连接代理字节流。
- **任务执行**：Host 可以向 Agent 下发任务（命令）。Agent 安全地执行这些任务，并异步返回标准输出（stdout）、标准错误（stderr）和退出状态码。
- **告警与通知**：内置告警规则、触发机制和故障投递系统。
- **单文件部署**：Go 服务端内嵌了 React 前端，并使用 SQLite 持久化存储，可以将整个控制平面作为单一二进制文件或容器进行部署。

## 部署指南

### 部署服务端 Host (Docker Compose)

最简单的方法是通过 Docker Compose 运行 Go 服务端和 Web 控制台。创建一个 `docker-compose.yml` 文件：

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

启动 Host：
```bash
docker-compose up -d
```

*（Host 默认监听 8080 端口。通过浏览器访问 `http://your-host:8080` 即可进入 Web 控制台。默认的管理员账号密码为 `admin` / `admin123!`）*

### 部署 Agent 代理端 (一键安装)

只需运行我们的一键安装脚本，即可轻松将 Zig Agent 部署到目标 Linux 机器上。该脚本会自动下载最新的 Agent 二进制文件，并将其配置为 systemd 服务。

```bash
curl -fsSL https://raw.githubusercontent.com/yourusername/zigprobe/main/install.sh | sudo bash -s -- -h ws://your-host:8080/ws/agent -i web-01 -t your-secret
```

**参数说明：**
- `-h`：Go Host 服务端的 WebSocket URL 地址。
- `-i`：当前 Agent 实例的 ID 或名称（例如：`web-01`）。
- `-t`：认证 Token 或密钥（默认服务端的 Agent 密钥为 `agent-secret`）。

Agent 专为在断开连接时快速失败退出而设计，依赖 systemd（或其他进程管理器）来实现稳健的重启和重连行为。

## 本地开发

如需从源码编译或本地运行，请查看相应的代码目录：
- `cd host && go run ./cmd/zigprobe-host` 本地运行服务端。
- `cd agent && zig build run -- agent.json` 本地运行 Agent。
- `cd web && npm run dev` 以开发模式启动 Web 前端。
