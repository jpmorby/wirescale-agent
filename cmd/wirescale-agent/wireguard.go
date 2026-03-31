package main

import (
	"crypto/rand"
	"encoding/base64"
	"fmt"
	"log"
	"os"
	"os/exec"
	"strings"

	"golang.org/x/crypto/curve25519"
)

const (
	interfaceName = "ws0"
	configPath    = "/etc/wireguard/ws0.conf"
)

// InterfaceConfig holds the configuration for the WireGuard interface.
type InterfaceConfig struct {
	PrivateKey string
	Address    string   // e.g. "100.64.0.1/32"
	Address6   string   // e.g. "fd7a:115c:a1e0::1/128"
	ListenPort int
	DNS        []string
	MTU        int
}

// PeerConfig holds the WireGuard configuration for a single peer.
type PeerConfig struct {
	PublicKey           string
	Endpoint            string
	AllowedIPs          []string
	PersistentKeepalive int
}

// KeyPair holds a WireGuard key pair.
type KeyPair struct {
	PrivateKey string
	PublicKey  string
}

// GenerateKeyPair generates a Curve25519 key pair for WireGuard.
func GenerateKeyPair() (*KeyPair, error) {
	var privateKey [32]byte
	if _, err := rand.Read(privateKey[:]); err != nil {
		return nil, fmt.Errorf("cannot generate random bytes: %w", err)
	}

	// Clamp the private key per Curve25519 spec.
	privateKey[0] &= 248
	privateKey[31] &= 127
	privateKey[31] |= 64

	publicKey, err := curve25519.X25519(privateKey[:], curve25519.Basepoint)
	if err != nil {
		return nil, fmt.Errorf("cannot compute public key: %w", err)
	}

	return &KeyPair{
		PrivateKey: base64.StdEncoding.EncodeToString(privateKey[:]),
		PublicKey:  base64.StdEncoding.EncodeToString(publicKey),
	}, nil
}

// ConfigureInterface writes the WireGuard config file and brings up the interface.
func ConfigureInterface(cfg InterfaceConfig, peers []PeerConfig) error {
	if err := os.MkdirAll("/etc/wireguard", 0700); err != nil {
		return fmt.Errorf("cannot create /etc/wireguard: %w", err)
	}

	conf := buildConfig(cfg, peers)

	if err := os.WriteFile(configPath, []byte(conf), 0600); err != nil {
		return fmt.Errorf("cannot write config: %w", err)
	}

	log.Printf("Wrote WireGuard config to %s", configPath)

	// Try wg-quick first; fall back to manual setup.
	if wgQuickPath, err := exec.LookPath("wg-quick"); err == nil {
		// Bring down existing interface if it exists.
		_ = runCommand(wgQuickPath, "down", interfaceName)

		if err := runCommand(wgQuickPath, "up", interfaceName); err != nil {
			return fmt.Errorf("wg-quick up failed: %w", err)
		}
		log.Printf("Interface %s is up via wg-quick", interfaceName)
		return nil
	}

	return manualInterfaceUp(cfg)
}

// manualInterfaceUp creates the interface and applies config using ip and wg commands.
func manualInterfaceUp(cfg InterfaceConfig) error {
	// Delete existing interface if present.
	_ = runCommand("ip", "link", "delete", interfaceName)

	if err := runCommand("ip", "link", "add", interfaceName, "type", "wireguard"); err != nil {
		return fmt.Errorf("cannot create interface: %w", err)
	}

	if err := runCommand("wg", "setconf", interfaceName, configPath); err != nil {
		return fmt.Errorf("cannot apply wg config: %w", err)
	}

	if cfg.Address != "" {
		if err := runCommand("ip", "address", "add", cfg.Address, "dev", interfaceName); err != nil {
			return fmt.Errorf("cannot assign IPv4 address: %w", err)
		}
	}
	if cfg.Address6 != "" {
		if err := runCommand("ip", "-6", "address", "add", cfg.Address6, "dev", interfaceName); err != nil {
			return fmt.Errorf("cannot assign IPv6 address: %w", err)
		}
	}

	mtu := cfg.MTU
	if mtu == 0 {
		mtu = 1280
	}
	if err := runCommand("ip", "link", "set", interfaceName, "mtu", fmt.Sprintf("%d", mtu), "up"); err != nil {
		return fmt.Errorf("cannot bring interface up: %w", err)
	}

	log.Printf("Interface %s is up (manual setup)", interfaceName)
	return nil
}

