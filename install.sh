#!/bin/sh
set -e

# ZigProbe Agent One-Click Installation Script

GITHUB_REPO="yourusername/zigprobe"

# Default paths
INSTALL_DIR="/opt/zigprobe"
BIN_DIR="/usr/local/bin"
SYSTEMD_DIR="/etc/systemd/system"

# Print colored messages
print_info() { echo -e "\033[1;34m[INFO]\033[0m $1"; }
print_success() { echo -e "\033[1;32m[SUCCESS]\033[0m $1"; }
print_error() { echo -e "\033[1;31m[ERROR]\033[0m $1"; exit 1; }

# Parse arguments
while getopts "h:i:t:" opt; do
  case $opt in
    h) HOST_URL="$OPTARG" ;;
    i) AGENT_ID="$OPTARG" ;;
    t) AGENT_TOKEN="$OPTARG" ;;
    \?) print_error "Invalid option: -$OPTARG" ;;
  esac
done

if [ -z "$HOST_URL" ] || [ -z "$AGENT_ID" ] || [ -z "$AGENT_TOKEN" ]; then
    echo "Usage: $0 -h <HOST_WS_URL> -i <AGENT_ID> -t <AGENT_TOKEN>"
    echo "Example: $0 -h ws://1.2.3.4:8080/ws/agent -i web-server-01 -t my-secret"
    exit 1
fi

# Detect OS and Architecture
OS=$(uname -s | tr '[:upper:]' '[:lower:]')
ARCH=$(uname -m)

case $ARCH in
    x86_64) BIN_ARCH="x86_64" ;;
    aarch64|arm64) BIN_ARCH="aarch64" ;;
    *) print_error "Unsupported architecture: $ARCH" ;;
esac

if [ "$OS" != "linux" ] && [ "$OS" != "darwin" ]; then
    print_error "Unsupported OS: $OS. This script currently supports Linux and macOS."
fi

BIN_NAME="zigprobe-agent-${OS}-${BIN_ARCH}"

# Get the latest release download URL
print_info "Fetching latest release information..."
DOWNLOAD_URL="https://github.com/${GITHUB_REPO}/releases/latest/download/${BIN_NAME}"

# Setup directories
print_info "Setting up directories..."
sudo mkdir -p "$INSTALL_DIR"

# Download binary
print_info "Downloading ZigProbe Agent ($BIN_NAME)..."
sudo curl -L -o "$BIN_DIR/zigprobe-agent" "$DOWNLOAD_URL" || print_error "Failed to download binary"
sudo chmod +x "$BIN_DIR/zigprobe-agent"

# Generate config
print_info "Generating configuration..."
sudo cat > "$INSTALL_DIR/agent.json" <<EOF
{
  "host_ws_url": "$HOST_URL",
  "agent_id": "$AGENT_ID",
  "token": "$AGENT_TOKEN",
  "heartbeat_interval": 15,
  "enabled_modules": ["host_info", "system_health", "site_probe_runner", "task_executor", "terminal_bridge"],
  "site_probe_concurrency": 4,
  "task_exec_policy": "whitelist",
  "terminal_enabled": true
}
EOF

# Setup systemd (Linux only)
if [ "$OS" = "linux" ]; then
    if command -v systemctl >/dev/null 2>&1; then
        print_info "Installing systemd service..."
        sudo cat > "$SYSTEMD_DIR/zigprobe-agent.service" <<EOF
[Unit]
Description=ZigProbe Agent
After=network.target

[Service]
Type=simple
ExecStart=$BIN_DIR/zigprobe-agent $INSTALL_DIR/agent.json
Restart=always
RestartSec=10
User=root

[Install]
WantedBy=multi-user.target
EOF
        sudo systemctl daemon-reload
        sudo systemctl enable zigprobe-agent
        sudo systemctl restart zigprobe-agent
        print_success "Agent installed and started via systemd!"
    else
        print_info "systemd not found. You need to start the agent manually:"
        print_info "$BIN_DIR/zigprobe-agent $INSTALL_DIR/agent.json"
    fi
else
    print_success "Agent downloaded. To run:"
    print_info "$BIN_DIR/zigprobe-agent $INSTALL_DIR/agent.json"
fi

print_success "ZigProbe Agent installation complete!"