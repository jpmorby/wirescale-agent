# WireScale Agent

The client agent for [WireScale](https://wirescale.dev) — a zero-trust networking platform built on WireGuard.

## Install

```sh
curl -fsSL https://get.wirescale.dev | sh
```

Or with automatic service setup:

```sh
curl -fsSL https://get.wirescale.dev | sh -s -- --service
```

### Manual download

Pre-built binaries are available on the [releases page](https://github.com/jpmorby/wirescale-agent/releases).

| Platform | Architecture | Binary |
|----------|-------------|--------|
| Linux    | amd64       | `wirescale-linux-amd64` |
| Linux    | arm64       | `wirescale-linux-arm64` |
| macOS    | amd64       | `wirescale-darwin-amd64` |
| macOS    | arm64 (M1+) | `wirescale-darwin-arm64` |
| Windows  | amd64       | `wirescale-windows-amd64.exe` |

## Usage

```sh
# Authenticate
wirescale login

# Connect to your network
wirescale up

# Connect using an auth key (headless/server use)
wirescale up --auth-key tskey-auth-xxxxx

# Check status
wirescale status

# Show assigned IPs
wirescale ip

# Disconnect
wirescale down
```

### Connecting to a self-hosted server

```sh
wirescale --login-server https://your-server.example.com up
```

Or set the environment variable:

```sh
export WIRESCALE_LOGIN_SERVER=https://your-server.example.com
wirescale up
```

## Building from source

Requires Go 1.22+.

```sh
git clone https://github.com/jpmorby/wirescale-agent
cd wirescale-agent
go build -o wirescale ./cmd/wirescale-agent
```

## License

MIT