// UpdatePeers updates the peer list on a running interface.
func UpdatePeers(peers []PeerConfig) error {
	// Strip existing peers.
	output, err := exec.Command("wg", "show", interfaceName, "peers").Output()
	if err != nil {
		return fmt.Errorf("cannot list current peers: %w", err)
	}

	for _, pubkey := range strings.Split(strings.TrimSpace(string(output)), "\n") {
		if pubkey == "" {
			continue
		}
		_ = runCommand("wg", "set", interfaceName, "peer", pubkey, "remove")
	}

	// Add new peers.
	for _, p := range peers {
		args := []string{"set", interfaceName, "peer", p.PublicKey}
		if p.Endpoint != "" {
			args = append(args, "endpoint", p.Endpoint)
		}
		if len(p.AllowedIPs) > 0 {
			args = append(args, "allowed-ips", strings.Join(p.AllowedIPs, ","))
		}
		keepalive := p.PersistentKeepalive
		if keepalive == 0 {
			keepalive = 25
		}
		args = append(args, "persistent-keepalive", fmt.Sprintf("%d", keepalive))

		if err := runCommand("wg", args...); err != nil {
			log.Printf("Warning: cannot add peer %s: %v", p.PublicKey[:12]+"...", err)
		}
	}

	// Add routes for peer allowed IPs.
	for _, p := range peers {
		for _, cidr := range p.AllowedIPs {
			_ = runCommand("ip", "route", "replace", cidr, "dev", interfaceName)
		}
	}

	return nil
}

// TeardownInterface removes the WireGuard interface and config.
func TeardownInterface() error {
	if wgQuickPath, err := exec.LookPath("wg-quick"); err == nil {
		if err := runCommand(wgQuickPath, "down", interfaceName); err != nil {
			log.Printf("wg-quick down failed, trying manual teardown: %v", err)
		} else {
			log.Printf("Interface %s is down", interfaceName)
			return nil
		}
	}

	if err := runCommand("ip", "link", "delete", interfaceName); err != nil {
		return fmt.Errorf("cannot remove interface: %w", err)
	}

	log.Printf("Interface %s removed", interfaceName)
	return nil
}

// WGStatus holds current WireGuard interface status.
type WGStatus struct {
	Interface  string
	PublicKey  string
	ListenPort string
	Peers      []WGPeerStatus
}

// WGPeerStatus holds status for a single peer.
type WGPeerStatus struct {
	PublicKey       string
	Endpoint        string
	AllowedIPs      string
	LatestHandshake string
	Transfer        string
}

// GetStatus reads the current WireGuard status.
func GetStatus() (*WGStatus, error) {
	output, err := exec.Command("wg", "show", interfaceName).CombinedOutput()
	if err != nil {
		return nil, fmt.Errorf("wg show failed: %w (%s)", err, string(output))
	}

	status := &WGStatus{Interface: interfaceName}
	var currentPeer *WGPeerStatus

	for _, line := range strings.Split(string(output), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}

		key, value, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		key = strings.TrimSpace(key)
		value = strings.TrimSpace(value)

		switch key {
		case "public key":
			if currentPeer == nil {
				status.PublicKey = value
			} else {
				currentPeer.PublicKey = value
			}
		case "listening port":
			status.ListenPort = value
		case "peer":
			peer := WGPeerStatus{PublicKey: value}
			status.Peers = append(status.Peers, peer)
			currentPeer = &status.Peers[len(status.Peers)-1]
		case "endpoint":
			if currentPeer != nil {
				currentPeer.Endpoint = value
			}
		case "allowed ips":
			if currentPeer != nil {
				currentPeer.AllowedIPs = value
			}
		case "latest handshake":
			if currentPeer != nil {
				currentPeer.LatestHandshake = value
			}
		case "transfer":
			if currentPeer != nil {
				currentPeer.Transfer = value
			}
		}
	}

	return status, nil
}

// buildConfig generates the wg-quick compatible config file content.
func buildConfig(cfg InterfaceConfig, peers []PeerConfig) string {
	var b strings.Builder

	b.WriteString("[Interface]\n")
	b.WriteString(fmt.Sprintf("PrivateKey = %s\n", cfg.PrivateKey))

	if cfg.ListenPort > 0 {
		b.WriteString(fmt.Sprintf("ListenPort = %d\n", cfg.ListenPort))
	}

	if cfg.Address != "" {
		addr := cfg.Address
		if cfg.Address6 != "" {
			addr += ", " + cfg.Address6
		}
		b.WriteString(fmt.Sprintf("Address = %s\n", addr))
	}

	if len(cfg.DNS) > 0 {
		b.WriteString(fmt.Sprintf("DNS = %s\n", strings.Join(cfg.DNS, ", ")))
	}

	mtu := cfg.MTU
	if mtu == 0 {
		mtu = 1280
	}
	b.WriteString(fmt.Sprintf("MTU = %d\n", mtu))

	for _, p := range peers {
		b.WriteString("\n[Peer]\n")
		b.WriteString(fmt.Sprintf("PublicKey = %s\n", p.PublicKey))
		if p.Endpoint != "" {
			b.WriteString(fmt.Sprintf("Endpoint = %s\n", p.Endpoint))
		}
		if len(p.AllowedIPs) > 0 {
			b.WriteString(fmt.Sprintf("AllowedIPs = %s\n", strings.Join(p.AllowedIPs, ", ")))
		}
		keepalive := p.PersistentKeepalive
		if keepalive == 0 {
			keepalive = 25
		}
		b.WriteString(fmt.Sprintf("PersistentKeepalive = %d\n", keepalive))
	}

	return b.String()
}

// runCommand executes a system command and returns an error if it fails.
func runCommand(name string, args ...string) error {
	cmd := exec.Command(name, args...)
	output, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("%s %s: %w (%s)", name, strings.Join(args, " "), err, strings.TrimSpace(string(output)))
	}
	return nil
}
