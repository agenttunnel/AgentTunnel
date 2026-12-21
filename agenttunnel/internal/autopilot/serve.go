package autopilot

// Serve runs the decision model under the daemon: llama.cpp's llama-server with
// a d1 model on the loopback port of the decision endpoint, either from PATH or
// as llama.cpp's server image under Docker or Podman. The daemon starts it when
// the user turns serving on, and stops only what it started: its own child
// process, and under a container runtime the one container it names after the
// port. It never finds a process by name.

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

// ServeModel is the default llama.cpp model spec: the d1 2B decision model at
// Q4_K_M. llama-server downloads it into its own cache on first start.
const ServeModel = contracts.DefaultAutopilotServeModel

// ServeImage is llama.cpp's server image, run under Docker or Podman. Its
// model cache is the named volume serveVolume, so a redeploy does not download
// again.
const (
	ServeImage  = "ghcr.io/ggml-org/llama.cpp:server"
	serveVolume = "llama-cache"
)

// containerName is the container the daemon runs the model in for a port. The
// daemon owns that name: it removes a leftover one before starting, so a daemon
// that crashed does not leave the port taken.
func containerName(port string) string { return "agenttunnel-autopilot-" + port }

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
	State   State  `json:"state"`
	Runtime string `json:"runtime,omitempty"`
	Error   string `json:"error,omitempty"`
}

// run is one start of the model: its process, and the container when it runs
// under Docker or Podman.
type run struct {
	cancel context.CancelFunc
	// done is closed once the process has exited, or never started, and its
	// container is gone.
	done      chan struct{}
	container string
}

// Server owns at most one served model.
type Server struct {
	base   context.Context
	notify func()
	// binary, docker and podman are the commands for each runtime, and prefix
	// the arguments before their own. Only tests change them.
	binary string
	docker string
	podman string
	prefix []string

	mu      sync.Mutex
	status  Status
	cur     *run
	port    string
	runtime string
	model   string
	logs    logBuffer
}

// NewServer returns a stopped server. base bounds the model's lifetime, and
// notify runs after every state change, never while the server's lock is held.
func NewServer(base context.Context, notify func()) *Server {
	return &Server{
		base: base, notify: notify,
		binary: "llama-server", docker: "docker", podman: "podman",
		status: Status{State: Stopped},
	}
}

// Status reports the current state.
func (s *Server) Status() Status {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.status
}

// Logs returns what the model's process printed, oldest first, and a sequence
// number that grows with every write. When nothing was written since the
// sequence a caller already has, changed is false and text is empty.
func (s *Server) Logs(since uint64) (seq uint64, text string, changed bool) {
	return s.logs.since(since)
}

// Apply makes the model match cfg: running on cfg's endpoint port in cfg's
// runtime with cfg's model when Serve is set, stopped otherwise.
func (s *Server) Apply(cfg contracts.AutopilotConfig) {
	if !cfg.Serve {
		s.Stop()
		return
	}
	runtime := contracts.AutopilotRuntimeLocal
	switch cfg.Runtime {
	case contracts.AutopilotRuntimeDocker, contracts.AutopilotRuntimePodman:
		runtime = cfg.Runtime
	}
	model := cfg.ServeModel
	if model == "" {
		model = ServeModel
	}
	port, err := servePort(cfg.Endpoint)
	if err != nil {
		s.Stop()
		s.fail(runtime, err.Error())
		return
	}
	s.mu.Lock()
	if s.cur != nil && s.port == port && s.runtime == runtime && s.model == model {
		s.mu.Unlock()
		return
	}
	s.mu.Unlock()
	s.Stop()
	s.start(port, runtime, model)
}

// Stop ends the model this server started, if any, and waits for it to exit,
// its container included.
func (s *Server) Stop() {
	s.mu.Lock()
	r := s.cur
	s.cur = nil
	changed := s.status.State != Stopped || s.status.Error != ""
	s.status = Status{State: Stopped}
	s.mu.Unlock()
	if r != nil {
		r.cancel()
		<-r.done
		s.logs.line("stopped")
	}
	if changed {
		s.changed()
	}
}

func (s *Server) start(port, runtime, model string) {
	bin, args := s.binary, []string{"-hf", model, "--host", "127.0.0.1", "--port", port, "-b", "8192", "-ub", "8192"}
	container := ""
	if runtime == contracts.AutopilotRuntimeDocker || runtime == contracts.AutopilotRuntimePodman {
		container = containerName(port)
		bin = s.containerBinary(runtime)
		args = []string{"run", "--rm", "--name", container,
			"-p", "127.0.0.1:" + port + ":8080", "-v", serveVolume + ":/root/.cache/huggingface",
			ServeImage, "-hf", model, "--host", "0.0.0.0", "--port", "8080", "-b", "8192", "-ub", "8192"}
	}
	path, err := exec.LookPath(bin)
	if err != nil {
		switch runtime {
		case contracts.AutopilotRuntimeDocker:
			s.fail(runtime, "docker is not on PATH: install Docker Desktop (or Docker Engine) and start it to deploy the decision model")
		case contracts.AutopilotRuntimePodman:
			s.fail(runtime, "podman is not on PATH: install Podman (on macOS, `brew install podman` and start a machine) to deploy the decision model")
		default:
			s.fail(runtime, "llama-server is not on PATH: install llama.cpp (build b13377 or newer) to serve the decision model")
		}
		return
	}

	ctx, cancel := context.WithCancel(s.base)
	r := &run{cancel: cancel, done: make(chan struct{}), container: container}
	s.logs.reset()
	s.mu.Lock()
	s.cur, s.port, s.runtime, s.model = r, port, runtime, model
	s.status = Status{State: Starting, Runtime: runtime}
	s.mu.Unlock()
	s.changed()

	// A container engine can take seconds to answer, so nothing waits on it here.
	go func() {
		defer close(r.done)
		if container != "" {
			// A container outlives a killed client, and a crashed daemon may
			// have left one on this port.
			s.removeContainer(runtime, container)
			defer s.removeContainer(runtime, container)
		}
		full := append(append([]string{}, s.prefix...), args...)
		s.logs.line("$ " + bin + " " + strings.Join(args, " "))
		cmd := exec.CommandContext(ctx, path, full...)
		cmd.Stdout, cmd.Stderr = &s.logs, &s.logs
		if err := cmd.Start(); err != nil {
			s.exited(r, runtime, fmt.Errorf("start %s: %w", bin, err))
			return
		}
		exited := make(chan struct{})
		go s.waitHealthy(r, port, exited)
		err := cmd.Wait()
		close(exited)
		s.exited(r, runtime, err)
	}()
}

