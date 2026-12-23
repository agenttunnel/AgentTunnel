package autopilot

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/agenttunnel/agenttunnel-go/internal/contracts"
)

// TestServeHelperProcess is the fake llama-server and docker: the test binary
// re-executed with AT_SERVE_HELPER set. It appends its arguments to
// AT_SERVE_RECORD when that is set. As "docker rm" it exits; otherwise it
// answers /health on the host side of a -p mapping, or else on --port, until
// the daemon kills it. Without the variable it does nothing.
func TestServeHelperProcess(t *testing.T) {
	if os.Getenv("AT_SERVE_HELPER") != "1" {
		return
	}
	args := os.Args
	for i, a := range args {
		if a == "--" {
			args = args[i+1:]
			break
		}
	}
	if rec := os.Getenv("AT_SERVE_RECORD"); rec != "" {
		f, err := os.OpenFile(rec, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
		if err == nil {
			fmt.Fprintln(f, strings.Join(args, " "))
			f.Close()
		}
	}
	if len(args) > 0 && args[0] == "rm" {
		os.Exit(0)
	}
	port := ""
	for i, a := range args {
		if a == "--port" && i+1 < len(args) && port == "" {
			port = args[i+1]
		}
		if a == "-p" && i+1 < len(args) {
			port = strings.Split(args[i+1], ":")[1]
		}
	}
	fmt.Println("loading model")
	ln, err := net.Listen("tcp", "127.0.0.1:"+port)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/health", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	_ = http.Serve(ln, mux)
	os.Exit(0)
}

// newTestServer points a Server at this test binary, which plays llama-server.
// changes receives one value per state change.
func newTestServer(t *testing.T) (*Server, <-chan struct{}) {
	t.Helper()
	t.Setenv("AT_SERVE_HELPER", "1")
	changes := make(chan struct{}, 64)
	s := NewServer(context.Background(), func() { changes <- struct{}{} })
	s.binary, s.docker, s.podman = os.Args[0], os.Args[0], os.Args[0]
	// "--" ends the test binary's own flags, so llama-server flags pass through.
	s.prefix = []string{"-test.run=^TestServeHelperProcess$", "--"}
	return s, changes
}

// recordedCalls reads the helper's argument lines. The helper appends a line
// before it listens, so a call is there by the time its /health answers.
func recordedCalls(t *testing.T, path string) []string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	text := strings.TrimSpace(string(raw))
	if text == "" {
		return nil
	}
	return strings.Split(text, "\n")
}

func freePort(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	_, port, _ := net.SplitHostPort(ln.Addr().String())
	return port
}

// waitState blocks until the server reports want. Each state change wakes it.
func waitState(t *testing.T, s *Server, changes <-chan struct{}, want State) Status {
	t.Helper()
	for {
		st := s.Status()
		if st.State == want {
			return st
		}
		if st.State == Failed {
			t.Fatalf("server failed while waiting for %s: %s", want, st.Error)
		}
		<-changes
	}
}

func TestServeStartsAndStopsItsOwnChild(t *testing.T) {
	s, changes := newTestServer(t)
	port := freePort(t)
	cfg := contracts.AutopilotConfig{Serve: true, Endpoint: "http://127.0.0.1:" + port}

	s.Apply(cfg)
	waitState(t, s, changes, Running)

	s.Stop()
	if st := s.Status(); st.State != Stopped {
		t.Fatalf("after Stop: %+v, want stopped", st)
	}
	// The child is gone: nothing answers on its port.
	if conn, err := net.Dial("tcp", "127.0.0.1:"+port); err == nil {
		conn.Close()
		t.Fatal("port still answers after Stop")
	}
}

func TestServeApplyWithServeOffStops(t *testing.T) {
	s, changes := newTestServer(t)
	cfg := contracts.AutopilotConfig{Serve: true, Endpoint: "http://127.0.0.1:" + freePort(t)}
	s.Apply(cfg)
	waitState(t, s, changes, Running)

	cfg.Serve = false
	s.Apply(cfg)
	if st := s.Status(); st.State != Stopped {
		t.Fatalf("serve off: %+v, want stopped", st)
	}
}

func TestServeMissingBinaryFailsWithAHint(t *testing.T) {
	s, changes := newTestServer(t)
	s.binary = "agenttunnel-no-such-llama-server"
	s.Apply(contracts.AutopilotConfig{Serve: true, Endpoint: "http://127.0.0.1:" + freePort(t)})

	st := waitState(t, s, changes, Failed)
	if !strings.Contains(st.Error, "not on PATH") {
		t.Fatalf("error %q does not say the binary is missing", st.Error)
	}
	if !strings.Contains(st.Error, "b13377") {
		t.Fatalf("error %q does not name the minimum llama.cpp build", st.Error)
	}
}

