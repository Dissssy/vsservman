package pelican

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

// fakePanel serves the client API for server "abc" and a Wings-style
// console websocket.
type fakePanel struct {
	t   *testing.T
	srv *httptest.Server

	mu       sync.Mutex
	requests []string              // "METHOD path body"
	polls    int                   // backup polls before it completes
	tokens   int                   // websocket tokens handed out
	onWS     func(*websocket.Conn) // drives each console connection
}

func newFakePanel(t *testing.T) (*fakePanel, *Client) {
	f := &fakePanel{t: t}
	f.srv = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.srv.Close)
	c := New(f.srv.URL+"/", "pacc_key", "abc")
	c.PollInterval = time.Millisecond
	return f, c
}

func (f *fakePanel) serve(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/ws" {
		f.serveWS(w, r)
		return
	}
	if r.Header.Get("Authorization") != "Bearer pacc_key" {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	var body strings.Builder
	if r.Body != nil {
		buf := make([]byte, 1024)
		n, _ := r.Body.Read(buf)
		body.Write(buf[:n])
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.requests = append(f.requests, strings.TrimSpace(r.Method+" "+r.URL.RequestURI()+" "+body.String()))

	path, ok := strings.CutPrefix(r.URL.Path, "/api/client/servers/abc")
	if !ok {
		http.NotFound(w, r)
		return
	}
	switch r.Method + " " + path {
	case "GET ":
		fmt.Fprint(w, `{"object":"server","attributes":{"identifier":"abc","uuid":"abc-uuid","name":"VS","docker_image":"img8","status":null,"feature_limits":{"backups":3}}}`)
	case "GET /resources":
		fmt.Fprint(w, `{"object":"stats","attributes":{"current_state":"running","is_suspended":false,"resources":{"memory_bytes":1024,"cpu_absolute":12.5,"uptime":5000}}}`)
	case "POST /power", "POST /command", "PUT /startup/variable", "PUT /settings/docker-image":
		w.WriteHeader(http.StatusNoContent)
	case "GET /startup":
		fmt.Fprint(w, `{"object":"list","data":[
			{"object":"egg_variable","attributes":{"name":"Version","env_variable":"RELEASE_VERSION","default_value":"latest","server_value":"1.22.7","is_editable":true,"rules":"required|string"}},
			{"object":"egg_variable","attributes":{"name":"Branch","env_variable":"FILES_BRANCH","default_value":"stable","server_value":null,"is_editable":true,"rules":"required"}}],
			"meta":{"docker_images":{"Dotnet 8":"img8","Dotnet 10":"img10"}}}`)
	case "POST /backups":
		var in struct{ Name string }
		json.Unmarshal([]byte(body.String()), &in)
		if in.Name == "full" {
			w.WriteHeader(http.StatusBadRequest)
			fmt.Fprint(w, `{"errors":[{"code":"TooManyBackupsException","status":"400","detail":"Cannot create a new backup, this server has reached its limit of 3 backups."}]}`)
			return
		}
		fmt.Fprintf(w, `{"object":"backup","attributes":{"uuid":"b1","name":%q,"is_successful":false,"bytes":0,"created_at":"2026-12-18T20:00:00+00:00","completed_at":null}}`, in.Name)
	case "GET /backups/b1":
		if f.polls > 0 {
			f.polls--
			fmt.Fprint(w, `{"object":"backup","attributes":{"uuid":"b1","name":"pre","is_successful":false,"created_at":"2026-12-18T20:00:00+00:00","completed_at":null}}`)
			return
		}
		fmt.Fprint(w, `{"object":"backup","attributes":{"uuid":"b1","name":"pre","is_successful":true,"bytes":42,"created_at":"2026-12-18T20:00:00+00:00","completed_at":"2026-12-18T20:01:00+00:00"}}`)
	case "GET /websocket":
		f.tokens++
		fmt.Fprintf(w, `{"data":{"token":"tok%d","socket":%q}}`, f.tokens, "ws"+strings.TrimPrefix(f.srv.URL, "http")+"/ws")
	default:
		http.NotFound(w, r)
	}
}

func (f *fakePanel) serveWS(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Origin") != f.srv.URL {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
	if err != nil {
		return
	}
	defer conn.CloseNow()
	f.onWS(conn)
}

func (f *fakePanel) did(t *testing.T, want string) {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, r := range f.requests {
		if r == want {
			return
		}
	}
	t.Fatalf("no request %q in %q", want, f.requests)
}

func TestServerAndStartup(t *testing.T) {
	f, c := newFakePanel(t)
	ctx := context.Background()

	info, err := c.Info(ctx)
	if err != nil || info.UUID != "abc-uuid" || info.DockerImage != "img8" || info.Status != "" || info.Limits.Backups != 3 {
		t.Fatalf("Info: %+v %v", info, err)
	}
	if r, err := c.Resources(ctx); err != nil || r.State != "running" || r.Usage.MemoryBytes != 1024 || r.Usage.CPUAbsolute != 12.5 {
		t.Fatalf("Resources: %+v %v", r, err)
	}
	if err := c.Power(ctx, Restart); err != nil {
		t.Fatal(err)
	}
	f.did(t, `POST /api/client/servers/abc/power {"signal":"restart"}`)

	st, err := c.Startup(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if v := st.Var("RELEASE_VERSION"); v == nil || v.Value != "1.22.7" || v.Default != "latest" {
		t.Fatalf("RELEASE_VERSION: %+v", v)
	}
	if v := st.Var("FILES_BRANCH"); v == nil || v.Value != "" {
		t.Fatalf("FILES_BRANCH: %+v", v)
	}
	if st.Images["Dotnet 10"] != "img10" {
		t.Fatalf("images: %v", st.Images)
	}
	if err := c.SetVariable(ctx, "RELEASE_VERSION", "1.23.0"); err != nil {
		t.Fatal(err)
	}
	f.did(t, `PUT /api/client/servers/abc/startup/variable {"key":"RELEASE_VERSION","value":"1.23.0"}`)
	if err := c.WaitIdle(ctx); err != nil {
		t.Fatal(err)
	}
}

func TestBackups(t *testing.T) {
	f, c := newFakePanel(t)
	ctx := context.Background()
	f.polls = 3

	b, err := c.CreateBackup(ctx, "pre")
	if err != nil || b.UUID != "b1" || b.CompletedAt != nil {
		t.Fatalf("CreateBackup: %+v %v", b, err)
	}
	b, err = c.WaitBackup(ctx, b.UUID)
	if err != nil || !b.Successful || b.Bytes != 42 {
		t.Fatalf("WaitBackup: %+v %v", b, err)
	}

	_, err = c.CreateBackup(ctx, "full")
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.Status != 400 || !strings.Contains(apiErr.Detail, "limit of 3") {
		t.Fatalf("over the limit: %v", err)
	}
}

func TestConsole(t *testing.T) {
	f, c := newFakePanel(t)
	var conns int
	f.onWS = func(conn *websocket.Conn) {
		ctx := context.Background()
		conns++
		var ev Event
		if err := wsjson.Read(ctx, conn, &ev); err != nil || ev.Event != "auth" {
			return
		}
		if conns == 1 {
			// The first token is rejected, which forces a reconnect.
			wsjson.Write(ctx, conn, Event{Event: "jwt error", Args: []string{"bad"}})
			conn.Read(ctx)
			return
		}
		wsjson.Write(ctx, conn, Event{Event: "auth success"})
		wsjson.Write(ctx, conn, Event{Event: EventStatus, Args: []string{"starting"}})
		wsjson.Write(ctx, conn, Event{Event: "token expiring"})
		if err := wsjson.Read(ctx, conn, &ev); err != nil || ev.Event != "auth" || ev.Arg() != "tok3" {
			t.Errorf("re-auth: %+v %v", ev, err)
			return
		}
		wsjson.Write(ctx, conn, Event{Event: "auth success"})
		wsjson.Write(ctx, conn, Event{Event: EventConsoleOutput, Args: []string{"Dedicated Server now running on Port 42420"}})
		conn.Read(ctx) // until the client goes away
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	// The first connection fails before auth, so Console reports it.
	if _, err := c.Console(ctx); err == nil || !strings.Contains(err.Error(), "jwt error") {
		t.Fatalf("first connect: %v", err)
	}

	cctx, stop := context.WithCancel(ctx)
	defer stop()
	con, err := c.Console(cctx)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for ev := range con.Events {
		got = append(got, ev.Event+": "+ev.Arg())
		if ev.Event == EventConsoleOutput {
			stop()
		}
	}
	want := []string{"status: starting", "console output: Dedicated Server now running on Port 42420"}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("events:\n%s", strings.Join(got, "\n"))
	}
	if !errors.Is(con.Err(), context.Canceled) {
		t.Fatalf("Err: %v", con.Err())
	}
}
