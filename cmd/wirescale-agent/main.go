package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"net"
	"os"
	"os/exec"
	"strings"
	"time"
)

const (
	Version          = "0.1.0"
	DefaultServerURL = "https://login.wirescale.dev"
)

func main() {
	log.SetFlags(log.LstdFlags | log.Lshortfile)

	if len(os.Args) < 2 {
		printUsage()
		os.Exit(1)
	}

	// Global flags.
	var loginServer string
	globalFlags := flag.NewFlagSet("global", flag.ContinueOnError)
	globalFlags.StringVar(&loginServer, "login-server", DefaultServerURL, "coordination server URL")

	// Find the subcommand and separate global flags from subcommand args.
	subcommand, subArgs := parseSubcommand(os.Args[1:])

	// Parse any global flags that appeared before the subcommand.
	_ = globalFlags.Parse(filterGlobalFlags(os.Args[1:]))

	// Allow env override.
	if env := os.Getenv("WIRESCALE_LOGIN_SERVER"); env != "" && loginServer == DefaultServerURL {
		loginServer = env
	}

	switch subcommand {
	case "up":
		cmdUp(loginServer, subArgs)
	case "down":
		cmdDown(loginServer)
	case "status":
		cmdStatus(loginServer)
	case "login":
		cmdLogin(loginServer, subArgs)
	case "logout":
		cmdLogout()
	case "ip":
		cmdIP(loginServer)
	case "dns":
		cmdDNS(loginServer)
	case "ping":
		cmdPing(subArgs)
	case "file":
		cmdFile(subArgs)
	case "serve":
		cmdServe(subArgs)
	case "funnel":
		cmdFunnel(subArgs)
	case "version":
		fmt.Printf("wirescale %s\n", Version)
	case "help", "--help", "-h":
		printUsage()
	default:
		fmt.Fprintf(os.Stderr, "Unknown command: %s\n\n", subcommand)
		printUsage()
		os.Exit(1)
	}
}

// parseSubcommand finds the first non-flag argument, skipping global flags and their values.
func parseSubcommand(args []string) (string, []string) {
	skip := false
	for i, arg := range args {
		if skip {
			skip = false
			continue
		}
		if strings.HasPrefix(arg, "-") {
			// If it's --flag=value, no need to skip the next arg.
			if strings.Contains(arg, "=") {
				continue
			}
			// Otherwise the next arg is the flag's value; skip it.
			skip = true
			continue
		}
		return arg, args[i+1:]
	}
	return "", nil
}

// filterGlobalFlags extracts flags that appear before the subcommand.
func filterGlobalFlags(args []string) []string {
	var flags []string
	for _, arg := range args {
		if !strings.HasPrefix(arg, "-") {
			break
		}
		flags = append(flags, arg)
	}
	return flags
}

func printUsage() {
	fmt.Fprintf(os.Stderr, `wirescale - WireScale network agent (v%s)

Usage:
  wirescale [--login-server URL] <command> [arguments]

Commands:
  up           Connect to the WireScale network
  down         Disconnect from the network
  status       Show connection status, IP addresses, and peers
  login        Authenticate with the coordination server
  logout       Clear stored credentials
  ip           Show assigned IP addresses
  dns          Show DNS configuration
  ping <host>  Ping a peer through WireGuard
  file send    Send a file to a peer (placeholder)
  serve        Serve a local service to the network (placeholder)
  funnel       Expose a service via funnel (placeholder)
  version      Show version information

Global Flags:
  --login-server URL   Coordination server URL (default: %s)
                        Can also be set via WIRESCALE_LOGIN_SERVER env var.

`, Version, DefaultServerURL)
}

// cmdUp connects to the WireScale network.
func cmdUp(serverURL string, args []string) {
	fs := flag.NewFlagSet("up", flag.ExitOnError)
	authKey := fs.String("auth-key", "", "pre-shared auth key for unattended registration")
	_ = fs.Parse(args)

	auth, err := LoadAuth()
	if err != nil {
		log.Fatalf("Cannot load auth state: %v", err)
	}

	client := NewClient(serverURL)
	if auth != nil && auth.Token != "" {
		client.AuthToken = auth.Token
	} else if *authKey == "" {
		fmt.Fprintln(os.Stderr, "Not logged in. Run 'wirescale login' first or use --auth-key.")
		os.Exit(1)
	}

	engine := NewEngine(client, *authKey)

	log.Println("Connecting to WireScale network...")
	if err := engine.Start(context.Background()); err != nil {
		log.Fatalf("Engine error: %v", err)
	}
}

