#!/bin/sh
# WireScale Agent Installer
# Usage: curl -fsSL https://get.wirescale.dev | sh
set -e

REPO="jpmorby/wirescale-agent"
INSTALL_DIR="/usr/local/bin"
SERVICE_NAME="wirescale"

# Colours
RED='\033[0;31m'
GREEN='\033[0;32m'
YELLOW='\033[1;33m'
NC='\033[0m'

info()    { printf "${GREEN}[wirescale]${NC} %s\n" "$1"; }
warn()    { printf "${YELLOW}[wirescale]${NC} %s\n" "$1"; }
error()   { printf "${RED}[wirescale]${NC} %s\n" "$1" >&2; exit 1; }

need_cmd() { command -v "$1" >/dev/null 2>&1 || error "Required command not found: $1"; }

# ---------------------------------------------------------------------------
# Detect OS and architecture
# ---------------------------------------------------------------------------
detect_platform() {
    OS=$(uname -s | tr '[:upper:]' '[:lower:]')
    ARCH=$(uname -m)

    case "$OS" in
        linux)  OS="linux" ;;
        darwin) OS="darwin" ;;
        *)      error "Unsupported operating system: $OS" ;;
    esac

    case "$ARCH" in
        x86_64|amd64)   ARCH="amd64" ;;
        aarch64|arm64)  ARCH="arm64" ;;
        *)              error "Unsupported architecture: $ARCH" ;;
    esac
}

# ---------------------------------------------------------------------------
# Checksum verification (handles both Linux sha256sum and macOS shasum)
# ---------------------------------------------------------------------------
sha256() {
    if command -v sha256sum >/dev/null 2>&1; then
        sha256sum "$1" | awk '{print $1}'
    elif command -v shasum >/dev/null 2>&1; then
        shasum -a 256 "$1" | awk '{print $1}'
    else
        warn "No checksum utility found — skipping verification"
        echo "skip"
    fi
}

verify_checksum() {
    FILE="$1"
    CHECKSUMS_FILE="$2"
    BINARY_NAME="$3"

    EXPECTED=$(grep "$BINARY_NAME" "$CHECKSUMS_FILE" | awk '{print $1}')
    if [ -z "$EXPECTED" ]; then
        warn "No checksum entry for $BINARY_NAME — skipping verification"
        return
    fi

    ACTUAL=$(sha256 "$FILE")
    if [ "$ACTUAL" = "skip" ]; then return; fi

    if [ "$EXPECTED" != "$ACTUAL" ]; then
        error "Checksum mismatch for $BINARY_NAME (expected $EXPECTED, got $ACTUAL)"
    fi
    info "Checksum verified."
}

# ---------------------------------------------------------------------------
# Resolve latest release version from GitHub
# ---------------------------------------------------------------------------
resolve_version() {
    need_cmd curl
    VERSION=$(curl -fsSL "https://api.github.com/repos/${REPO}/releases/latest" \
        | grep '"tag_name"' \
        | sed 's/.*"tag_name": *"\([^"]*\)".*/\1/')

    [ -n "$VERSION" ] || error "Could not determine latest version. Check your internet connection."
}

# ---------------------------------------------------------------------------
# Download and install the binary
# ---------------------------------------------------------------------------
install_binary() {
    BINARY_NAME="wirescale-${OS}-${ARCH}"
    DOWNLOAD_URL="https://github.com/${REPO}/releases/download/${VERSION}/${BINARY_NAME}"
    CHECKSUMS_URL="https://github.com/${REPO}/releases/download/${VERSION}/checksums.txt"

    info "Installing wirescale ${VERSION} (${OS}/${ARCH})..."

    TMP_DIR=$(mktemp -d)
    TMP_BIN="${TMP_DIR}/wirescale"
    TMP_SUMS="${TMP_DIR}/checksums.txt"

    curl -fsSL "$DOWNLOAD_URL" -o "$TMP_BIN" || error "Download failed: $DOWNLOAD_URL"
    curl -fsSL "$CHECKSUMS_URL" -o "$TMP_SUMS" 2>/dev/null || warn "Could not fetch checksums — skipping verification"

    if [ -f "$TMP_SUMS" ]; then
        verify_checksum "$TMP_BIN" "$TMP_SUMS" "$BINARY_NAME"
    fi

    chmod +x "$TMP_BIN"

    if [ -w "$INSTALL_DIR" ]; then
        mv "$TMP_BIN" "${INSTALL_DIR}/wirescale"
    else
        info "Installing to ${INSTALL_DIR} (sudo required)..."
        sudo mv "$TMP_BIN" "${INSTALL_DIR}/wirescale"
    fi

    rm -rf "$TMP_DIR"
    info "wirescale installed to ${INSTALL_DIR}/wirescale"
}

# ---------------------------------------------------------------------------
# Optional: install as a system service
# ---------------------------------------------------------------------------
install_service_linux() {
    if ! command -v systemctl >/dev/null 2>&1; then return; fi

    UNIT_FILE="/etc/systemd/system/${SERVICE_NAME}.service"
    cat > /tmp/wirescale.service <<EOF
[Unit]
Description=WireScale Network Agent
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
ExecStart=${INSTALL_DIR}/wirescale up
ExecStop=${INSTALL_DIR}/wirescale down
Restart=on-failure
RestartSec=5
Environment=WIRESCALE_LOGIN_SERVER=https://login.wirescale.dev

[Install]
WantedBy=multi-user.target
EOF

    if [ -w "/etc/systemd/system" ]; then
        mv /tmp/wirescale.service "$UNIT_FILE"
        systemctl daemon-reload
        info "systemd service installed. Enable with: sudo systemctl enable --now wirescale"
    else
        sudo mv /tmp/wirescale.service "$UNIT_FILE"
        sudo systemctl daemon-reload
        info "systemd service installed. Enable with: sudo systemctl enable --now wirescale"
    fi
}

install_service_macos() {
    PLIST_DIR="${HOME}/Library/LaunchAgents"
    PLIST="${PLIST_DIR}/dev.wirescale.agent.plist"

    mkdir -p "$PLIST_DIR"
    cat > "$PLIST" <<EOF
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
    <key>Label</key>
    <string>dev.wirescale.agent</string>
    <key>ProgramArguments</key>
    <array>
        <string>${INSTALL_DIR}/wirescale</string>
        <string>up</string>
    </array>
    <key>EnvironmentVariables</key>
    <dict>
        <key>WIRESCALE_LOGIN_SERVER</key>
        <string>https://login.wirescale.dev</string>
    </dict>
    <key>RunAtLoad</key>
    <false/>
    <key>KeepAlive</key>
    <true/>
    <key>StandardErrorPath</key>
    <string>/tmp/wirescale.log</string>
    <key>StandardOutPath</key>
    <string>/tmp/wirescale.log</string>
</dict>
</plist>
EOF
    info "launchd plist installed to ${PLIST}"
    info "Start with: launchctl load ${PLIST}"
}

# ---------------------------------------------------------------------------
# Main
# ---------------------------------------------------------------------------
main() {
    need_cmd curl
    detect_platform
    resolve_version
    install_binary

    # Service setup is opt-in — only if --service flag passed
    if [ "${1:-}" = "--service" ]; then
        case "$OS" in
            linux)  install_service_linux ;;
            darwin) install_service_macos ;;
        esac
    fi

    echo ""
    info "Installation complete!"
    echo ""
    echo "  Next steps:"
    echo "    1. Log in:     wirescale login"
    echo "    2. Connect:    wirescale up"
    echo "    3. Check:      wirescale status"
    echo ""
}

main "$@"
