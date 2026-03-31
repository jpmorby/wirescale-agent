package main

import (
	"context"
	"fmt"
	"log"
	"net"
	"os"
	"os/signal"
	"runtime"
	"strings"
	"syscall"
	"time"
)

const (
	pollInterval     = 30 * time.Second
	endpointInterval = 60 * time.Second
)

// Engine manages the WireScale agent lifecycle.
type Engine struct {
	client   *Client
	keyPair  *KeyPair
	nodeID   string
	ipv4     string
	ipv6     string
	dnsName  string
	dns      DNSConfig
	authKey  string
	cancel   context.CancelFunc
}

// NewEngine creates a new Engine.
func NewEngine(client *Client, authKey string) *Engine {
	return &Engine{
		client:  client,
		authKey: authKey,
	}
}

// Start runs the main agent loop. It blocks until the context is cancelled
// or a termination signal is received.
func (e *Engine) Start(ctx context.Context) error {
	ctx, cancel := context.WithCancel(ctx)
	e.cancel = cancel
	defer cancel()

	// Handle OS signals for graceful shutdown.
	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
	go func() {
		sig := <-sigCh
		log.Printf("Received signal %s, shutting down...", sig)
		cancel()
	}()

	// Generate a key pair.
	kp, err := GenerateKeyPair()
	if err != nil {
		return fmt.Errorf("cannot generate key pair: %w", err)
	}
	e.keyPair = kp

	// Register with the coordination server.
	if err := e.register(); err != nil {
		return fmt.Errorf("registration failed: %w", err)
	}

	log.Printf("Registered as %s (IPv4: %s, IPv6: %s, DNS: %s)",
		e.nodeID, e.ipv4, e.ipv6, e.dnsName)

	// Initial poll and configure.
	if err := e.pollAndConfigure(); err != nil {
		log.Printf("Initial poll failed: %v", err)
	}

	// Report endpoints.
	if err := e.reportEndpoints(); err != nil {
		log.Printf("Endpoint report failed: %v", err)
	}

	// Main loop.
	pollTicker := time.NewTicker(pollInterval)
	endpointTicker := time.NewTicker(endpointInterval)
	defer pollTicker.Stop()
	defer endpointTicker.Stop()

	for {
		select {
		case <-ctx.Done():
			return e.shutdown()
		case <-pollTicker.C:
			if err := e.pollAndConfigure(); err != nil {
				log.Printf("Poll failed: %v", err)
			}
		case <-endpointTicker.C:
			if err := e.reportEndpoints(); err != nil {
				log.Printf("Endpoint report failed: %v", err)
			}
		}
	}
}

// register performs device registration.
func (e *Engine) register() error {
	hostname, err := os.Hostname()
	if err != nil {
		hostname = "unknown"
	}

	osName := runtime.GOOS

	var resp *RegisterResponse

	if e.authKey != "" {
		resp, err = e.client.RegisterWithAuthKey(
			e.authKey, hostname, osName, e.keyPair.PublicKey, Version,
		)
	} else {
		resp, err = e.client.RegisterDevice(
			hostname, osName, e.keyPair.PublicKey, Version,
		)
	}
	if err != nil {
		return err
	}

	e.nodeID = resp.Device.NodeID
	e.ipv4 = resp.Device.IPv4Address
	e.ipv6 = resp.Device.IPv6Address
	e.dnsName = resp.Device.DNSName

	// Save state so other commands (status, down) can reference it.
	auth, _ := LoadAuth()
	if auth == nil {
		auth = &AuthState{}
	}
	auth.NodeID = e.nodeID
	auth.ServerURL = e.client.BaseURL
	if err := SaveAuth(auth); err != nil {
		log.Printf("Warning: cannot save auth state: %v", err)
	}

	return nil
}