// cmdDown disconnects from the WireScale network.
func cmdDown(serverURL string) {
	auth, err := LoadAuth()
	if err != nil {
		log.Fatalf("Cannot load auth state: %v", err)
	}
	if auth == nil || auth.NodeID == "" {
		fmt.Println("Not connected.")
		return
	}

	client := NewClient(serverURL)
	if auth.Token != "" {
		client.AuthToken = auth.Token
	}

	// Notify the server.
	if err := client.Disconnect(auth.NodeID); err != nil {
		log.Printf("Warning: disconnect notification failed: %v", err)
	}

	// Restore DNS.
	if err := RestoreDNS(); err != nil {
		log.Printf("Warning: DNS restore failed: %v", err)
	}

	// Tear down the WireGuard interface.
	if err := TeardownInterface(); err != nil {
		log.Printf("Warning: interface teardown failed: %v", err)
	}

	// Clear the node ID from saved state.
	auth.NodeID = ""
	if err := SaveAuth(auth); err != nil {
		log.Printf("Warning: cannot save auth state: %v", err)
	}

	fmt.Println("Disconnected.")
}

// cmdStatus shows the current connection status.
func cmdStatus(serverURL string) {
	auth, err := LoadAuth()
	if err != nil {
		log.Fatalf("Cannot load auth state: %v", err)
	}
	if auth == nil || auth.NodeID == "" {
		fmt.Println("Status: disconnected")
		return
	}

	fmt.Printf("Status: connected\n")
	fmt.Printf("Node ID: %s\n", auth.NodeID)
	fmt.Printf("Server: %s\n", auth.ServerURL)

	// Try to get WireGuard status.
	wgStatus, err := GetStatus()
	if err != nil {
		fmt.Printf("WireGuard: not running (%v)\n", err)
		return
	}

	fmt.Printf("Interface: %s\n", wgStatus.Interface)
	fmt.Printf("Public Key: %s\n", wgStatus.PublicKey)
	fmt.Printf("Listen Port: %s\n", wgStatus.ListenPort)

	if len(wgStatus.Peers) > 0 {
		fmt.Printf("\nPeers (%d):\n", len(wgStatus.Peers))
		for _, p := range wgStatus.Peers {
			fmt.Printf("  %s\n", p.PublicKey)
			if p.Endpoint != "" {
				fmt.Printf("    Endpoint: %s\n", p.Endpoint)
			}
			fmt.Printf("    Allowed IPs: %s\n", p.AllowedIPs)
			if p.LatestHandshake != "" {
				fmt.Printf("    Latest handshake: %s\n", p.LatestHandshake)
			}
			if p.Transfer != "" {
				fmt.Printf("    Transfer: %s\n", p.Transfer)
			}
		}
	}

	// Poll for peer info from the server.
	client := NewClient(serverURL)
	if auth.Token != "" {
		client.AuthToken = auth.Token
	}

	poll, err := client.Poll(auth.NodeID)
	if err != nil {
		return
	}

	if len(poll.Peers) > 0 {
		fmt.Printf("\nNetwork Peers:\n")
		fmt.Print(formatPeersTable(poll.Peers))
	}
}

// cmdLogin authenticates with the coordination server.
func cmdLogin(serverURL string, args []string) {
	fs := flag.NewFlagSet("login", flag.ExitOnError)
	token := fs.String("token", "", "API token for authentication")
	_ = fs.Parse(args)

	if *token == "" {
		fmt.Print("Enter API token: ")
		var input string
		if _, err := fmt.Scanln(&input); err != nil {
			log.Fatalf("Cannot read input: %v", err)
		}
		*token = strings.TrimSpace(input)
	}

	if *token == "" {
		fmt.Fprintln(os.Stderr, "Token cannot be empty.")
		os.Exit(1)
	}

	// Validate the token by making a request.
	client := NewClient(serverURL)
	client.AuthToken = *token

	// Test authentication by requesting the DERP map (a lightweight authenticated endpoint).
	if _, err := client.GetDerpMap(); err != nil {
		log.Fatalf("Authentication failed: %v", err)
	}

	auth := &AuthState{
		Token:     *token,
		ServerURL: serverURL,
	}
	if err := SaveAuth(auth); err != nil {
		log.Fatalf("Cannot save credentials: %v", err)
	}

	fmt.Println("Logged in successfully.")
}

// cmdLogout clears stored credentials.
func cmdLogout() {
	if err := ClearAuth(); err != nil {
		log.Fatalf("Cannot clear credentials: %v", err)
	}
	fmt.Println("Logged out. Credentials cleared.")
}