func TestServeRefusesANonLoopbackEndpoint(t *testing.T) {
	s, _ := newTestServer(t)
	s.Apply(contracts.AutopilotConfig{Serve: true, Endpoint: "http://10.0.0.5:8080"})

	st := s.Status()
	if st.State != Failed || !strings.Contains(st.Error, "loopback") {
		t.Fatalf("remote endpoint: %+v, want failed with a loopback hint", st)
	}
}

func TestServeDockerRunsAndRemovesItsOwnContainer(t *testing.T) {
	s, changes := newTestServer(t)
	record := filepath.Join(t.TempDir(), "calls")
	t.Setenv("AT_SERVE_RECORD", record)
	port := freePort(t)
	name := containerName(port)

	s.Apply(contracts.AutopilotConfig{Serve: true, Runtime: contracts.AutopilotRuntimeDocker, Endpoint: "http://127.0.0.1:" + port})
	if st := waitState(t, s, changes, Running); st.Runtime != contracts.AutopilotRuntimeDocker {
		t.Fatalf("running status %+v, want the docker runtime", st)
	}
	s.Stop()

	raw, err := os.ReadFile(record)
	if err != nil {
		t.Fatal(err)
	}
	calls := strings.Split(strings.TrimSpace(string(raw)), "\n")
	rm := "rm -f " + name
	// A leftover is removed before the run, and the container after it.
	if len(calls) != 3 || calls[0] != rm || calls[2] != rm {
		t.Fatalf("docker calls:\n%s\nwant %q, the run, %q", raw, rm, rm)
	}
	for _, want := range []string{"run --rm --name " + name, "-p 127.0.0.1:" + port + ":8080", ServeImage, ServeModel} {
		if !strings.Contains(calls[1], want) {
			t.Fatalf("docker run %q lacks %q", calls[1], want)
		}
	}
	if conn, err := net.Dial("tcp", "127.0.0.1:"+port); err == nil {
		conn.Close()
		t.Fatal("port still answers after Stop")
	}
}

func TestServePodmanRunsAndRemovesItsOwnContainer(t *testing.T) {
	s, changes := newTestServer(t)
	// If the server tried Docker instead of Podman, it would fail to find it.
	s.docker = "agenttunnel-no-such-docker"
	record := filepath.Join(t.TempDir(), "calls")
	t.Setenv("AT_SERVE_RECORD", record)
	port := freePort(t)
	name := containerName(port)
	model := "LiquidAI/d1-Omni-2B-GGUF:Q8_0"

	s.Apply(contracts.AutopilotConfig{Serve: true, Runtime: contracts.AutopilotRuntimePodman, ServeModel: model, Endpoint: "http://127.0.0.1:" + port})
	if st := waitState(t, s, changes, Running); st.Runtime != contracts.AutopilotRuntimePodman {
		t.Fatalf("running status %+v, want the podman runtime", st)
	}
	s.Stop()

	calls := recordedCalls(t, record)
	rm := "rm -f " + name
	// A leftover is removed before the run, and the container after it.
	if len(calls) != 3 || calls[0] != rm || calls[2] != rm {
		t.Fatalf("podman calls:\n%v\nwant %q, the run, %q", calls, rm, rm)
	}
	for _, want := range []string{"run --rm --name " + name, "-p 127.0.0.1:" + port + ":8080", ServeImage, model} {
		if !strings.Contains(calls[1], want) {
			t.Fatalf("podman run %q lacks %q", calls[1], want)
		}
	}
	if conn, err := net.Dial("tcp", "127.0.0.1:"+port); err == nil {
		conn.Close()
		t.Fatal("port still answers after Stop")
	}
}

func TestServeSwitchingRuntimeRestarts(t *testing.T) {
	s, changes := newTestServer(t)
	cfg := contracts.AutopilotConfig{Serve: true, Endpoint: "http://127.0.0.1:" + freePort(t)}
	s.Apply(cfg)
	if st := waitState(t, s, changes, Running); st.Runtime != contracts.AutopilotRuntimeLocal {
		t.Fatalf("status %+v, want the local runtime", st)
	}
	for _, runtime := range []string{contracts.AutopilotRuntimeDocker, contracts.AutopilotRuntimePodman} {
		cfg.Runtime = runtime
		s.Apply(cfg)
		if st := waitState(t, s, changes, Running); st.Runtime != runtime {
			t.Fatalf("status %+v, want the %s runtime", st, runtime)
		}
	}
	s.Stop()
}

