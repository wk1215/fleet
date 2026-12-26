// Package proto defines the wire protocol shared by the fleet agent and client.
// The protocol is deliberately tiny: JSON over TLS 1.3 on a single port.
package proto

import "time"

const (
	APIVersion = 1

	PathPing = "/v1/ping"
	PathInfo = "/v1/info"
	PathList = "/v1/list"
	PathGet  = "/v1/get"
	PathPut  = "/v1/put"

	// HeaderAuth carries the shared secret.
	HeaderAuth = "Authorization"
	// HeaderFileName tells the agent which name to use when uploading to a directory.
	HeaderFileName = "X-Fleet-Filename"
	// HeaderAgent carries the agent build version on every response.
	HeaderAgent = "X-Fleet-Agent"
)

// Ping is the cheapest possible liveness check.
type Ping struct {
	OK         bool   `json:"ok"`
	APIVersion int    `json:"api_version"`
	Version    string `json:"version"`
	Hostname   string `json:"hostname"`
}

// Info is the host snapshot shown by the client.
type Info struct {
	Name         string    `json:"name"`
	Hostname     string    `json:"hostname"`
	OS           string    `json:"os"`
	Arch         string    `json:"arch"`
	Platform     string    `json:"platform,omitempty"`
	Kernel       string    `json:"kernel,omitempty"`
	UptimeSec    int64     `json:"uptime_sec"`
	BootTime     time.Time `json:"boot_time,omitempty"`
	CPUCores     int       `json:"cpu_cores"`
	Load1        float64   `json:"load1"`
	Load5        float64   `json:"load5"`
	Load15       float64   `json:"load15"`
	MemTotal     uint64    `json:"mem_total"`
	MemUsed      uint64    `json:"mem_used"`
	SwapTotal    uint64    `json:"swap_total"`
	SwapUsed     uint64    `json:"swap_used"`
	DiskTotal    uint64    `json:"disk_total"`
	DiskFree     uint64    `json:"disk_free"`
	GPUs         []GPU     `json:"gpus,omitempty"`
	IPs          []string  `json:"ips,omitempty"`
	AgentVersion string    `json:"agent_version"`
	Capabilities []string  `json:"capabilities,omitempty"`
	AgentStarted time.Time `json:"agent_started"`
	SSHPort      int       `json:"ssh_port"`
	Tags         []string  `json:"tags,omitempty"`
	ServerTime   time.Time `json:"server_time"`
}

// FileEntry describes one directory entry.
type FileEntry struct {
	Name    string    `json:"name"`
	Size    int64     `json:"size"`
	Mode    string    `json:"mode"`
	ModTime time.Time `json:"mod_time"`
	IsDir   bool      `json:"is_dir"`
}

// ListResult is returned by /v1/list.
type ListResult struct {
	Path    string      `json:"path"`
	Entries []FileEntry `json:"entries"`
}

// PutResult is returned by /v1/put.
type PutResult struct {
	Path string `json:"path"`
	Size int64  `json:"size"`
}

// Error is the JSON error body.
type Error struct {
	Error string `json:"error"`
}