// pollAndConfigure fetches the latest network state and applies it.
func (e *Engine) pollAndConfigure() error {
	poll, err := e.client.Poll(e.nodeID)
	if err != nil {
		return err
	}

	// Build WireGuard peer configs.
	var peers []PeerConfig
	for _, p := range poll.Peers {
		endpoint := ""
		if len(p.Endpoints) > 0 {
			endpoint = p.Endpoints[0]
		}
		peers = append(peers, PeerConfig{
			PublicKey:           p.PublicKey,
			Endpoint:            endpoint,
			AllowedIPs:          p.AllowedIPs,
			PersistentKeepalive: 25,
		})
	}

	// Configure or update the WireGuard interface.
	cfg := InterfaceConfig{
		PrivateKey: e.keyPair.PrivateKey,
		Address:    e.ipv4 + "/32",
		Address6:   e.ipv6 + "/128",
		ListenPort: 0, // Let the kernel pick a port.
		MTU:        1280,
	}

	if len(poll.DNS.Nameservers) > 0 {
		cfg.DNS = poll.DNS.Nameservers
	}

	if err := ConfigureInterface(cfg, peers); err != nil {
		return fmt.Errorf("cannot configure interface: %w", err)
	}

	// Configure DNS.
	if len(poll.DNS.Nameservers) > 0 {
		e.dns = poll.DNS
		if err := ConfigureDNS(poll.DNS); err != nil {
			log.Printf("Warning: DNS configuration failed: %v", err)
		}
	}

	log.Printf("Network updated: %d peer(s)", len(peers))
	return nil
}

// reportEndpoints discovers and reports local endpoints to the coordination server.
func (e *Engine) reportEndpoints() error {
	endpoints, err := discoverEndpoints()
	if err != nil {
		return fmt.Errorf("cannot discover endpoints: %w", err)
	}

	if len(endpoints) == 0 {
		return nil
	}

	return e.client.UpdateEndpoints(e.nodeID, endpoints)
}

// shutdown performs a clean disconnect.
func (e *Engine) shutdown() error {
	log.Println("Shutting down...")

	if e.nodeID != "" {
		if err := e.client.Disconnect(e.nodeID); err != nil {
			log.Printf("Warning: disconnect notification failed: %v", err)
		}
	}

	if err := RestoreDNS(); err != nil {
		log.Printf("Warning: DNS restore failed: %v", err)
	}

	if err := TeardownInterface(); err != nil {
		log.Printf("Warning: interface teardown failed: %v", err)
	}

	log.Println("Shutdown complete")
	return nil
}

// discoverEndpoints finds local IP addresses suitable for WireGuard endpoints.
func discoverEndpoints() ([]string, error) {
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil, err
	}

	var endpoints []string
	for _, iface := range ifaces {
		// Skip loopback, down interfaces, and our own WireGuard interface.
		if iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		if iface.Flags&net.FlagUp == 0 {
			continue
		}
		if iface.Name == interfaceName {
			continue
		}

		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}

		for _, addr := range addrs {
			ipNet, ok := addr.(*net.IPNet)
			if !ok {
				continue
			}

			ip := ipNet.IP
			// Skip link-local addresses.
			if ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() {
				continue
			}
			// Skip loopback.
			if ip.IsLoopback() {
				continue
			}

			// Include both IPv4 and IPv6 global unicast addresses.
			if ip.IsGlobalUnicast() {
				endpoints = append(endpoints, ip.String())
			}
		}
	}

	return endpoints, nil
}

// formatPeersTable returns a formatted table of peers for display.
func formatPeersTable(peers []PeerInfo) string {
	if len(peers) == 0 {
		return "  No peers connected\n"
	}

	var b strings.Builder
	for _, p := range peers {
		status := "offline"
		if p.IsOnline {
			status = "online"
		}
		b.WriteString(fmt.Sprintf("  %-30s %-16s %-8s %s\n",
			p.DNSName, strings.Join(p.AllowedIPs, ","), status, p.PublicKey[:12]+"..."))
	}
	return b.String()
}
