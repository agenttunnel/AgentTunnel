package autopilot

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"os"
	"strings"
	"testing"

	"github.com/agenttunnel/agenttunnel-go/internal/contracts"
)

// TestServeHelperProcess is the fake llama-server: the test binary re-executed
// with AT_SERVE_HELPER set. It answers /health on the --port it was given until
// the daemon kills it. Without the variable it does nothing.
func TestServeHelperProcess(t *testing.T) {
	if os.Getenv("AT_SERVE_HELPER") != "1" {
		return
	}
	port := ""
	for i, a := range os.Args {
		if a == "--port" && i+1 < len(os.Args) {
			port = os.Args[i+1]
		}
	}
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
	s.binary = os.Args[0]
	// "--" ends the test binary's own flags, so llama-server flags pass through.
	s.prefix = []string{"-test.run=^TestServeHelperProcess$", "--"}
	return s, changes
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
}

func TestServeRefusesANonLoopbackEndpoint(t *testing.T) {
	s, _ := newTestServer(t)
	s.Apply(contracts.AutopilotConfig{Serve: true, Endpoint: "http://10.0.0.5:8080"})

	st := s.Status()
	if st.State != Failed || !strings.Contains(st.Error, "loopback") {
		t.Fatalf("remote endpoint: %+v, want failed with a loopback hint", st)
	}
}