func (s *Server) containerBinary(runtime string) string {
	if runtime == contracts.AutopilotRuntimePodman {
		return s.podman
	}
	return s.docker
}

// removeContainer force-removes the daemon's own container. A missing one is
// not an error.
func (s *Server) removeContainer(runtime, name string) {
	path, err := exec.LookPath(s.containerBinary(runtime))
	if err != nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	args := append(append([]string{}, s.prefix...), "rm", "-f", name)
	_ = exec.CommandContext(ctx, path, args...).Run()
}

// waitHealthy marks the model running once its /health answers. A model that
// is still downloading stays "starting" until it answers or the process exits.
func (s *Server) waitHealthy(r *run, port string, exited <-chan struct{}) {
	client := &http.Client{Timeout: time.Second}
	for {
		resp, err := client.Get("http://127.0.0.1:" + port + "/health")
		if err == nil {
			resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				s.mu.Lock()
				ours := s.cur == r
				if ours {
					s.status = Status{State: Running, Runtime: s.runtime}
				}
				s.mu.Unlock()
				if ours {
					s.changed()
					s.logs.line("ready on 127.0.0.1:" + port)
				}
				return
			}
		}
		select {
		case <-exited:
			return
		case <-time.After(250 * time.Millisecond):
		}
	}
}

// exited records a model that died on its own. One Stop ended is no longer
// s.cur, so it is ignored.
func (s *Server) exited(r *run, runtime string, err error) {
	s.mu.Lock()
	if s.cur != r {
		s.mu.Unlock()
		return
	}
	s.cur = nil
	name := "llama-server"
	if runtime == contracts.AutopilotRuntimeDocker || runtime == contracts.AutopilotRuntimePodman {
		name = runtime
	}
	msg := fmt.Sprintf("%s exited: %v", name, err)
	if last := lastLine(s.logs.text()); last != "" {
		msg += ": " + last
	}
	s.status = Status{State: Failed, Runtime: runtime, Error: clip(msg, 300)}
	s.mu.Unlock()
	s.changed()
}

func (s *Server) fail(runtime, msg string) {
	s.mu.Lock()
	s.status = Status{State: Failed, Runtime: runtime, Error: msg}
	s.mu.Unlock()
	s.logs.line(msg)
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

// logMax bounds the kept output: enough for a download and a load, small
// enough to send to a client whole.
const logMax = 32 << 10

// logBuffer keeps the end of the model's output. The process writes it from
// its own goroutines, so it has its own lock.
type logBuffer struct {
	mu  sync.Mutex
	buf []byte
	seq uint64
}

func (l *logBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.buf = append(l.buf, p...)
	if len(l.buf) > logMax {
		l.buf = l.buf[len(l.buf)-logMax:]
		// Drop the line the cut went through.
		if i := strings.IndexByte(string(l.buf), '\n'); i >= 0 {
			l.buf = l.buf[i+1:]
		}
	}
	l.seq++
	return len(p), nil
}

// line adds a line of the daemon's own, such as the command it ran.
func (l *logBuffer) line(s string) { _, _ = l.Write([]byte("[agenttunnel] " + s + "\n")) }

func (l *logBuffer) reset() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.buf = nil
	l.seq++
}

func (l *logBuffer) since(seq uint64) (uint64, string, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if seq == l.seq {
		return l.seq, "", false
	}
	return l.seq, readable(string(l.buf)), true
}

func (l *logBuffer) text() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return readable(string(l.buf))
}

// readable keeps what a terminal would show: a progress bar redraws its line
// with \r, so only the last draw of each line is kept.
func readable(s string) string {
	lines := strings.Split(s, "\n")
	for i, ln := range lines {
		ln = strings.TrimRight(ln, "\r")
		if j := strings.LastIndexByte(ln, '\r'); j >= 0 {
			ln = ln[j+1:]
		}
		lines[i] = ln
	}
	return strings.Join(lines, "\n")
}

func lastLine(s string) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		if l := strings.TrimSpace(lines[i]); l != "" && !strings.HasPrefix(l, "[agenttunnel]") {
			return l
		}
	}
	return ""
}
