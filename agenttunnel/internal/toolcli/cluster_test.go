package toolcli

import (
	"context"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/agenttunnel/agenttunnel-go/internal/clusters"
	"github.com/agenttunnel/agenttunnel-go/internal/contextstore"
	"github.com/agenttunnel/agenttunnel-go/internal/domain"
	"github.com/agenttunnel/agenttunnel-go/internal/logstore"
	"github.com/agenttunnel/agenttunnel-go/internal/orchestrator"
	"github.com/agenttunnel/agenttunnel-go/internal/settings"
	"github.com/agenttunnel/agenttunnel-go/internal/toolbox"
	"github.com/agenttunnel/agenttunnel-go/internal/transport"
)

func stripClusterTargetForTest(args []string) []string {
	i := 0
	for i < len(args) {
		if args[i] == "--kubeconfig" || args[i] == "--context" {
			i += 2
			continue
		}
		break
	}
	return args[i:]
}

func newClusterToolCLIServer(t *testing.T) (calls *[][]string, mu *sync.Mutex) {
	t.Helper()
	t.Setenv("KUBECONFIG", "")
	t.Setenv("TELEPORT_HOME", "")
	home := t.TempDir()
	if err := os.MkdirAll(filepath.Join(home, ".kube"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, ".kube", "config"), []byte(`apiVersion: v1
kind: Config
current-context: prod
clusters:
- name: prod
  cluster:
    server: https://api.prod.example.com
contexts:
- name: prod
  context:
    cluster: prod
    user: prod
`), 0o644); err != nil {
		t.Fatal(err)
	}
	calls = &[][]string{}
	mu = &sync.Mutex{}
	svc := clusters.New(clusters.Options{
		StateDir: t.TempDir(),
		Home:     home,
		LookPath: func(name string) (string, error) {
			if name == "kubectl" {
				return "/fake/kubectl", nil
			}
			return "", exec.ErrNotFound
		},
		Run: func(_ context.Context, cmd clusters.Command) (clusters.RunResult, error) {
			args := stripClusterTargetForTest(cmd.Args)
			mu.Lock()
			*calls = append(*calls, append([]string(nil), args...))
			mu.Unlock()
			switch {
			case len(args) >= 2 && args[0] == "get" && args[1] == "nodes,namespaces":
				return clusters.RunResult{Stdout: []byte(`{"items":[
					{"kind":"Node","metadata":{"name":"n1"},"status":{"conditions":[{"type":"Ready","status":"True"}]}},
					{"kind":"Namespace","metadata":{"name":"prod"},"status":{"phase":"Active"}}
				]}`)}, nil
			case len(args) >= 2 && strings.HasPrefix(args[1], "pods,deployments"):
				return clusters.RunResult{Stdout: []byte(`{"items":[
					{"kind":"Pod","metadata":{"name":"web","namespace":"prod"},"status":{"phase":"Running","containerStatuses":[{"ready":true,"state":{}}]}},
					{"kind":"Pod","metadata":{"name":"idle","namespace":"prod"},"status":{"phase":"Pending"}},
					{"kind":"Deployment","metadata":{"name":"web","namespace":"prod"},"spec":{"replicas":1},"status":{"readyReplicas":1,"availableReplicas":1}}
				]}`)}, nil
			case len(args) >= 2 && args[1] == "events":
				return clusters.RunResult{Stdout: []byte(`{"items":[]}`)}, nil
			case len(args) >= 1 && args[0] == "version":
				return clusters.RunResult{Stdout: []byte(`{"serverVersion":{"gitVersion":"v1.30.1"}}`)}, nil
			case len(args) >= 3 && args[0] == "get" && args[1] == "pods" && args[2] == "web":
				return clusters.RunResult{Stdout: []byte("apiVersion: v1\nkind: Pod\nmetadata:\n  name: web\n")}, nil
			case len(args) >= 2 && args[0] == "get" && args[1] == "pods":
				return clusters.RunResult{Stdout: []byte(`{"items":[{"kind":"Pod","metadata":{"name":"web","namespace":"prod"},"status":{"phase":"Running","containerStatuses":[{"ready":true,"state":{}}]}}]}`)}, nil
			case len(args) >= 1 && args[0] == "logs":
				return clusters.RunResult{Stdout: []byte("log line\n")}, nil
			case len(args) >= 2 && args[0] == "get" && args[1] == "deployments":
				return clusters.RunResult{Stdout: []byte("NAME  READY\nweb   1/1\n")}, nil
			case len(args) >= 1 && args[0] == "delete":
				return clusters.RunResult{Stderr: `Error from server (NotFound): pods "x" not found`, ExitCode: 1}, nil
			}
			return clusters.RunResult{Stderr: "unexpected kubectl " + strings.Join(args, " "), ExitCode: 1}, nil
		},
	})

	ctx := context.Background()
	eng := domain.NewEngine(domain.NewMemoryStore(), nil)
	eng.Start(ctx)
	t.Cleanup(eng.Close)
	box := toolbox.New()
	runner := orchestrator.NewRunner(orchestrator.Deps{
		Engine:  eng,
		Logs:    logstore.New(t.TempDir()),
		Mailbox: contextstore.NewMailbox(),
		Tools:   box,
	})
	disp := transport.NewDispatcher(transport.DispatcherDeps{
		Engine: eng, Runner: runner, Settings: settings.New(t.TempDir()), Clusters: svc,
	})
	srv := transport.NewServer(disp, eng, runner, "secret", box, nil)
	httpSrv := httptest.NewServer(srv.Handler())
	t.Cleanup(httpSrv.Close)
	t.Setenv("AT_DAEMON_URL", httpSrv.URL)
	t.Setenv("AT_TOKEN", "secret")
	t.Setenv("AT_THREAD_ID", "t1")
	t.Setenv("AT_AGENT_ID", "agent-exec")
	return calls, mu
}

