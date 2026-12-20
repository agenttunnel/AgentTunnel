package transport

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/agenttunnel/agenttunnel-go/internal/clusters"
	"github.com/agenttunnel/agenttunnel-go/internal/toolbox"
)

const clusterTestKubeconfig = `apiVersion: v1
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
`

func stripClusterTarget(args []string) []string {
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

func newClusterFixture(t *testing.T, handler func(cmd clusters.Command) (clusters.RunResult, error)) *Dispatcher {
	t.Helper()
	t.Setenv("KUBECONFIG", "")
	t.Setenv("TELEPORT_HOME", "")
	home := t.TempDir()
	if err := os.MkdirAll(filepath.Join(home, ".kube"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, ".kube", "config"), []byte(clusterTestKubeconfig), 0o644); err != nil {
		t.Fatal(err)
	}
	svc := clusters.New(clusters.Options{
		StateDir: t.TempDir(),
		Home:     home,
		LookPath: func(name string) (string, error) {
			if name == "kubectl" {
				return "/fake/kubectl", nil
			}
			return "", exec.ErrNotFound
		},
		Run: func(ctx context.Context, cmd clusters.Command) (clusters.RunResult, error) { return handler(cmd) },
	})
	return NewDispatcher(DispatcherDeps{Clusters: svc})
}

func clusterFakeKubectl(t *testing.T) func(cmd clusters.Command) (clusters.RunResult, error) {
	return func(cmd clusters.Command) (clusters.RunResult, error) {
		args := stripClusterTarget(cmd.Args)
		switch {
		case len(args) >= 2 && args[0] == "get" && args[1] == "nodes,namespaces":
			return clusters.RunResult{Stdout: []byte(`{"items":[
				{"kind":"Node","metadata":{"name":"n1"},"status":{"conditions":[{"type":"Ready","status":"True"}],"capacity":{"cpu":"2","memory":"8Gi"}}},
				{"kind":"Namespace","metadata":{"name":"prod"},"status":{"phase":"Active"}}
			]}`)}, nil
		case len(args) >= 2 && strings.HasPrefix(args[1], "pods,deployments"):
			return clusters.RunResult{Stdout: []byte(`{"items":[
				{"kind":"Pod","metadata":{"name":"web","namespace":"prod"},"status":{"phase":"Running","containerStatuses":[{"ready":true,"state":{}}]}},
				{"kind":"Deployment","metadata":{"name":"web","namespace":"prod"},"spec":{"replicas":1},"status":{"readyReplicas":1,"availableReplicas":1}}
			]}`)}, nil
		case len(args) >= 2 && args[1] == "events":
			return clusters.RunResult{Stdout: []byte(`{"items":[]}`)}, nil
		case len(args) >= 1 && args[0] == "version":
			return clusters.RunResult{Stdout: []byte(`{"serverVersion":{"gitVersion":"v1.30.1"}}`)}, nil
		case len(args) >= 3 && args[0] == "get" && args[1] == "pods" && args[2] == "web":
			return clusters.RunResult{Stdout: []byte("apiVersion: v1\nkind: Pod\nmetadata:\n  name: web\n  namespace: prod\n")}, nil
		case len(args) >= 2 && args[0] == "get" && args[1] == "pods":
			return clusters.RunResult{Stdout: []byte(`{"items":[{"kind":"Pod","metadata":{"name":"web","namespace":"prod"},"status":{"phase":"Running","containerStatuses":[{"ready":true,"state":{}}]}}]}`)}, nil
		case len(args) >= 1 && args[0] == "logs":
			return clusters.RunResult{Stdout: []byte("log line\n")}, nil
		case len(args) >= 1 && args[0] == "describe":
			return clusters.RunResult{Stdout: []byte("Name: web\nNamespace: prod\n")}, nil
		case len(args) >= 2 && args[0] == "get" && args[1] == "deployments":
			return clusters.RunResult{Stdout: []byte("NAME  READY\nweb   1/1\n")}, nil
		case len(args) >= 1 && args[0] == "delete":
			return clusters.RunResult{Stderr: `Error from server (NotFound): pods "x" not found`, ExitCode: 1}, nil
		}
		return clusters.RunResult{Stderr: "unexpected kubectl " + strings.Join(args, " "), ExitCode: 1}, nil
	}
}

func callJSON[T any](t *testing.T, disp *Dispatcher, method string, params any) T {
	t.Helper()
	var raw json.RawMessage
	if params != nil {
		b, err := json.Marshal(params)
		if err != nil {
			t.Fatal(err)
		}
		raw = b
	}
	out, err := disp.Handle(context.Background(), Request{Method: method, Params: raw})
	if err != nil {
		t.Fatalf("%s: %v", method, err)
	}
	data, err := json.Marshal(out)
	if err != nil {
		t.Fatal(err)
	}
	var v T
	if err := json.Unmarshal(data, &v); err != nil {
		t.Fatal(err)
	}
	return v
}

func TestClusterRPCs(t *testing.T) {
	disp := newClusterFixture(t, clusterFakeKubectl(t))
	ctx := context.Background()

	inv := callJSON[clusters.Inventory](t, disp, "cluster.list", map[string]any{})
	if len(inv.Clusters) != 1 || inv.Clusters[0].Name != "prod" || !inv.Clusters[0].Accessible {
		t.Fatalf("inventory = %+v", inv)
	}
	if inv.Teleport.Available || !strings.Contains(inv.Teleport.Message, "tsh") {
		t.Fatalf("teleport = %+v", inv.Teleport)
	}

	ov := callJSON[clusters.ClusterOverview](t, disp, "cluster.overview", map[string]any{"cluster": "prod"})
	if ov.Cluster != "prod" || ov.Nodes.Total != 1 || ov.Nodes.Ready != 1 || ov.Pods.Running != 1 || ov.Version != "v1.30.1" {
		t.Fatalf("overview = %+v", ov)
	}

	list := callJSON[clusters.ResourceList](t, disp, "cluster.resources", map[string]any{
		"cluster": "prod", "resource": "pods", "allNamespaces": true,
	})
	if list.Total != 1 || len(list.Rows) != 1 || list.Rows[0].Name != "web" || !list.AllNamespaces {
		t.Fatalf("resources = %+v", list)
	}

	obj := callJSON[clusters.ObjectView](t, disp, "cluster.resource", map[string]any{
		"cluster": "prod", "resource": "pods", "name": "web", "namespace": "prod",
	})
	if !strings.Contains(obj.YAML, "kind: Pod") {
		t.Fatalf("resource = %+v", obj)
	}

	described, err := disp.Handle(ctx, Request{Method: "cluster.describe", Params: json.RawMessage(`{"cluster":"prod","resource":"pods","name":"web","namespace":"prod"}`)})
	if err != nil {
		t.Fatal(err)
	}
	if text, _ := described.(map[string]any)["text"].(string); !strings.Contains(text, "Name: web") {
		t.Fatalf("describe = %#v", described)
	}

	logs := callJSON[clusters.LogView](t, disp, "cluster.logs", map[string]any{
		"cluster": "prod", "pod": "web", "namespace": "prod", "container": "app", "tail": 50,
	})
	if !strings.Contains(logs.Logs, "log line") {
		t.Fatalf("logs = %+v", logs)
	}

	contextView := callJSON[clusters.ContextView](t, disp, "cluster.context", map[string]any{"cluster": "prod"})
	if contextView.Title != "Cluster prod" || !strings.Contains(contextView.Text, "# Cluster context: prod") {
		t.Fatalf("context = %+v", contextView)
	}
	if !strings.Contains(contextView.Text, "tool cluster kubectl") {
		t.Fatalf("context missing tool help:\n%s", contextView.Text)
	}

	kv := callJSON[clusters.KubectlView](t, disp, "cluster.kubectl", map[string]any{
		"cluster": "prod", "command": "get deployments -A",
	})
	if kv.ExitCode != 0 || !strings.Contains(kv.Output, "NAME  READY") {
		t.Fatalf("kubectl = %+v", kv)
	}
	kv = callJSON[clusters.KubectlView](t, disp, "cluster.kubectl", map[string]any{
		"cluster": "prod", "command": "delete pod x",
	})
	if kv.ExitCode != 1 || !strings.Contains(kv.Output, "NotFound") {
		t.Fatalf("kubectl delete = %+v", kv)
	}
	if _, err := disp.Handle(ctx, Request{Method: "cluster.kubectl", Params: json.RawMessage(`{"cluster":"prod","command":"config view"}`)}); err == nil {
		t.Fatal("expected kubectl config to be rejected")
	}
	if _, err := disp.Handle(ctx, Request{Method: "cluster.sync"}); err == nil || !strings.Contains(err.Error(), "tsh") {
		t.Fatalf("sync error = %v", err)
	}
	if _, err := disp.Handle(ctx, Request{Method: "cluster.overview", Params: json.RawMessage(`{"cluster":"missing"}`)}); err == nil {
		t.Fatal("expected unknown cluster error")
	}
}

func TestClusterRPCsUnavailable(t *testing.T) {
	disp := NewDispatcher(DispatcherDeps{})
	_, err := disp.Handle(context.Background(), Request{Method: "cluster.list"})
	if err == nil || !strings.Contains(err.Error(), "unavailable") {
		t.Fatalf("err = %v, want unavailable", err)
	}
}

func postClusterTool(t *testing.T, url string, body map[string]any) (int, string) {
	t.Helper()
	raw, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	req, err := http.NewRequest(http.MethodPost, url+"/tool/call", bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer secret")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var buf bytes.Buffer
	_, _ = buf.ReadFrom(resp.Body)
	return resp.StatusCode, buf.String()
}

func TestClusterToolCallHTTP(t *testing.T) {
	disp := newClusterFixture(t, clusterFakeKubectl(t))
	srv := NewServer(disp, nil, nil, "secret", toolbox.New(), nil)
	httpSrv := httptest.NewServer(srv.Handler())
	t.Cleanup(httpSrv.Close)

	base := map[string]any{"threadId": "t1", "agentId": "agent-exec", "kind": "cluster"}

	status, body := postClusterTool(t, httpSrv.URL, mergeMap(base, map[string]any{"action": "list"}))
	if status != http.StatusOK || !strings.Contains(body, "prod") {
		t.Fatalf("list = %d %s", status, body)
	}
	status, body = postClusterTool(t, httpSrv.URL, mergeMap(base, map[string]any{"action": "overview", "cluster": "prod"}))
	if status != http.StatusOK || !strings.Contains(body, "Cluster: prod") || !strings.Contains(body, "Nodes: 1 total") {
		t.Fatalf("overview = %d %s", status, body)
	}
	status, body = postClusterTool(t, httpSrv.URL, mergeMap(base, map[string]any{
		"action": "resources", "cluster": "prod", "resource": "pods", "allNamespaces": true,
	}))
	if status != http.StatusOK || !strings.Contains(body, "web") || !strings.Contains(body, "NAMESPACE") {
		t.Fatalf("resources = %d %s", status, body)
	}
	status, body = postClusterTool(t, httpSrv.URL, mergeMap(base, map[string]any{
		"action": "yaml", "cluster": "prod", "resource": "pods", "name": "web", "namespace": "prod",
	}))
	if status != http.StatusOK || !strings.Contains(body, "kind: Pod") {
		t.Fatalf("yaml = %d %s", status, body)
	}
	status, body = postClusterTool(t, httpSrv.URL, mergeMap(base, map[string]any{
		"action": "logs", "cluster": "prod", "name": "web", "namespace": "prod",
	}))
	if status != http.StatusOK || !strings.Contains(body, "log line") {
		t.Fatalf("logs = %d %s", status, body)
	}
	status, body = postClusterTool(t, httpSrv.URL, mergeMap(base, map[string]any{
		"action": "describe", "cluster": "prod", "resource": "pods", "name": "web", "namespace": "prod",
	}))
	if status != http.StatusOK || !strings.Contains(body, "Name: web") {
		t.Fatalf("describe = %d %s", status, body)
	}
	status, body = postClusterTool(t, httpSrv.URL, mergeMap(base, map[string]any{
		"action": "kubectl", "cluster": "prod", "command": "get deployments -A",
	}))
	if status != http.StatusOK || !strings.Contains(body, "NAME  READY") || !strings.Contains(body, `"exitCode":0`) {
		t.Fatalf("kubectl = %d %s", status, body)
	}
	status, body = postClusterTool(t, httpSrv.URL, mergeMap(base, map[string]any{
		"action": "kubectl", "cluster": "prod", "command": "delete pod x",
	}))
	if status != http.StatusOK || !strings.Contains(body, `"exitCode":1`) || !strings.Contains(body, "NotFound") {
		t.Fatalf("kubectl delete = %d %s", status, body)
	}

	// Refusals reach the agent as 400s.
	status, body = postClusterTool(t, httpSrv.URL, mergeMap(base, map[string]any{
		"action": "kubectl", "cluster": "prod", "command": "config view",
	}))
	if status != http.StatusBadRequest || !strings.Contains(body, "not available through the cluster tool") {
		t.Fatalf("config refusal = %d %s", status, body)
	}
	status, body = postClusterTool(t, httpSrv.URL, mergeMap(base, map[string]any{"action": "overview"}))
	if status != http.StatusBadRequest || !strings.Contains(body, "cluster is required") {
		t.Fatalf("missing cluster = %d %s", status, body)
	}
	status, body = postClusterTool(t, httpSrv.URL, mergeMap(base, map[string]any{"action": "bogus", "cluster": "prod"}))
	if status != http.StatusBadRequest || !strings.Contains(body, "unknown cluster action") {
		t.Fatalf("unknown action = %d %s", status, body)
	}
}

func mergeMap(a, b map[string]any) map[string]any {
	out := make(map[string]any, len(a)+len(b))
	for k, v := range a {
		out[k] = v
	}
	for k, v := range b {
		out[k] = v
	}
	return out
}
