// Package pelican is a client for the Pelican panel's client API
// (/api/client), pinned to one server. It covers what vsm needs: power,
// console, backups, startup variables, the Docker image and reinstalls.
package pelican

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// Client talks to one server on a Pelican panel with a client API key.
// The key may reach other servers too (an admin's key does); every request
// goes to Server only.
type Client struct {
	BaseURL string // the panel, e.g. https://panel.example.com
	Key     string // client API key (pacc_...)
	Server  string // the server's identifier (short id) or UUID
	HTTP    *http.Client

	// How often the Wait* methods poll.
	PollInterval time.Duration
}

func New(baseURL, key, server string) *Client {
	return &Client{
		BaseURL:      strings.TrimRight(baseURL, "/"),
		Key:          key,
		Server:       server,
		HTTP:         &http.Client{Timeout: 30 * time.Second},
		PollInterval: 2 * time.Second,
	}
}

// APIError is an error response from the panel.
type APIError struct {
	Status int
	Detail string
}

func (e *APIError) Error() string {
	return fmt.Sprintf("pelican: %s (HTTP %d)", e.Detail, e.Status)
}

// do sends a request to /api/client/servers/<server><path>. A non-nil body
// is sent as JSON; a non-nil out receives the JSON response.
func (c *Client) do(ctx context.Context, method, path string, body, out any) error {
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		rd = bytes.NewReader(b)
	}
	u := c.BaseURL + "/api/client/servers/" + url.PathEscape(c.Server) + path
	req, err := http.NewRequestWithContext(ctx, method, u, rd)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.Key)
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}
	if resp.StatusCode >= 300 {
		return apiError(resp.StatusCode, data)
	}
	if out == nil || len(data) == 0 {
		return nil
	}
	if err := json.Unmarshal(data, out); err != nil {
		return fmt.Errorf("pelican: decoding %s %s: %w", method, path, err)
	}
	return nil
}

func apiError(status int, data []byte) error {
	var e struct {
		Errors []struct {
			Detail string `json:"detail"`
		} `json:"errors"`
		Message string `json:"message"`
	}
	detail := http.StatusText(status)
	if json.Unmarshal(data, &e) == nil {
		switch {
		case len(e.Errors) > 0 && e.Errors[0].Detail != "":
			detail = e.Errors[0].Detail
		case e.Message != "":
			detail = e.Message
		}
	}
	return &APIError{Status: status, Detail: detail}
}

// item is the panel's envelope for a single object.
type item[T any] struct {
	Attributes T `json:"attributes"`
}

// list is the panel's envelope for a collection.
type list[T any] struct {
	Data []item[T] `json:"data"`
}

func (l list[T]) items() []T {
	out := make([]T, len(l.Data))
	for i, d := range l.Data {
		out[i] = d.Attributes
	}
	return out
}

// ---- server ----------------------------------------------------------------

// Server states reported in ServerInfo.Status; empty means installed and
// idle.
const (
	StatusInstalling      = "installing"
	StatusInstallFailed   = "install_failed"
	StatusReinstallFailed = "reinstall_failed"
	StatusSuspended       = "suspended"
	StatusRestoringBackup = "restoring_backup"
)

type ServerInfo struct {
	Identifier  string `json:"identifier"`
	UUID        string `json:"uuid"`
	Name        string `json:"name"`
	DockerImage string `json:"docker_image"`
	Status      string `json:"status"` // one of the Status* constants, or empty
	Limits      struct {
		Backups int `json:"backups"`
	} `json:"feature_limits"`
}

func (c *Client) Info(ctx context.Context) (ServerInfo, error) {
	var r item[ServerInfo]
	err := c.do(ctx, http.MethodGet, "", nil, &r)
	return r.Attributes, err
}

// Resources is the server's state and usage, as the panel last saw it
// (cached for up to 20 seconds).
type Resources struct {
	// "offline", "starting", "running" or "stopping".
	State string `json:"current_state"`
	Usage struct {
		MemoryBytes int64   `json:"memory_bytes"`
		CPUAbsolute float64 `json:"cpu_absolute"` // percent of one core
		DiskBytes   int64   `json:"disk_bytes"`
		NetRxBytes  int64   `json:"network_rx_bytes"`
		NetTxBytes  int64   `json:"network_tx_bytes"`
		UptimeMs    int64   `json:"uptime"`
	} `json:"resources"`
}

func (c *Client) Resources(ctx context.Context) (Resources, error) {
	var r item[Resources]
	err := c.do(ctx, http.MethodGet, "/resources", nil, &r)
	return r.Attributes, err
}

// Power signals.
const (
	Start   = "start"
	Stop    = "stop"
	Restart = "restart"
	Kill    = "kill"
)

// Power sends a power signal. It returns once the node has it, not once the
// server has started or stopped.
func (c *Client) Power(ctx context.Context, signal string) error {
	return c.do(ctx, http.MethodPost, "/power", map[string]string{"signal": signal}, nil)
}