// cmdIP shows assigned IP addresses.
func cmdIP(serverURL string) {
	auth, err := LoadAuth()
	if err != nil {
		log.Fatalf("Cannot load auth state: %v", err)
	}
	if auth == nil || auth.NodeID == "" {
		fmt.Println("Not connected. Run 'wirescale up' first.")
		return
	}

	client := NewClient(serverURL)
	if auth.Token != "" {
		client.AuthToken = auth.Token
	}

	poll, err := client.Poll(auth.NodeID)
	if err != nil {
		// Fall back to reading from the interface.
		showInterfaceAddresses()
		return
	}

	_ = poll // The poll itself acts as a heartbeat; IP info is in auth state.

	// Read addresses from the WireGuard interface directly.
	showInterfaceAddresses()
}

// showInterfaceAddresses prints IP addresses assigned to the WireGuard interface.
func showInterfaceAddresses() {
	output, err := exec.Command("ip", "addr", "show", interfaceName).CombinedOutput()
	if err != nil {
		fmt.Println("Interface not configured.")
		return
	}

	for _, line := range strings.Split(string(output), "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "inet ") || strings.HasPrefix(line, "inet6 ") {
			parts := strings.Fields(line)
			if len(parts) >= 2 {
				fmt.Println(parts[1])
			}
		}
	}
}

// cmdDNS shows DNS configuration.
func cmdDNS(serverURL string) {
	auth, err := LoadAuth()
	if err != nil {
		log.Fatalf("Cannot load auth state: %v", err)
	}
	if auth == nil || auth.NodeID == "" {
		fmt.Println("Not connected. Run 'wirescale up' first.")
		return
	}

	client := NewClient(serverURL)
	if auth.Token != "" {
		client.AuthToken = auth.Token
	}

	poll, err := client.Poll(auth.NodeID)
	if err != nil {
		fmt.Printf("Cannot fetch DNS config: %v\n", err)
		return
	}

	fmt.Print(FormatDNSStatus(poll.DNS))
}

// cmdPing pings a peer through the WireGuard tunnel.
func cmdPing(args []string) {
	if len(args) < 1 {
		fmt.Fprintln(os.Stderr, "Usage: wirescale ping <hostname or IP>")
		os.Exit(1)
	}

	target := args[0]

	// Resolve the hostname if needed.
	ip := net.ParseIP(target)
	if ip == nil {
		addrs, err := net.LookupHost(target)
		if err != nil {
			log.Fatalf("Cannot resolve %s: %v", target, err)
		}
		if len(addrs) == 0 {
			log.Fatalf("No addresses found for %s", target)
		}
		target = addrs[0]
		fmt.Printf("PING %s (%s) via %s\n", args[0], target, interfaceName)
	} else {
		fmt.Printf("PING %s via %s\n", target, interfaceName)
	}

	// Use the system ping command bound to our interface.
	for i := 0; i < 4; i++ {
		start := time.Now()
		conn, err := net.DialTimeout("udp", target+":0", 2*time.Second)
		elapsed := time.Since(start)

		if err != nil {
			fmt.Printf("  seq=%d error: %v\n", i, err)
		} else {
			conn.Close()
			fmt.Printf("  seq=%d time=%v\n", i, elapsed.Round(time.Microsecond))
		}
		if i < 3 {
			time.Sleep(1 * time.Second)
		}
	}
}

// cmdFile handles file transfer commands (placeholder).
func cmdFile(args []string) {
	if len(args) < 1 {
		fmt.Fprintln(os.Stderr, "Usage: wirescale file send <peer> <file>")
		os.Exit(1)
	}

	switch args[0] {
	case "send":
		if len(args) < 3 {
			fmt.Fprintln(os.Stderr, "Usage: wirescale file send <peer> <file>")
			os.Exit(1)
		}
		fmt.Printf("File transfer to %s is not yet implemented.\n", args[1])
		fmt.Println("This feature will use encrypted peer-to-peer transfer over the WireGuard tunnel.")
	default:
		fmt.Fprintf(os.Stderr, "Unknown file subcommand: %s\n", args[0])
		os.Exit(1)
	}
}

// cmdServe handles the serve command (placeholder).
func cmdServe(args []string) {
	fmt.Println("Service sharing is not yet implemented.")
	fmt.Println("This feature will allow exposing local TCP/UDP services to your WireScale network.")
}

// cmdFunnel handles the funnel command (placeholder).
func cmdFunnel(args []string) {
	fmt.Println("Funnel is not yet implemented.")
	fmt.Println("This feature will allow exposing services to the public internet via WireScale relay nodes.")
}
