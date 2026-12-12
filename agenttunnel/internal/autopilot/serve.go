package autopilot

// Serve runs the decision model as a child of the daemon: llama.cpp's
// llama-server with d1 on the loopback port of the decision endpoint. The
// daemon starts it when the user turns serving on, and stops only the process
// it spawned. It never finds a process by name.

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"os/exec"
	"strings"
	"sync"
	"time"

	"github.com/agenttunnel/agenttunnel-go/internal/contracts"
)

// ServeModel is the llama.cpp model spec: the d1 2B decision model at Q4_K_M,
// the quant LiquidAI documents as the default. llama-server downloads it into
// its own cache on first start.
const ServeModel = "LiquidAI/d1-2B-GGUF:Q4_K_M"

// State says where the served decision model is.
type State string

const (
	Stopped  State = "stopped"
	Starting State = "starting"
	Running  State = "running"
	Failed   State = "failed"
)

// Status is what the settings show about serving.
type Status struct {
	State State  `json:"state"`
	Error string `json:"error,omitempty"`
}

// Server owns at most one llama-server child.
type Server struct {
	base   context.Context
	notify func()
	// binary and prefix are the command and the arguments before the
	// llama-server ones. Only tests change them.
	binary string
	prefix []string

	mu     sync.Mutex
	status Status
	cmd    *exec.Cmd
	done   chan struct{} // closed when cmd's Wait returns
	port   string
}

// NewServer returns a stopped server. base bounds the child's lifetime, and
// notify runs after every state change, never while the server's lock is held.
func NewServer(base context.Context, notify func()) *Server {
	return &Server{base: base, notify: notify, binary: "llama-server", status: Status{State: Stopped}}
}

// Status reports the current state.
func (s *Server) Status() Status {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.status
}

// Apply makes the child match cfg: running on cfg's endpoint port when Serve is
// set, stopped otherwise.
func (s *Server) Apply(cfg contracts.AutopilotConfig) {
	if !cfg.Serve {
		s.Stop()
		return
	}
	port, err := servePort(cfg.Endpoint)
	if err != nil {
		s.fail(err.Error())
		return
	}
	s.mu.Lock()
	if s.cmd != nil && s.port == port {
		s.mu.Unlock()
		return
	}
	s.mu.Unlock()
	s.Stop()
	s.start(port)
}

// Stop kills the child this server started, if any, and waits for it to exit.
func (s *Server) Stop() {
	s.mu.Lock()
	cmd, done := s.cmd, s.done
	s.cmd, s.done = nil, nil
	changed := s.status.State != Stopped || s.status.Error != ""
	s.status = Status{State: Stopped}
	s.mu.Unlock()
	if cmd != nil {
		_ = cmd.Process.Kill()
		<-done
	}
	if changed {
		s.changed()
	}
}

func (s *Server) start(port string) {
	path, err := exec.LookPath(s.binary)
	if err != nil {
		s.fail("llama-server is not on PATH: install llama.cpp (build b11960 or newer) to serve the decision model")
		return
	}
	args := append(append([]string{}, s.prefix...), "-hf", ServeModel,
		"--host", "127.0.0.1", "--port", port, "-b", "8192", "-ub", "8192")
	out := &tail{}
	cmd := exec.CommandContext(s.base, path, args...)
	cmd.Stdout, cmd.Stderr = out, out
	if err := cmd.Start(); err != nil {
		s.fail(fmt.Sprintf("start llama-server: %v", err))
		return
	}
	done := make(chan struct{})
	s.mu.Lock()
	s.cmd, s.done, s.port = cmd, done, port
	s.status = Status{State: Starting}
	s.mu.Unlock()
	s.changed()
	go func() {
		err := cmd.Wait()
		close(done)
		s.exited(cmd, err, out.String())
	}()
	go s.waitHealthy(cmd, port, done)
}

// waitHealthy marks the child running once its /health answers. A model that
// is still downloading stays "starting" until it answers or the child exits.
func (s *Server) waitHealthy(cmd *exec.Cmd, port string, done <-chan struct{}) {
	client := &http.Client{Timeout: time.Second}
	for {
		resp, err := client.Get("http://127.0.0.1:" + port + "/health")
		if err == nil {
			resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				s.mu.Lock()
				ours := s.cmd == cmd
				if ours {
					s.status = Status{State: Running}
				}
				s.mu.Unlock()
				if ours {
					s.changed()
				}
				return
			}
		}
		select {
		case <-done:
			return
		case <-time.After(250 * time.Millisecond):
		}
	}
}

// exited records a child that died on its own. A child Stop killed is no
// longer s.cmd, so it is ignored.
func (s *Server) exited(cmd *exec.Cmd, err error, output string) {
	s.mu.Lock()
	if s.cmd != cmd {
		s.mu.Unlock()
		return
	}
	s.cmd, s.done = nil, nil
	msg := fmt.Sprintf("llama-server exited: %v", err)
	if last := lastLine(output); last != "" {
		msg += ": " + last
	}
	s.status = Status{State: Failed, Error: clip(msg, 300)}
	s.mu.Unlock()
	s.changed()
}

func (s *Server) fail(msg string) {
	s.mu.Lock()
	s.status = Status{State: Failed, Error: msg}
	s.mu.Unlock()
	s.changed()
}

func (s *Server) changed() {
	if s.notify != nil {
		s.notify()
	}
}

// servePort returns the loopback port the endpoint names. Serving binds
// 127.0.0.1, so an endpoint elsewhere cannot be served.
func servePort(endpoint string) (string, error) {
	u, err := url.Parse(endpoint)
	if err != nil {
		return "", fmt.Errorf("decision endpoint %q: %v", endpoint, err)
	}
	if h := u.Hostname(); h != "127.0.0.1" && h != "localhost" {
		return "", fmt.Errorf("serving the decision model needs a loopback endpoint, not %q", endpoint)
	}
	if u.Port() == "" {
		return "", fmt.Errorf("decision endpoint %q needs a port to serve on", endpoint)
	}
	return u.Port(), nil
}

// tail keeps the last tailMax bytes of a child's output for its error message.
const tailMax = 1 << 10

type tail struct{ buf []byte }

func (t *tail) Write(p []byte) (int, error) {
	t.buf = append(t.buf, p...)
	if len(t.buf) > tailMax {
		t.buf = t.buf[len(t.buf)-tailMax:]
	}
	return len(p), nil
}

func (t *tail) String() string { return string(t.buf) }

func lastLine(s string) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	return strings.TrimSpace(lines[len(lines)-1])
}