// Command runs a console command. The server must be running.
func (c *Client) Command(ctx context.Context, command string) error {
	return c.do(ctx, http.MethodPost, "/command", map[string]string{"command": command}, nil)
}

// ---- backups ---------------------------------------------------------------

type Backup struct {
	UUID        string     `json:"uuid"`
	Name        string     `json:"name"`
	Successful  bool       `json:"is_successful"`
	Locked      bool       `json:"is_locked"`
	Bytes       int64      `json:"bytes"`
	CreatedAt   time.Time  `json:"created_at"`
	CompletedAt *time.Time `json:"completed_at"` // nil while in progress
}

// Backups lists the server's backups (the panel's first page, up to 50).
func (c *Client) Backups(ctx context.Context) ([]Backup, error) {
	var r list[Backup]
	err := c.do(ctx, http.MethodGet, "/backups?per_page=50", nil, &r)
	return r.items(), err
}

func (c *Client) Backup(ctx context.Context, uuid string) (Backup, error) {
	var r item[Backup]
	err := c.do(ctx, http.MethodGet, "/backups/"+url.PathEscape(uuid), nil, &r)
	return r.Attributes, err
}

// CreateBackup starts a backup and returns it while it is still in
// progress; WaitBackup waits for it. It fails when the server is at its
// backup limit.
func (c *Client) CreateBackup(ctx context.Context, name string) (Backup, error) {
	var r item[Backup]
	err := c.do(ctx, http.MethodPost, "/backups", map[string]any{"name": name}, &r)
	return r.Attributes, err
}

// WaitBackup polls until the backup completes, and fails if it failed.
func (c *Client) WaitBackup(ctx context.Context, uuid string) (Backup, error) {
	for {
		b, err := c.Backup(ctx, uuid)
		if err != nil {
			return b, err
		}
		if b.CompletedAt != nil {
			if !b.Successful {
				return b, fmt.Errorf("pelican: backup %q failed", b.Name)
			}
			return b, nil
		}
		if err := sleep(ctx, c.PollInterval); err != nil {
			return b, err
		}
	}
}

// RestoreBackup replaces the server's files with the backup's. With
// truncate, every file is deleted first, so nothing the backup lacks
// survives. The server should be stopped. WaitIdle waits for it to finish.
func (c *Client) RestoreBackup(ctx context.Context, uuid string, truncate bool) error {
	return c.do(ctx, http.MethodPost, "/backups/"+url.PathEscape(uuid)+"/restore", map[string]bool{"truncate": truncate}, nil)
}

// ---- startup ---------------------------------------------------------------

type Variable struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Env         string `json:"env_variable"`
	Default     string `json:"default_value"`
	Value       string `json:"server_value"`
	Editable    bool   `json:"is_editable"`
	Rules       string `json:"rules"`
}

type Startup struct {
	Variables []Variable
	// The egg's Docker images, by display name.
	Images map[string]string
}

// Var returns the variable with the env name, or nil.
func (s Startup) Var(env string) *Variable {
	for i := range s.Variables {
		if s.Variables[i].Env == env {
			return &s.Variables[i]
		}
	}
	return nil
}

func (c *Client) Startup(ctx context.Context) (Startup, error) {
	var r struct {
		list[Variable]
		Meta struct {
			Images map[string]string `json:"docker_images"`
		} `json:"meta"`
	}
	err := c.do(ctx, http.MethodGet, "/startup", nil, &r)
	return Startup{Variables: r.items(), Images: r.Meta.Images}, err
}

// SetVariable changes a startup variable. It takes effect at the next start
// (or, for install-time variables, the next reinstall).
func (c *Client) SetVariable(ctx context.Context, env, value string) error {
	return c.do(ctx, http.MethodPut, "/startup/variable", map[string]string{"key": env, "value": value}, nil)
}

// SetDockerImage switches to another of the egg's images (see
// Startup.Images).
func (c *Client) SetDockerImage(ctx context.Context, image string) error {
	return c.do(ctx, http.MethodPut, "/settings/docker-image", map[string]string{"docker_image": image}, nil)
}

// Reinstall reruns the egg's install script. WaitIdle waits for it.
func (c *Client) Reinstall(ctx context.Context) error {
	return c.do(ctx, http.MethodPost, "/settings/reinstall", nil, nil)
}

// WaitIdle polls until the server is neither installing nor restoring a
// backup, and fails if an install failed.
func (c *Client) WaitIdle(ctx context.Context) error {
	for {
		s, err := c.Info(ctx)
		if err != nil {
			return err
		}
		switch s.Status {
		case "":
			return nil
		case StatusInstallFailed, StatusReinstallFailed:
			return errors.New("pelican: the install script failed (see the server's install log in the panel)")
		case StatusSuspended:
			return errors.New("pelican: the server is suspended")
		}
		if err := sleep(ctx, c.PollInterval); err != nil {
			return err
		}
	}
}

func sleep(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}
