package pelican

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

// Console events sent by the node (Wings). Args[0] holds the payload.
const (
	EventConsoleOutput = "console output" // one line of server output
	EventStatus        = "status"         // offline, starting, running, stopping
	EventInstallOutput = "install output" // one line of install script output
	EventInstallDone   = "install completed"
	EventBackupDone    = "backup completed"
	EventRestoreDone   = "backup restore completed"
	EventDaemonMessage = "daemon message"
	EventDaemonError   = "daemon error"
)

// Event is a message from the console websocket.
type Event struct {
	Event string   `json:"event"`
	Args  []string `json:"args,omitempty"`
}

// Arg returns the first argument, or "".
func (e Event) Arg() string {
	if len(e.Args) == 0 {
		return ""
	}
	return e.Args[0]
}

// Console follows the server's console over the node's websocket. It
// renews its token before the 10-minute expiry and reconnects when the
// connection drops, until its context ends.
type Console struct {
	// Events delivers everything the node sends except the token
	// handshake. It is closed once the console stops.
	Events <-chan Event

	err error // why it stopped; read after Events is closed
}

// Err is why the console stopped: the context's error, or a failure to get
// a token from the panel. Call it after Events is closed.
func (c *Console) Err() error { return c.err }

type wsCredentials struct {
	Token  string `json:"token"`
	Socket string `json:"socket"`
}

func (c *Client) wsCredentials(ctx context.Context) (wsCredentials, error) {
	var r struct {
		Data wsCredentials `json:"data"`
	}
	err := c.do(ctx, http.MethodGet, "/websocket", nil, &r)
	return r.Data, err
}

// Console connects to the console. It returns once the node has accepted
// the token, so nothing sent after it returns (a power signal, say) is
// missed. Output from a reconnect gap can be.
func (c *Client) Console(ctx context.Context) (*Console, error) {
	ch := make(chan Event, 64)
	con := &Console{Events: ch}
	ready := make(chan error, 1)
	go func() {
		defer close(ch)
		con.err = c.follow(ctx, ch, ready)
	}()
	select {
	case err := <-ready:
		if err != nil {
			return nil, err
		}
		return con, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// follow keeps a connection open until ctx ends. The first connection's
// outcome goes to ready; later failures are retried with a backoff.
func (c *Client) follow(ctx context.Context, out chan<- Event, ready chan<- error) error {
	backoff := time.Second
	for {
		connected := false
		err := c.session(ctx, out, func() {
			connected = true
			backoff = time.Second
			if ready != nil {
				ready <- nil
				ready = nil
			}
		})
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if ready != nil {
			ready <- err
			return err
		}
		var apiErr *APIError
		if !connected && errors.As(err, &apiErr) {
			// The panel refused us a token: retrying won't help.
			return err
		}
		if err := sleep(ctx, backoff); err != nil {
			return err
		}
		backoff = min(backoff*2, 30*time.Second)
	}
}

// session runs one websocket connection until it fails or the token is
// rejected. onAuth runs each time the node accepts the token.
func (c *Client) session(ctx context.Context, out chan<- Event, onAuth func()) error {
	cred, err := c.wsCredentials(ctx)
	if err != nil {
		return err
	}
	// Wings only accepts connections whose Origin is the panel.
	conn, _, err := websocket.Dial(ctx, cred.Socket, &websocket.DialOptions{
		HTTPClient: c.HTTP,
		HTTPHeader: http.Header{"Origin": {c.BaseURL}},
	})
	if err != nil {
		return fmt.Errorf("pelican: console: %w", err)
	}
	defer conn.CloseNow()
	// Console output can come in large bursts.
	conn.SetReadLimit(1 << 20)

	auth := func(token string) error {
		return wsjson.Write(ctx, conn, Event{Event: "auth", Args: []string{token}})
	}
	if err := auth(cred.Token); err != nil {
		return err
	}
	for {
		var ev Event
		if err := wsjson.Read(ctx, conn, &ev); err != nil {
			return fmt.Errorf("pelican: console: %w", err)
		}
		switch ev.Event {
		case "auth success":
			onAuth()
		case "token expiring":
			cred, err := c.wsCredentials(ctx)
			if err != nil {
				return err
			}
			if err := auth(cred.Token); err != nil {
				return err
			}
		case "token expired", "jwt error":
			// Start over with a fresh token on a fresh connection.
			conn.Close(websocket.StatusNormalClosure, "")
			return fmt.Errorf("pelican: console: %s %s", ev.Event, ev.Arg())
		default:
			select {
			case out <- ev:
			case <-ctx.Done():
				return ctx.Err()
			}
		}
	}
}