func TestClusterToolCLI(t *testing.T) {
	calls, mu := newClusterToolCLIServer(t)

	var code int
	out := captureStdout(t, func() { code = Run([]string{"cluster", "list"}) })
	if code != 0 || !strings.Contains(out, "prod") || !strings.Contains(out, "kubeconfig") {
		t.Fatalf("list exit=%d:\n%s", code, out)
	}
	// No action defaults to list.
	out = captureStdout(t, func() { code = Run([]string{"cluster"}) })
	if code != 0 || !strings.Contains(out, "NAME") || !strings.Contains(out, "prod") {
		t.Fatalf("default list exit=%d:\n%s", code, out)
	}
	out = captureStdout(t, func() { code = Run([]string{"cluster", "overview", "--cluster", "prod"}) })
	if code != 0 || !strings.Contains(out, "Cluster: prod") || !strings.Contains(out, "Nodes: 1 total") || !strings.Contains(out, "Pods: 2 total") {
		t.Fatalf("overview exit=%d:\n%s", code, out)
	}
	out = captureStdout(t, func() {
		code = Run([]string{"cluster", "resources", "--cluster", "prod", "--resource", "pods", "--all-namespaces"})
	})
	if code != 0 || !strings.Contains(out, "web") || !strings.Contains(out, "NAMESPACE") {
		t.Fatalf("resources exit=%d:\n%s", code, out)
	}
	mu.Lock()
	last := (*calls)[len(*calls)-1]
	mu.Unlock()
	if strings.Join(last, " ") != "get pods -A -o json" {
		t.Fatalf("resources args = %v", last)
	}
	out = captureStdout(t, func() {
		code = Run([]string{"cluster", "yaml", "--cluster", "prod", "--resource", "pods", "--name", "web", "--namespace", "prod"})
	})
	if code != 0 || !strings.Contains(out, "kind: Pod") {
		t.Fatalf("yaml exit=%d:\n%s", code, out)
	}
	out = captureStdout(t, func() {
		code = Run([]string{"cluster", "logs", "--cluster", "prod", "--name", "web", "--namespace", "prod", "--container", "app", "--tail", "25"})
	})
	if code != 0 || !strings.Contains(out, "log line") {
		t.Fatalf("logs exit=%d:\n%s", code, out)
	}
	mu.Lock()
	last = (*calls)[len(*calls)-1]
	mu.Unlock()
	if strings.Join(last, " ") != "logs web -n prod -c app --tail=25" {
		t.Fatalf("logs args = %v", last)
	}
	out = captureStdout(t, func() {
		code = Run([]string{"cluster", "kubectl", "--cluster", "prod", "--command", "get deployments -A", "--timeout", "45"})
	})
	if code != 0 || !strings.Contains(out, "NAME  READY") || !strings.Contains(out, "exit: 0") {
		t.Fatalf("kubectl exit=%d:\n%s", code, out)
	}
	out = captureStdout(t, func() {
		code = Run([]string{"cluster", "kubectl", "--cluster", "prod", "--command", "delete pod x"})
	})
	if code != 0 || !strings.Contains(out, "NotFound") || !strings.Contains(out, "exit: 1") {
		t.Fatalf("kubectl delete exit=%d:\n%s", code, out)
	}
	// --action form and error propagation.
	out = captureStdout(t, func() {
		code = Run([]string{"cluster", "--action", "overview", "--cluster", "prod"})
	})
	if code != 0 || !strings.Contains(out, "Cluster: prod") {
		t.Fatalf("--action overview exit=%d:\n%s", code, out)
	}
	if code := Run([]string{"cluster", "overview", "--cluster", "missing"}); code != 1 {
		t.Fatalf("unknown cluster exit = %d, want 1", code)
	}
	if code := Run([]string{"cluster", "kubectl", "--cluster", "prod", "--command", "config view"}); code != 1 {
		t.Fatalf("rejected kubectl exit = %d, want 1", code)
	}
}