func TestServeModelSelectionRestartsWithNewModel(t *testing.T) {
	s, changes := newTestServer(t)
	record := filepath.Join(t.TempDir(), "calls")
	t.Setenv("AT_SERVE_RECORD", record)
	cfg := contracts.AutopilotConfig{Serve: true, Endpoint: "http://127.0.0.1:" + freePort(t)}

	s.Apply(cfg)
	waitState(t, s, changes, Running)
	calls := recordedCalls(t, record)
	if len(calls) != 1 || !strings.Contains(calls[0], "-hf "+ServeModel) {
		t.Fatalf("first start calls = %q, want the default model %s", calls, ServeModel)
	}

	// Applying the same setup leaves the running model alone.
	s.Apply(cfg)
	if calls = recordedCalls(t, record); len(calls) != 1 {
		t.Fatalf("same config restarted the model: %q", calls)
	}

	cfg.ServeModel = "LiquidAI/d1-2B-GGUF:Q8_0"
	s.Apply(cfg)
	waitState(t, s, changes, Running)
	if calls = recordedCalls(t, record); len(calls) != 2 || !strings.Contains(calls[1], "-hf "+cfg.ServeModel) {
		t.Fatalf("model switch calls = %q, want a restart with %s", calls, cfg.ServeModel)
	}
	s.Stop()
}

func TestServeMissingPodmanFailsWithAHint(t *testing.T) {
	s, changes := newTestServer(t)
	s.podman = "agenttunnel-no-such-podman"
	s.Apply(contracts.AutopilotConfig{Serve: true, Runtime: contracts.AutopilotRuntimePodman, Endpoint: "http://127.0.0.1:" + freePort(t)})

	st := waitState(t, s, changes, Failed)
	if !strings.Contains(st.Error, "podman is not on PATH") {
		t.Fatalf("error %q does not say podman is missing", st.Error)
	}
	if _, text, _ := s.Logs(0); !strings.Contains(text, "podman is not on PATH") {
		t.Fatalf("logs %q do not carry the failure", text)
	}
}

func TestServeMissingDockerFailsWithAHint(t *testing.T) {
	s, changes := newTestServer(t)
	s.docker = "agenttunnel-no-such-docker"
	s.Apply(contracts.AutopilotConfig{Serve: true, Runtime: contracts.AutopilotRuntimeDocker, Endpoint: "http://127.0.0.1:" + freePort(t)})

	st := waitState(t, s, changes, Failed)
	if !strings.Contains(st.Error, "docker is not on PATH") {
		t.Fatalf("error %q does not say docker is missing", st.Error)
	}
	if _, text, _ := s.Logs(0); !strings.Contains(text, "docker is not on PATH") {
		t.Fatalf("logs %q do not carry the failure", text)
	}
}

func TestServeLogsAreSentOnlyWhenTheyChange(t *testing.T) {
	s, changes := newTestServer(t)
	s.Apply(contracts.AutopilotConfig{Serve: true, Endpoint: "http://127.0.0.1:" + freePort(t)})
	waitState(t, s, changes, Running)
	defer s.Stop()

	seq, text, changed := s.Logs(0)
	if !changed || !strings.Contains(text, "loading model") || !strings.Contains(text, "$ ") {
		t.Fatalf("first read: changed=%v text=%q, want the command and the model's output", changed, text)
	}
	if again, text, changed := s.Logs(seq); changed || text != "" || again != seq {
		t.Fatalf("read at the current seq: seq=%d changed=%v text=%q, want nothing new", again, changed, text)
	}
}

func TestLogsKeepTheLastDrawOfAProgressBar(t *testing.T) {
	got := readable("start\r\ndownload 10%\rdownload 50%\rdownload 100%\nready")
	if want := "start\ndownload 100%\nready"; got != want {
		t.Fatalf("readable = %q, want %q", got, want)
	}
}

func TestLogBufferKeepsWholeLinesWithinItsBound(t *testing.T) {
	var l logBuffer
	line := strings.Repeat("x", 99) + "\n"
	for range logMax/len(line) + 50 {
		_, _ = l.Write([]byte(line))
	}
	text := l.text()
	if len(text) > logMax || !strings.HasPrefix(text, "x") || strings.Contains(text, "\nx\n") {
		t.Fatalf("kept %d bytes, starting %q", len(text), text[:20])
	}
	for _, ln := range strings.Split(strings.TrimSuffix(text, "\n"), "\n") {
		if len(ln) != 99 {
			t.Fatalf("a cut line survived: %d bytes", len(ln))
		}
	}
}
