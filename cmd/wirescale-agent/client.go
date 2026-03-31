package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"time"
)

// Client communicates with the WireScale coordination server.
type Client struct {
	BaseURL    string
	AuthToken  string
	HTTPClient *http.Client
}

// AuthState holds persisted authentication state.
type AuthState struct {
	Token     string `json:"token"`
	NodeID    string `json:"node_id"`
	ServerURL string `json:"server_url"`
	ExpiresAt string `json:"expires_at,omitempty"`
}

// RegisterResponse is returned from device registration endpoints.
type RegisterResponse struct {
	Device struct {
		NodeID      string `json:"node_id"`
		IPv4Address string `json:"ipv4_address"`
		IPv6Address string `json:"ipv6_address"`
		DNSName     string `json:"dns_name"`
		KeyExpiresAt string `json:"key_expires_at,omitempty"`
	} `json:"device"`
	DerpMap json.RawMessage `json:"derp_map"`
}

// PollResponse is returned from the poll endpoint.
type PollResponse struct {
	Peers       []PeerInfo      `json:"peers"`
	DNS         DNSConfig       `json:"dns"`
	FilterRules json.RawMessage `json:"filter_rules"`
	DerpMap     json.RawMessage `json:"derp_map"`
	KeyExpiresAt string         `json:"key_expires_at,omitempty"`
}

// PeerInfo describes a peer device from a poll response.
type PeerInfo struct {
	NodeID        string   `json:"node_id"`
	PublicKey     string   `json:"public_key"`
	Endpoints     []string `json:"endpoints"`
	AllowedIPs    []string `json:"allowed_ips"`
	DNSName       string   `json:"dns_name"`
	IsOnline      bool     `json:"is_online"`
	DerpRegion    *int     `json:"derp_region"`
	IsExitNode    bool     `json:"is_exit_node"`
	ApprovedRoutes []string `json:"approved_routes"`
}

// NewClient creates a new coordination API client.
func NewClient(baseURL string) *Client {
	return &Client{
		BaseURL: baseURL,
		HTTPClient: &http.Client{
			Timeout: 30 * time.Second,
		},
	}
}

// authDir returns the path to the WireScale config directory.
func authDir() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("cannot determine home directory: %w", err)
	}
	dir := filepath.Join(home, ".wirescale")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return "", fmt.Errorf("cannot create config directory: %w", err)
	}
	return dir, nil
}

// authFilePath returns the path to auth.json.
func authFilePath() (string, error) {
	dir, err := authDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "auth.json"), nil
}

// SaveAuth persists authentication state to disk.
func SaveAuth(state *AuthState) error {
	path, err := authFilePath()
	if err != nil {
		return err
	}
	data, err := json.MarshalIndent(state, "", "  ")
	if err != nil {
		return fmt.Errorf("cannot marshal auth state: %w", err)
	}
	if err := os.WriteFile(path, data, 0600); err != nil {
		return fmt.Errorf("cannot write auth file: %w", err)
	}
	return nil
}

// LoadAuth reads persisted authentication state from disk.
func LoadAuth() (*AuthState, error) {
	path, err := authFilePath()
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("cannot read auth file: %w", err)
	}
	var state AuthState
	if err := json.Unmarshal(data, &state); err != nil {
		return nil, fmt.Errorf("cannot parse auth file: %w", err)
	}
	return &state, nil
}

// ClearAuth removes the stored auth state.
func ClearAuth() error {
	path, err := authFilePath()
	if err != nil {
		return err
	}
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("cannot remove auth file: %w", err)
	}
	return nil
}

// doRequest performs an authenticated HTTP request and decodes the JSON response.
func (c *Client) doRequest(method, path string, body any, result any) error {
	var bodyReader io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return fmt.Errorf("cannot marshal request body: %w", err)
		}
		bodyReader = bytes.NewReader(data)
	}

	url := c.BaseURL + path
	req, err := http.NewRequest(method, url, bodyReader)
	if err != nil {
		return fmt.Errorf("cannot create request: %w", err)
	}

	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "wirescale-agent/"+Version)
	if c.AuthToken != "" {
		req.Header.Set("Authorization", "Bearer "+c.AuthToken)
	}

	resp, err := c.HTTPClient.Do(req)
	if err != nil {
		return fmt.Errorf("request failed: %w", err)
	}
	defer resp.Body.Close()

	respBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return fmt.Errorf("cannot read response: %w", err)
	}

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		var errResp struct {
			Error   string `json:"error"`
			Message string `json:"message"`
		}
		_ = json.Unmarshal(respBody, &errResp)
		msg := errResp.Error
		if msg == "" {
			msg = errResp.Message
		}
		if msg == "" {
			msg = string(respBody)
		}
		return fmt.Errorf("server returned %d: %s", resp.StatusCode, msg)
	}

	if result != nil {
		if err := json.Unmarshal(respBody, result); err != nil {
			return fmt.Errorf("cannot decode response: %w", err)
		}
	}

	return nil
}

// RegisterDevice registers this device with the coordination server using a bearer token.
func (c *Client) RegisterDevice(hostname, osName, publicKey, clientVersion string) (*RegisterResponse, error) {
	payload := map[string]any{
		"hostname":       hostname,
		"os":             osName,
		"client_version": clientVersion,
		"public_key":     publicKey,
	}
	var resp RegisterResponse
	if err := c.doRequest(http.MethodPost, "/api/v1/device/register", payload, &resp); err != nil {
		return nil, fmt.Errorf("register device: %w", err)
	}
	return &resp, nil
}

// RegisterWithAuthKey registers this device using a pre-shared auth key (no bearer token needed).
func (c *Client) RegisterWithAuthKey(authKey, hostname, osName, publicKey, clientVersion string) (*RegisterResponse, error) {
	payload := map[string]any{
		"auth_key":       authKey,
		"hostname":       hostname,
		"os":             osName,
		"client_version": clientVersion,
		"public_key":     publicKey,
	}
	var resp RegisterResponse
	if err := c.doRequest(http.MethodPost, "/api/v1/device/register-key", payload, &resp); err != nil {
		return nil, fmt.Errorf("register with auth key: %w", err)
	}
	return &resp, nil
}

// Poll retrieves the current network state for this device.
func (c *Client) Poll(nodeID string) (*PollResponse, error) {
	var resp PollResponse
	path := fmt.Sprintf("/api/v1/device/%s/poll", nodeID)
	if err := c.doRequest(http.MethodGet, path, nil, &resp); err != nil {
		return nil, fmt.Errorf("poll: %w", err)
	}
	return &resp, nil
}

// UpdateEndpoints reports this device's current endpoints to the coordination server.
func (c *Client) UpdateEndpoints(nodeID string, endpoints []string) error {
	payload := map[string]any{
		"endpoints": endpoints,
	}
	path := fmt.Sprintf("/api/v1/device/%s/endpoints", nodeID)
	if err := c.doRequest(http.MethodPut, path, payload, nil); err != nil {
		return fmt.Errorf("update endpoints: %w", err)
	}
	return nil
}

// RotateKey submits a new public key for key rotation.
func (c *Client) RotateKey(nodeID, newPublicKey string) (string, error) {
	payload := map[string]any{
		"public_key": newPublicKey,
	}
	var resp struct {
		KeyExpiresAt string `json:"key_expires_at"`
	}
	path := fmt.Sprintf("/api/v1/device/%s/rotate-key", nodeID)
	if err := c.doRequest(http.MethodPost, path, payload, &resp); err != nil {
		return "", fmt.Errorf("rotate key: %w", err)
	}
	return resp.KeyExpiresAt, nil
}

// Disconnect notifies the coordination server that this device is going offline.
func (c *Client) Disconnect(nodeID string) error {
	path := fmt.Sprintf("/api/v1/device/%s/disconnect", nodeID)
	if err := c.doRequest(http.MethodPost, path, nil, nil); err != nil {
		return fmt.Errorf("disconnect: %w", err)
	}
	return nil
}

// GetDerpMap retrieves the DERP relay map.
func (c *Client) GetDerpMap() (json.RawMessage, error) {
	var resp json.RawMessage
	if err := c.doRequest(http.MethodGet, "/api/v1/derp-map", nil, &resp); err != nil {
		return nil, fmt.Errorf("get derp map: %w", err)
	}
	return resp, nil
}
