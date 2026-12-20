package clusters

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

type fakeRun struct {
	mu    sync.Mutex
	calls []Command
	fn    func(ctx context.Context, cmd Command) (RunResult, error)
}

func (f *fakeRun) run(ctx context.Context, cmd Command) (RunResult, error) {
	f.mu.Lock()
	f.calls = append(f.calls, cmd)
	f.mu.Unlock()
	return f.fn(ctx, cmd)
}

func (f *fakeRun) all() []Command {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]Command(nil), f.calls...)
}

func (f *fakeRun) find(match func(Command) bool) (Command, bool) {
	for _, c := range f.all() {
		if match(c) {
			return c, true
		}
	}
	return Command{}, false
}

type testEnv struct {
	t     *testing.T
	home  string
	state string
	tools map[string]bool
	run   *fakeRun
	svc   *Service
	now   time.Time
}

func newTestEnv(t *testing.T) *testEnv {
	t.Helper()
	t.Setenv("KUBECONFIG", "")
	t.Setenv("TELEPORT_HOME", "")
	home := t.TempDir()
	state := t.TempDir()
	env := &testEnv{
		t: t, home: home, state: state,
		tools: map[string]bool{"kubectl": true},
		now:   time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC),
	}
	env.run = &fakeRun{fn: func(_ context.Context, cmd Command) (RunResult, error) {
		return RunResult{}, fmt.Errorf("unexpected command %s %v", cmd.Name, cmd.Args)
	}}
	env.svc = New(Options{
		StateDir: state,
		Home:     home,
		LookPath: func(name string) (string, error) {
			if env.tools[name] {
				return "/fake/" + name, nil
			}
			return "", exec.ErrNotFound
		},
		Run: env.run.run,
		Now: func() time.Time { return env.now },
	})
	return env
}

func (e *testEnv) write(path, content string) string {
	e.t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		e.t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		e.t.Fatal(err)
	}
	return path
}

func (e *testEnv) userKubeconfig(content string) string {
	return e.write(filepath.Join(e.home, ".kube", "config"), content)
}

func ok(stdout string) (RunResult, error) {
	return RunResult{Stdout: []byte(stdout), ExitCode: 0}, nil
}

func fail(exit int, stderr string) (RunResult, error) {
	return RunResult{Stderr: stderr, ExitCode: exit}, nil
}

const teleportStatusOK = `{
  "active": {
    "profile_url": "https://teleport.example.com:443",
    "username": "alice",
    "cluster": "acme",
    "valid_until": "2026-12-20T00:00:00Z"
  },
  "profiles": []
}`

const teleportListAllJSON = `[
  {"proxy":"teleport.example.com:443","cluster":"acme","kube_cluster":{"kind":"kube_cluster","metadata":{"name":"prod-a","labels":{"env":"prod","region":"us-east"}}}},
  {"proxy":"teleport.example.com:443","cluster":"acme","kube_cluster":{"kind":"kube_cluster","metadata":{"name":"prod-b","labels":{"env":"prod"}}}}
]`

const userKubeconfigWithProdA = `apiVersion: v1
kind: Config
current-context: acme-prod-a
clusters:
- name: acme-prod-a
  cluster:
    server: https://teleport.example.com:443
- name: plain-local
  cluster:
    server: https://127.0.0.1:6443
contexts:
- name: acme-prod-a
  context:
    cluster: acme-prod-a
    user: acme-prod-a
    namespace: payments
    extensions:
    - name: teleport.kube.name
      extension: prod-a
    - name: kubeconfig.teleport.dev/teleport-cluster-name
      extension: acme
    - name: kubeconfig.teleport.dev/profile-name
      extension: teleport.example.com
- name: plain-local
  context:
    cluster: plain-local
    user: plain-local
`

func installTeleportFake(t *testing.T, env *testEnv, kubeLSArgs string, kubeLS string) {
	t.Helper()
	env.tools["tsh"] = true
	if kubeLSArgs == "" {
		kubeLSArgs = "-R"
	}
	env.run.fn = func(_ context.Context, cmd Command) (RunResult, error) {
		if cmd.Name == "tsh" {
			switch {
			case len(cmd.Args) >= 2 && cmd.Args[0] == "status":
				return ok(teleportStatusOK)
			case len(cmd.Args) >= 2 && cmd.Args[0] == "kube" && cmd.Args[1] == "ls":
				joined := strings.Join(cmd.Args, " ")
				if (kubeLSArgs == "-R" && strings.Contains(joined, "-R")) || (kubeLSArgs == "-f" && !strings.Contains(joined, "-R")) {
					return ok(kubeLS)
				}
				return fail(1, "unknown shape")
			}
		}
		return RunResult{}, fmt.Errorf("unexpected command %s %v", cmd.Name, cmd.Args)
	}
}

func TestInventoryTeleportAndKubeconfig(t *testing.T) {
	env := newTestEnv(t)
	env.userKubeconfig(userKubeconfigWithProdA)
	installTeleportFake(t, env, "-R", teleportListAllJSON)

	inv, err := env.svc.Inventory(context.Background(), false)
	if err != nil {
		t.Fatal(err)
	}
	if !inv.Teleport.Available || !inv.Teleport.LoggedIn {
		t.Fatalf("teleport = %+v, want available and logged in", inv.Teleport)
	}
	if inv.Teleport.Proxy != "teleport.example.com:443" || inv.Teleport.User != "alice" || inv.Teleport.Cluster != "acme" {
		t.Fatalf("teleport = %+v", inv.Teleport)
	}
	if len(inv.Clusters) != 3 {
		t.Fatalf("clusters = %d (%+v), want 3", len(inv.Clusters), inv.Clusters)
	}
	byName := map[string]Cluster{}
	for _, c := range inv.Clusters {
		byName[c.Name] = c
	}
	prodA := byName["prod-a"]
	if prodA.Source != "teleport" || !prodA.Accessible || prodA.Context != "acme-prod-a" || prodA.Namespace != "payments" || !prodA.Current {
		t.Fatalf("prod-a = %+v", prodA)
	}
	if prodA.Labels["env"] != "prod" || prodA.Teleport != "acme" || prodA.Proxy != "teleport.example.com:443" {
		t.Fatalf("prod-a metadata = %+v", prodA)
	}
	prodB := byName["prod-b"]
	if prodB.Accessible || !strings.Contains(prodB.Hint, "tsh kube login prod-b") {
		t.Fatalf("prod-b = %+v, want inaccessible with hint", prodB)
	}
	if plain := byName["plain-local"]; !plain.Accessible || plain.Source != "kubeconfig" {
		t.Fatalf("plain-local = %+v, want accessible kubeconfig cluster", plain)
	}
	// Teleport clusters sort before kubeconfig ones.
	if inv.Clusters[0].Source != "teleport" || inv.Clusters[len(inv.Clusters)-1].Source != "kubeconfig" {
		t.Fatalf("order = %+v", inv.Clusters)
	}

	// A second read inside the cache TTL does not rerun tsh.
	before := len(env.run.all())
	if _, err := env.svc.Inventory(context.Background(), false); err != nil {
		t.Fatal(err)
	}
	if got := len(env.run.all()); got != before {
		t.Fatalf("cached inventory ran %d more commands", got-before)
	}
	if _, err := env.svc.Inventory(context.Background(), true); err != nil {
		t.Fatal(err)
	}
	if got := len(env.run.all()); got == before {
		t.Fatal("refresh did not rerun discovery")
	}
}

func TestInventoryFallsBackToFlatKubeLS(t *testing.T) {
	env := newTestEnv(t)
	env.userKubeconfig(`apiVersion: v1
kind: Config
current-context: acme-staging
clusters:
- name: acme-staging
  cluster:
    server: https://teleport.example.com:443
contexts:
- name: acme-staging
  context:
    cluster: acme-staging
    user: acme-staging
    extensions:
    - name: kubeconfig.teleport.dev/teleport-cluster-name
      extension: acme
`)
	env.tools["tsh"] = true
	env.run.fn = func(_ context.Context, cmd Command) (RunResult, error) {
		if cmd.Name != "tsh" {
			return RunResult{}, fmt.Errorf("unexpected %s", cmd.Name)
		}
		switch {
		case cmd.Args[0] == "status":
			return ok(teleportStatusOK)
		case cmd.Args[0] == "kube" && strings.Contains(strings.Join(cmd.Args, " "), "-R"):
			return fail(1, "flag provided but not defined: -R")
		case cmd.Args[0] == "kube" && cmd.Args[1] == "ls":
			return ok(`[{"kube_cluster_name":"staging","labels":{"env":"staging"},"selected":true,"scope":""}]`)
		}
		return fail(1, "unexpected")
	}
	inv, err := env.svc.Inventory(context.Background(), false)
	if err != nil {
		t.Fatal(err)
	}
	if inv.Teleport.Message != "" {
		t.Fatalf("teleport message = %q, want empty", inv.Teleport.Message)
	}
	if len(inv.Clusters) != 1 {
		t.Fatalf("clusters = %+v", inv.Clusters)
	}
	c := inv.Clusters[0]
	if c.Name != "staging" || !c.Accessible || !c.Selected || c.Labels["env"] != "staging" {
		t.Fatalf("staging = %+v", c)
	}
	if c.Context != "acme-staging" {
		t.Fatalf("staging context = %q", c.Context)
	}
}

func TestInventoryNotLoggedInStillListsKubeconfigClusters(t *testing.T) {
	env := newTestEnv(t)
	env.userKubeconfig(`apiVersion: v1
kind: Config
current-context: local
clusters:
- name: local
  cluster:
    server: https://127.0.0.1:6443
contexts:
- name: local
  context:
    cluster: local
    user: local
`)
	env.tools["tsh"] = true
	env.run.fn = func(_ context.Context, cmd Command) (RunResult, error) {
		if cmd.Name == "tsh" {
			return fail(1, "Not logged in to Teleport. Run 'tsh login'.")
		}
		return RunResult{}, fmt.Errorf("unexpected %s", cmd.Name)
	}
	inv, err := env.svc.Inventory(context.Background(), false)
	if err != nil {
		t.Fatal(err)
	}
	if !inv.Teleport.Available || inv.Teleport.LoggedIn {
		t.Fatalf("teleport = %+v", inv.Teleport)
	}
	if !strings.Contains(inv.Teleport.Message, "Not logged in") {
		t.Fatalf("message = %q", inv.Teleport.Message)
	}
	if len(inv.Clusters) != 1 || inv.Clusters[0].Name != "local" || !inv.Clusters[0].Accessible {
		t.Fatalf("clusters = %+v", inv.Clusters)
	}
}

func TestInventoryWithoutTshShowsKubeconfigClusters(t *testing.T) {
	env := newTestEnv(t)
	env.userKubeconfig(userKubeconfigWithProdA)
	// tsh is not on PATH; the Teleport context in kubeconfig still appears.
	inv, err := env.svc.Inventory(context.Background(), false)
	if err != nil {
		t.Fatal(err)
	}
	if inv.Teleport.Available || inv.Teleport.Message == "" {
		t.Fatalf("teleport = %+v", inv.Teleport)
	}
	byName := map[string]Cluster{}
	for _, c := range inv.Clusters {
		byName[c.Name] = c
	}
	if c := byName["prod-a"]; !c.Accessible || c.Source != "teleport" || c.Teleport != "acme" || c.Proxy != "teleport.example.com" {
		t.Fatalf("prod-a = %+v", c)
	}
	if _, ok := byName["plain-local"]; !ok {
		t.Fatalf("plain-local missing: %+v", inv.Clusters)
	}
}

func TestInventoryStandaloneProfileKubeconfig(t *testing.T) {
	env := newTestEnv(t)
	file := filepath.Join(env.home, ".tsh", "keys", "teleport.example.com", "alice-kube", "acme", "prod-a-kubeconfig")
	env.write(file, `apiVersion: v1
kind: Config
current-context: acme-prod-a
clusters:
- name: acme-prod-a
  cluster:
    server: https://teleport.example.com:443
contexts:
- name: acme-prod-a
  context:
    cluster: acme-prod-a
    user: acme-prod-a
`)
	installTeleportFake(t, env, "-R", teleportListAllJSON)
	inv, err := env.svc.Inventory(context.Background(), false)
	if err != nil {
		t.Fatal(err)
	}
	var prodA *Cluster
	for i := range inv.Clusters {
		if inv.Clusters[i].Name == "prod-a" {
			prodA = &inv.Clusters[i]
		}
	}
	if prodA == nil || !prodA.Accessible {
		t.Fatalf("prod-a = %+v, want accessible from standalone profile kubeconfig", prodA)
	}
	if prodA.target.kubeconfig != file || prodA.target.context != "acme-prod-a" {
		t.Fatalf("target = %+v, want file %s", prodA.target, file)
	}
}

func TestSyncWritesManagedKubeconfigAndInvalidatesCache(t *testing.T) {
	env := newTestEnv(t)
	env.userKubeconfig(`apiVersion: v1
kind: Config
clusters: []
contexts: []
`)
	installTeleportFake(t, env, "-R", teleportListAllJSON)
	managed := filepath.Join(env.state, "clusters", "teleport.kubeconfig")
	env.run.fn = func(_ context.Context, cmd Command) (RunResult, error) {
		switch cmd.Name {
		case "tsh":
			if cmd.Args[0] == "status" {
				return ok(teleportStatusOK)
			}
			if cmd.Args[0] == "kube" && cmd.Args[1] == "ls" {
				return ok(teleportListAllJSON)
			}
			if cmd.Args[0] == "kube" && cmd.Args[1] == "login" {
				env.write(managed, `apiVersion: v1
kind: Config
current-context: acme-prod-a
clusters:
- name: acme-prod-a
  cluster:
    server: https://teleport.example.com:443
contexts:
- name: acme-prod-a
  context:
    cluster: acme-prod-a
    user: acme-prod-a
    extensions:
    - name: teleport.kube.name
      extension: prod-a
    - name: kubeconfig.teleport.dev/teleport-cluster-name
      extension: acme
`)
				return ok("Created kubeconfig with every Kubernetes cluster available.")
			}
		}
		return RunResult{}, fmt.Errorf("unexpected %s %v", cmd.Name, cmd.Args)
	}
	if _, err := env.svc.Inventory(context.Background(), false); err != nil {
		t.Fatal(err)
	}
	if err := env.svc.Sync(context.Background()); err != nil {
		t.Fatal(err)
	}
	login, found := env.run.find(func(c Command) bool {
		return c.Name == "tsh" && len(c.Args) >= 3 && c.Args[1] == "login" && c.Args[2] == "--all"
	})
	if !found {
		t.Fatalf("login command not run: %+v", env.run.all())
	}
	wantEnv := "KUBECONFIG=" + managed
	if len(login.Env) != 1 || login.Env[0] != wantEnv {
		t.Fatalf("login env = %v, want %q", login.Env, wantEnv)
	}
	info, err := os.Stat(managed)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("managed kubeconfig mode = %v, want 0600", info.Mode().Perm())
	}
	inv, err := env.svc.Inventory(context.Background(), false)
	if err != nil {
		t.Fatal(err)
	}
	if inv.Teleport.SyncedAt == "" {
		t.Fatal("sync timestamp missing")
	}
	for _, c := range inv.Clusters {
		if c.Name == "prod-a" && (!c.Accessible || c.Context != "acme-prod-a") {
			t.Fatalf("prod-a after sync = %+v", c)
		}
	}
}

func TestSyncErrors(t *testing.T) {
	env := newTestEnv(t)
	if err := env.svc.Sync(context.Background()); err == nil || !strings.Contains(err.Error(), "tsh") {
		t.Fatalf("missing tsh error = %v", err)
	}
	env.tools["tsh"] = true
	env.run.fn = func(_ context.Context, _ Command) (RunResult, error) {
		return fail(1, "not logged in\nmore detail")
	}
	if err := env.svc.Sync(context.Background()); err == nil || !strings.Contains(err.Error(), "not logged in") {
		t.Fatalf("login error = %v", err)
	}
	env.run.fn = func(_ context.Context, _ Command) (RunResult, error) { return ok("done") }
	if err := env.svc.Sync(context.Background()); err == nil || !strings.Contains(err.Error(), "wrote no kubeconfig") {
		t.Fatalf("missing file error = %v", err)
	}
}

// --- kubectl operations -----------------------------------------------------

// localCluster writes a kubeconfig with one non-Teleport context and returns
// an env whose runner answers kubectl calls through handler.
func localCluster(t *testing.T, handler func(cmd Command) (RunResult, error)) *testEnv {
	t.Helper()
	env := newTestEnv(t)
	env.userKubeconfig(`apiVersion: v1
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
`)
	env.run.fn = func(_ context.Context, cmd Command) (RunResult, error) {
		if cmd.Name == "kubectl" {
			return handler(cmd)
		}
		return RunResult{}, fmt.Errorf("unexpected %s %v", cmd.Name, cmd.Args)
	}
	return env
}

func kubectlArgs(cmd Command) []string {
	// strip the target prefix `--kubeconfig <file> --context prod`
	i := 0
	for i < len(cmd.Args) {
		if cmd.Args[i] == "--kubeconfig" || cmd.Args[i] == "--context" {
			i += 2
			continue
		}
		break
	}
	return cmd.Args[i:]
}

func TestOverviewSummarizesCluster(t *testing.T) {
	env := localCluster(t, func(cmd Command) (RunResult, error) {
		args := kubectlArgs(cmd)
		switch {
		case len(args) >= 2 && args[0] == "get" && args[1] == "nodes,namespaces":
			return ok(`{"kind":"List","items":[
				{"kind":"Node","metadata":{"name":"node-1","labels":{"node-role.kubernetes.io/control-plane":""}},"status":{"conditions":[{"type":"Ready","status":"True"}],"capacity":{"cpu":"4","memory":"16Gi"},"addresses":[{"type":"InternalIP","address":"10.0.0.1"}],"nodeInfo":{"kubeletVersion":"v1.30.1"}}},
				{"kind":"Node","metadata":{"name":"node-2"},"status":{"conditions":[{"type":"Ready","status":"False"}],"capacity":{"cpu":"8","memory":"32Gi"}}},
				{"kind":"Namespace","metadata":{"name":"default"},"status":{"phase":"Active"}},
				{"kind":"Namespace","metadata":{"name":"prod"},"status":{"phase":"Active"}}
			]}`)
		case len(args) >= 2 && args[0] == "get" && strings.HasPrefix(args[1], "pods,deployments"):
			return ok(`{"kind":"List","items":[
				{"kind":"Pod","metadata":{"name":"web-1","namespace":"prod"},"spec":{"nodeName":"node-1","containers":[{"name":"web"}]},"status":{"phase":"Running","podIP":"10.1.0.5","containerStatuses":[{"ready":true,"restartCount":0,"state":{}}]}},
				{"kind":"Pod","metadata":{"name":"crash-1","namespace":"prod"},"spec":{"nodeName":"node-2","containers":[{"name":"app"}]},"status":{"phase":"Running","containerStatuses":[{"ready":false,"restartCount":5,"state":{"waiting":{"reason":"CrashLoopBackOff"}}}]}},
				{"kind":"Pod","metadata":{"name":"pending-1","namespace":"default"},"spec":{"containers":[{"name":"job"}]},"status":{"phase":"Pending","reason":"Unschedulable"}},
				{"kind":"Pod","metadata":{"name":"done-1","namespace":"default"},"spec":{"containers":[{"name":"job"}]},"status":{"phase":"Succeeded","containerStatuses":[{"ready":false,"restartCount":0,"state":{"terminated":{"reason":"Completed","exitCode":0}}}]}},
				{"kind":"Deployment","metadata":{"name":"web","namespace":"prod"},"spec":{"replicas":2},"status":{"readyReplicas":2,"availableReplicas":2,"updatedReplicas":2}},
				{"kind":"Deployment","metadata":{"name":"api","namespace":"prod"},"spec":{"replicas":3},"status":{"readyReplicas":1,"availableReplicas":1,"unavailableReplicas":2}},
				{"kind":"DaemonSet","metadata":{"name":"agent","namespace":"kube-system"},"status":{"desiredNumberScheduled":2,"numberReady":2,"numberAvailable":2}},
				{"kind":"Job","metadata":{"name":"migrate","namespace":"prod"},"spec":{"completions":1},"status":{"succeeded":1}},
				{"kind":"Service","metadata":{"name":"web","namespace":"prod"},"spec":{"type":"ClusterIP","clusterIP":"10.96.0.10","ports":[{"port":80,"protocol":"TCP"}]}},
				{"kind":"Service","metadata":{"name":"web-lb","namespace":"prod"},"spec":{"type":"LoadBalancer","clusterIP":"10.96.0.11"}},
				{"kind":"Ingress","metadata":{"name":"web","namespace":"prod"},"spec":{"rules":[{"host":"web.example.com"}]}}
			]}`)
		case len(args) >= 2 && args[0] == "get" && args[1] == "events":
			return ok(`{"kind":"List","items":[
				{"metadata":{"name":"e1","namespace":"prod"},"involvedObject":{"kind":"Pod","name":"crash-1"},"reason":"BackOff","message":"Back-off restarting failed container","count":7,"type":"Warning","lastTimestamp":"2026-12-19T11:55:00Z"},
				{"metadata":{"name":"e2","namespace":"prod"},"involvedObject":{"kind":"Pod","name":"web-1"},"reason":"Normal","message":"ignored","type":"Normal","lastTimestamp":"2026-12-19T11:59:00Z"}
			]}`)
		case len(args) >= 1 && args[0] == "version":
			return ok(`{"serverVersion":{"gitVersion":"v1.30.1"}}`)
		}
		return fail(1, "unexpected kubectl "+strings.Join(args, " "))
	})
	ov, err := env.svc.Overview(context.Background(), "prod")
	if err != nil {
		t.Fatal(err)
	}
	if ov.Cluster != "prod" || ov.Source != "kubeconfig" || ov.Version != "v1.30.1" {
		t.Fatalf("overview = %+v", ov)
	}
	if ov.Nodes.Total != 2 || ov.Nodes.Ready != 1 || ov.Nodes.NotReady != 1 {
		t.Fatalf("nodes = %+v", ov.Nodes)
	}
	if ov.NodeList[0].Name != "node-1" || ov.NodeList[0].CPU != "4" || len(ov.NodeList[0].Roles) != 1 {
		t.Fatalf("node-1 = %+v", ov.NodeList[0])
	}
	if ov.Pods.Total != 4 || ov.Pods.Running != 2 || ov.Pods.Pending != 1 || ov.Pods.Succeeded != 1 || ov.Pods.Restarts != 5 {
		t.Fatalf("pods = %+v", ov.Pods)
	}
	if ov.WorkloadsTotal != 4 || len(ov.Workloads) != 4 {
		t.Fatalf("workloads = %+v", ov.Workloads)
	}
	if ov.WorkloadCounts["healthy"] != 2 || ov.WorkloadCounts["progressing"] != 1 || ov.WorkloadCounts["complete"] != 1 {
		t.Fatalf("workload counts = %+v", ov.WorkloadCounts)
	}
	statuses := map[string]string{}
	for _, w := range ov.Workloads {
		statuses[w.Name] = w.Status
	}
	if statuses["web"] != "healthy" || statuses["api"] != "progressing" || statuses["agent"] != "healthy" || statuses["migrate"] != "complete" {
		t.Fatalf("workload statuses = %+v", statuses)
	}
	if ov.Services != 2 || ov.Ingresses != 1 {
		t.Fatalf("services=%d ingresses=%d", ov.Services, ov.Ingresses)
	}
	if len(ov.Problems) != 2 || ov.ProblemsTotal != 2 {
		t.Fatalf("problems = %+v", ov.Problems)
	}
	if ov.Problems[0].Name != "crash-1" || ov.Problems[0].Reason != "CrashLoopBackOff" || ov.Problems[0].Restarts != 5 {
		t.Fatalf("first problem = %+v", ov.Problems[0])
	}
	if len(ov.Warnings) != 1 || ov.Warnings[0].Reason != "BackOff" || ov.Warnings[0].Count != 7 {
		t.Fatalf("warnings = %+v", ov.Warnings)
	}
	var prodNS NamespaceSummary
	for _, ns := range ov.Namespaces {
		if ns.Name == "prod" {
			prodNS = ns
		}
	}
	if prodNS.Pods != 2 || prodNS.Workloads != 3 || prodNS.Issues != 1 || prodNS.Status != "Active" {
		t.Fatalf("prod namespace = %+v", prodNS)
	}
	if len(ov.Errors) != 0 {
		t.Fatalf("errors = %+v", ov.Errors)
	}
	// The kubectl call names the target kubeconfig and context before the
	// subcommand.
	cmd, found := env.run.find(func(c Command) bool {
		return c.Name == "kubectl" && strings.Contains(strings.Join(c.Args, " "), "nodes,namespaces")
	})
	if !found || len(cmd.Args) < 5 || cmd.Args[0] != "--kubeconfig" || cmd.Args[2] != "--context" || cmd.Args[4] != "get" {
		t.Fatalf("kubectl args = %+v", cmd.Args)
	}
}

func TestOverviewPartialFailureKeepsOtherData(t *testing.T) {
	env := localCluster(t, func(cmd Command) (RunResult, error) {
		args := kubectlArgs(cmd)
		switch {
		case len(args) >= 2 && args[0] == "get" && args[1] == "nodes,namespaces":
			return ok(`{"kind":"List","items":[{"kind":"Node","metadata":{"name":"n1"},"status":{"conditions":[{"type":"Ready","status":"True"}]}}]}`)
		case len(args) >= 2 && args[0] == "get" && strings.HasPrefix(args[1], "pods,deployments"):
			return ok(`{"kind":"List","items":[{"kind":"Pod","metadata":{"name":"p1","namespace":"default"},"status":{"phase":"Running","containerStatuses":[{"ready":true,"state":{}}]}}]}`)
		case len(args) >= 2 && args[0] == "get" && args[1] == "events":
			return fail(1, "Forbidden: events")
		case len(args) >= 1 && args[0] == "version":
			return fail(1, "connection refused")
		}
		return fail(1, "unexpected")
	})
	ov, err := env.svc.Overview(context.Background(), "prod")
	if err != nil {
		t.Fatal(err)
	}
	if ov.Pods.Total != 1 || ov.Nodes.Total != 1 {
		t.Fatalf("overview lost data: %+v", ov)
	}
	if !strings.Contains(ov.Errors["events"], "Forbidden") || !strings.Contains(ov.Errors["version"], "connection refused") {
		t.Fatalf("errors = %+v", ov.Errors)
	}
}

func TestOverviewFailsWhenClusterUnreachable(t *testing.T) {
	env := localCluster(t, func(cmd Command) (RunResult, error) {
		args := kubectlArgs(cmd)
		if len(args) >= 1 && args[0] == "version" {
			return fail(1, "connection refused")
		}
		return fail(1, "The connection to the server was refused")
	})
	_, err := env.svc.Overview(context.Background(), "prod")
	if err == nil || !strings.Contains(err.Error(), "connection to the server was refused") {
		t.Fatalf("err = %v", err)
	}
}

func TestResourcesRowsAndTruncation(t *testing.T) {
	env := localCluster(t, func(cmd Command) (RunResult, error) {
		args := kubectlArgs(cmd)
		if len(args) >= 2 && args[0] == "get" && args[1] == "pods" {
			return ok(`{"kind":"List","items":[
				{"kind":"Pod","metadata":{"name":"web","namespace":"prod","creationTimestamp":"2026-12-19T10:00:00Z"},"spec":{"nodeName":"n1","containers":[{"name":"web"}]},"status":{"phase":"Running","podIP":"10.1.0.2","containerStatuses":[{"ready":true,"restartCount":2,"state":{}}]}},
				{"kind":"Pod","metadata":{"name":"bad","namespace":"prod"},"spec":{"containers":[{"name":"web"}]},"status":{"phase":"Pending"}}
			]}`)
		}
		if len(args) >= 2 && args[0] == "get" && args[1] == "deployments" {
			return ok(`{"kind":"List","items":[{"kind":"Deployment","metadata":{"name":"web","namespace":"prod"},"spec":{"replicas":2},"status":{"readyReplicas":1,"availableReplicas":1,"unavailableReplicas":1,"updatedReplicas":2}}]}`)
		}
		if len(args) >= 2 && args[0] == "get" && args[1] == "cronjobs" {
			return ok(`{"kind":"List","items":[{"kind":"CronJob","metadata":{"name":"nightly","namespace":"prod"},"spec":{"schedule":"0 2 * * *","suspend":true}}]}`)
		}
		return fail(1, "unexpected "+strings.Join(args, " "))
	})
	list, err := env.svc.Resources(context.Background(), "prod", "pods", "", true)
	if err != nil {
		t.Fatal(err)
	}
	if list.Total != 2 || len(list.Rows) != 2 || !list.AllNamespaces || list.Resource != "pods" {
		t.Fatalf("list = %+v", list)
	}
	if list.Rows[0].Name != "bad" || list.Rows[0].Status != "Pending" || list.Rows[0].Tone != "warn" {
		t.Fatalf("bad row = %+v", list.Rows[0])
	}
	if list.Rows[1].Name != "web" || list.Rows[1].Tone != "ok" || !strings.Contains(list.Rows[1].Detail, "2 restarts") {
		t.Fatalf("web row = %+v", list.Rows[1])
	}
	// -A was passed for all namespaces.
	cmd, _ := env.run.find(func(c Command) bool {
		return c.Name == "kubectl" && strings.Contains(strings.Join(c.Args, " "), "get pods")
	})
	if !strings.Contains(strings.Join(cmd.Args, " "), "-A") {
		t.Fatalf("args = %+v, want -A", cmd.Args)
	}

	dep, err := env.svc.Resources(context.Background(), "prod", "deployments", "prod", false)
	if err != nil {
		t.Fatal(err)
	}
	if len(dep.Rows) != 1 || dep.Rows[0].Status != "1/2 ready" || dep.Rows[0].Tone != "warn" || !strings.Contains(dep.Rows[0].Detail, "unavailable 1") {
		t.Fatalf("deployment row = %+v", dep.Rows)
	}
	cj, err := env.svc.Resources(context.Background(), "prod", "cronjobs", "prod", false)
	if err != nil {
		t.Fatal(err)
	}
	if len(cj.Rows) != 1 || cj.Rows[0].Status != "Suspended" || !strings.Contains(cj.Rows[0].Detail, "0 2 * * *") {
		t.Fatalf("cronjob row = %+v", cj.Rows)
	}
}

func TestResourcesTruncatesLargeLists(t *testing.T) {
	var items []string
	for i := 0; i < maxListRows+5; i++ {
		items = append(items, fmt.Sprintf(`{"kind":"Pod","metadata":{"name":"p-%04d","namespace":"default"},"status":{"phase":"Running","containerStatuses":[{"ready":true,"state":{}}]}}`, i))
	}
	env := localCluster(t, func(cmd Command) (RunResult, error) {
		return ok(`{"kind":"List","items":[` + strings.Join(items, ",") + `]}`)
	})
	list, err := env.svc.Resources(context.Background(), "prod", "pods", "default", false)
	if err != nil {
		t.Fatal(err)
	}
	if list.Total != maxListRows+5 || len(list.Rows) != maxListRows || !list.Truncated {
		t.Fatalf("total=%d rows=%d truncated=%v", list.Total, len(list.Rows), list.Truncated)
	}
}

func TestResourceYAMLAndSecretRedaction(t *testing.T) {
	env := localCluster(t, func(cmd Command) (RunResult, error) {
		args := kubectlArgs(cmd)
		switch {
		case len(args) >= 4 && args[0] == "get" && args[1] == "pods":
			return ok("apiVersion: v1\nkind: Pod\nmetadata:\n  name: web\n  namespace: prod\n")
		case len(args) >= 4 && args[0] == "get" && args[1] == "secrets":
			return ok(`{"kind":"Secret","apiVersion":"v1","metadata":{"name":"db","namespace":"prod"},"type":"Opaque","data":{"password":"c2VjcmV0LXZhbHVl"}}`)
		}
		return fail(1, "unexpected "+strings.Join(args, " "))
	})
	pod, err := env.svc.ResourceYAML(context.Background(), "prod", "pods", "web", "prod")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(pod.YAML, "kind: Pod") || pod.Name != "web" || pod.Namespace != "prod" {
		t.Fatalf("pod yaml = %+v", pod)
	}
	cmd, _ := env.run.find(func(c Command) bool {
		return c.Name == "kubectl" && strings.Contains(strings.Join(c.Args, " "), "get pods web")
	})
	if !containsAll(cmd.Args, "-n", "prod", "-o", "yaml") {
		t.Fatalf("pod args = %+v", cmd.Args)
	}
	secret, err := env.svc.ResourceYAML(context.Background(), "prod", "secrets", "db", "prod")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(secret.YAML, "c2VjcmV0LXZhbHVl") || !strings.Contains(secret.YAML, "<redacted>") {
		t.Fatalf("secret yaml not redacted:\n%s", secret.YAML)
	}
	// Listing secrets uses -o json and redacts values in the rows too.
	env.run.fn = func(_ context.Context, cmd Command) (RunResult, error) {
		return ok(`{"kind":"List","items":[{"kind":"Secret","metadata":{"name":"db","namespace":"prod"},"type":"Opaque","data":{"password":"c2VjcmV0LXZhbHVl"}}]}`)
	}
	secs, err := env.svc.Resources(context.Background(), "prod", "secrets", "prod", false)
	if err != nil {
		t.Fatal(err)
	}
	if len(secs.Rows) != 1 || !strings.Contains(secs.Rows[0].Detail, "redacted") || strings.Contains(fmt.Sprint(secs), "c2VjcmV0") {
		t.Fatalf("secret rows = %+v", secs.Rows)
	}
}

func TestResourceInputValidation(t *testing.T) {
	env := localCluster(t, func(_ Command) (RunResult, error) { return fail(1, "should not run") })
	cases := []struct {
		name string
		fn   func() error
	}{
		{"bad resource", func() error {
			_, err := env.svc.Resources(context.Background(), "prod", "Bad Resource", "", true)
			return err
		}},
		{"dash resource", func() error { _, err := env.svc.Resources(context.Background(), "prod", "-all", "", true); return err }},
		{"bad namespace", func() error {
			_, err := env.svc.Resources(context.Background(), "prod", "pods", "Bad_NS", false)
			return err
		}},
		{"bad object", func() error {
			_, err := env.svc.ResourceYAML(context.Background(), "prod", "pods", "../x", "prod")
			return err
		}},
		{"empty object", func() error {
			_, err := env.svc.ResourceYAML(context.Background(), "prod", "pods", "", "prod")
			return err
		}},
		{"unknown cluster", func() error { _, err := env.svc.Resources(context.Background(), "nope", "pods", "", true); return err }},
	}
	for _, tc := range cases {
		if err := tc.fn(); err == nil {
			t.Errorf("%s: expected error", tc.name)
		}
	}
}

func TestLogsPassesNamespaceContainerAndTail(t *testing.T) {
	env := localCluster(t, func(cmd Command) (RunResult, error) {
		args := kubectlArgs(cmd)
		if len(args) >= 2 && args[0] == "logs" && args[1] == "web-1" {
			return ok("line one\nline two\n")
		}
		return fail(1, "unexpected "+strings.Join(args, " "))
	})
	view, err := env.svc.Logs(context.Background(), "prod", "web-1", "prod", "app", 100)
	if err != nil {
		t.Fatal(err)
	}
	if view.Logs != "line one\nline two\n" {
		t.Fatalf("logs = %q", view.Logs)
	}
	cmd, _ := env.run.find(func(c Command) bool { return c.Name == "kubectl" })
	if !containsAll(cmd.Args, "logs", "web-1", "-n", "prod", "-c", "app", "--tail=100") {
		t.Fatalf("logs args = %+v", cmd.Args)
	}
	// Default tail and clamping.
	env.run.fn = func(_ context.Context, cmd Command) (RunResult, error) {
		args := kubectlArgs(cmd)
		if !strings.Contains(strings.Join(args, " "), "--tail=5000") {
			t.Errorf("tail args = %v", args)
		}
		return ok("ok")
	}
	if _, err := env.svc.Logs(context.Background(), "prod", "web-1", "", "", 99999); err != nil {
		t.Fatal(err)
	}
	// kubectl's error surfaces.
	env.run.fn = func(_ context.Context, _ Command) (RunResult, error) {
		return fail(1, `Error from server (BadRequest): container "x" is not valid`)
	}
	if _, err := env.svc.Logs(context.Background(), "prod", "web-1", "prod", "x", 10); err == nil || !strings.Contains(err.Error(), "not valid") {
		t.Fatalf("logs error = %v", err)
	}
	env.run.fn = func(_ context.Context, _ Command) (RunResult, error) {
		return ok("partial output")
	}
	if _, err := env.svc.Logs(context.Background(), "prod", "bad name", "", "", 10); err == nil {
		t.Fatal("expected invalid pod error")
	}
}

func TestSplitCommand(t *testing.T) {
	cases := []struct {
		in   string
		want []string
		bad  bool
	}{
		{in: `get pods -A -o wide`, want: []string{"get", "pods", "-A", "-o", "wide"}},
		{in: `get pods -l "app=web,env=prod"`, want: []string{"get", "pods", "-l", "app=web,env=prod"}},
		{in: `get pods -l 'app=web'`, want: []string{"get", "pods", "-l", "app=web"}},
		{in: `logs web --since=10m\ ago`, want: []string{"logs", "web", "--since=10m ago"}},
		{in: `  get   pods  `, want: []string{"get", "pods"}},
		{in: `get "unterminated`, bad: true},
		{in: `get trailing\`, bad: true},
		{in: ``, want: nil},
	}
	for _, tc := range cases {
		got, err := SplitCommand(tc.in)
		if tc.bad {
			if err == nil {
				t.Errorf("%q: expected error, got %v", tc.in, got)
			}
			continue
		}
		if err != nil {
			t.Errorf("%q: %v", tc.in, err)
			continue
		}
		if strings.Join(got, "|") != strings.Join(tc.want, "|") {
			t.Errorf("%q = %v, want %v", tc.in, got, tc.want)
		}
	}
}

func TestValidateKubectlArgs(t *testing.T) {
	if err := validateKubectlArgs([]string{"get", "pods", "-A", "-o", "wide"}); err != nil {
		t.Fatalf("get rejected: %v", err)
	}
	if err := validateKubectlArgs([]string{"apply", "-f", "deploy.yaml"}); err != nil {
		t.Fatalf("apply rejected: %v", err)
	}
	for _, bad := range [][]string{
		{},
		{"--context", "other", "get", "pods"},
		{"config", "view"},
		{"plugin", "list"},
		{"foo"},
		{"get", "pods", "--kubeconfig=/tmp/x"},
		{"get", "pods", "--context", "other"},
		{"get", "pods", "--server=https://evil"},
		{"get", "pods", "-s", "https://evil"},
		{"get", "pods", "--user", "someone"},
	} {
		if err := validateKubectlArgs(bad); err == nil {
			t.Errorf("%v: expected rejection", bad)
		}
	}
}

func TestKubectlRunsAndCombinesOutput(t *testing.T) {
	env := localCluster(t, func(cmd Command) (RunResult, error) {
		args := kubectlArgs(cmd)
		if len(args) > 0 && args[0] == "get" {
			return RunResult{Stdout: []byte("NAME  READY\nweb   1/1\n"), Stderr: "warning: deprecated API\n", ExitCode: 0}, nil
		}
		if len(args) > 0 && args[0] == "delete" {
			return RunResult{Stderr: "Error from server (NotFound): pods \"x\" not found", ExitCode: 1}, nil
		}
		if len(args) > 0 && args[0] == "version" {
			return RunResult{}, context.DeadlineExceeded
		}
		return fail(1, "unexpected")
	})
	view, err := env.svc.Kubectl(context.Background(), "prod", `kubectl get pods -A`, 0)
	if err != nil {
		t.Fatal(err)
	}
	if view.ExitCode != 0 || !strings.Contains(view.Output, "NAME  READY") || !strings.Contains(view.Output, "deprecated") {
		t.Fatalf("view = %+v", view)
	}
	cmd, _ := env.run.find(func(c Command) bool { return c.Name == "kubectl" })
	if !containsAll(cmd.Args, "--kubeconfig", "--context", "prod", "get", "pods", "-A") {
		t.Fatalf("args = %+v", cmd.Args)
	}
	// A failing command is still a result with its exit code.
	view, err = env.svc.Kubectl(context.Background(), "prod", "delete pod x", 0)
	if err != nil {
		t.Fatal(err)
	}
	if view.ExitCode != 1 || !strings.Contains(view.Output, "NotFound") {
		t.Fatalf("failed view = %+v", view)
	}
	// Validation failures never reach kubectl.
	if _, err := env.svc.Kubectl(context.Background(), "prod", "config view", 0); err == nil {
		t.Fatal("config verb should be rejected")
	}
	before := len(env.run.all())
	if _, err := env.svc.Kubectl(context.Background(), "prod", "get pods --kubeconfig /other", 0); err == nil {
		t.Fatal("kubeconfig override should be rejected")
	}
	if len(env.run.all()) != before {
		t.Fatal("rejected command reached kubectl")
	}
	view, err = env.svc.Kubectl(context.Background(), "prod", "version", 5*time.Second)
	if err != nil || !view.TimedOut || view.ExitCode != -1 {
		t.Fatalf("timeout view = %+v, err = %v; want timed out with exit -1", view, err)
	}
}

func containsAll(haystack []string, needles ...string) bool {
	for _, n := range needles {
		found := false
		for _, h := range haystack {
			if h == n || strings.Contains(h, n) {
				found = true
				break
			}
		}
		if !found {
			return false
		}
	}
	return true
}

func TestContextClusterDigest(t *testing.T) {
	env := newTestEnv(t)
	env.userKubeconfig(userKubeconfigWithProdA)
	installTeleportFake(t, env, "-R", teleportListAllJSON)
	env.run.fn = func(_ context.Context, cmd Command) (RunResult, error) {
		if cmd.Name == "tsh" {
			if cmd.Args[0] == "status" {
				return ok(teleportStatusOK)
			}
			return ok(teleportListAllJSON)
		}
		args := kubectlArgs(cmd)
		switch {
		case len(args) >= 2 && args[1] == "nodes,namespaces":
			return ok(`{"kind":"List","items":[
				{"kind":"Node","metadata":{"name":"node-1"},"status":{"conditions":[{"type":"Ready","status":"True"}],"capacity":{"cpu":"4","memory":"16Gi"}}},
				{"kind":"Namespace","metadata":{"name":"payments"},"status":{"phase":"Active"}}
			]}`)
		case len(args) >= 2 && strings.HasPrefix(args[1], "pods,deployments"):
			return ok(`{"kind":"List","items":[
				{"kind":"Pod","metadata":{"name":"api-1","namespace":"payments"},"spec":{"containers":[{"name":"api"}]},"status":{"phase":"Running","containerStatuses":[{"ready":true,"state":{}}]}},
				{"kind":"Pod","metadata":{"name":"api-2","namespace":"payments"},"spec":{"containers":[{"name":"api"}]},"status":{"phase":"CrashLoopBackOff"}},
				{"kind":"Deployment","metadata":{"name":"api","namespace":"payments"},"spec":{"replicas":2},"status":{"readyReplicas":1,"availableReplicas":1}}
			]}`)
		case len(args) >= 2 && args[1] == "events":
			return ok(`{"kind":"List","items":[{"metadata":{"name":"e","namespace":"payments"},"involvedObject":{"kind":"Pod","name":"api-2"},"reason":"BackOff","message":"restarting failed container","type":"Warning","lastTimestamp":"2026-12-19T11:00:00Z"}]}`)
		case len(args) >= 1 && args[0] == "version":
			return ok(`{"serverVersion":{"gitVersion":"v1.30.1"}}`)
		}
		return fail(1, "unexpected "+strings.Join(args, " "))
	}
	view, err := env.svc.Context(context.Background(), ContextRequest{Cluster: "prod-a"})
	if err != nil {
		t.Fatal(err)
	}
	if view.Cluster != "prod-a" || view.Title != "Cluster prod-a" {
		t.Fatalf("view = %+v", view)
	}
	for _, want := range []string{
		"# Cluster context: prod-a",
		"Teleport cluster: acme",
		"Teleport proxy: teleport.example.com:443",
		"Labels: env=prod, region=us-east",
		"Kubernetes version: v1.30.1",
		"Nodes: 1/1 ready",
		"Deployment payments/api: 1/2 ready (progressing)",
		"payments/api-2: CrashLoopBackOff",
		"BackOff",
		`"$AT_TOOL" tool cluster overview --cluster <name>`,
		"tool cluster kubectl",
	} {
		if !strings.Contains(view.Text, want) {
			t.Errorf("digest missing %q:\n%s", want, view.Text)
		}
	}
	// Resource list digest.
	env.run.fn = func(_ context.Context, cmd Command) (RunResult, error) {
		args := kubectlArgs(cmd)
		if len(args) >= 2 && args[0] == "get" && args[1] == "pods" {
			return ok(`{"kind":"List","items":[{"kind":"Pod","metadata":{"name":"api-1","namespace":"payments"},"status":{"phase":"Running","containerStatuses":[{"ready":true,"state":{}}]}}]}`)
		}
		// tsh status/list for the refresh on unknown cache? Not needed: cached inventory reused.
		return fail(1, "unexpected "+strings.Join(args, " "))
	}
	listView, err := env.svc.Context(context.Background(), ContextRequest{Cluster: "prod-a", Resource: "pods", Namespace: "payments"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(listView.Text, "pods in namespace payments") || !strings.Contains(listView.Text, "api-1") {
		t.Fatalf("resource digest:\n%s", listView.Text)
	}
	// Object digest includes YAML and pod log tail.
	env.run.fn = func(_ context.Context, cmd Command) (RunResult, error) {
		args := kubectlArgs(cmd)
		switch {
		case len(args) >= 3 && args[0] == "get" && args[1] == "pods" && args[2] == "api-1":
			return ok("apiVersion: v1\nkind: Pod\nmetadata:\n  name: api-1\n  namespace: payments\n")
		case len(args) >= 2 && args[0] == "logs":
			return ok("starting server on :8080\n")
		}
		return fail(1, "unexpected "+strings.Join(args, " "))
	}
	objView, err := env.svc.Context(context.Background(), ContextRequest{Cluster: "prod-a", Resource: "pods", Name: "api-1", Namespace: "payments"})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"pods payments/api-1 in prod-a", "kind: Pod", "Recent logs", "starting server on :8080"} {
		if !strings.Contains(objView.Text, want) {
			t.Errorf("object digest missing %q:\n%s", want, objView.Text)
		}
	}
	// Context validation.
	if _, err := env.svc.Context(context.Background(), ContextRequest{Name: "api-1"}); err == nil {
		t.Fatal("expected cluster required error")
	}
	if _, err := env.svc.Context(context.Background(), ContextRequest{Cluster: "prod-a", Name: "api-1"}); err == nil {
		t.Fatal("expected resource required error")
	}
}

func TestParseKubeLSUnexpectedShape(t *testing.T) {
	if _, err := parseKubeLS([]byte(`[{"unexpected":true}]`), "", ""); err == nil {
		t.Fatal("expected error for unknown shape")
	}
	if list, err := parseKubeLS([]byte(`[]`), "", ""); err != nil || len(list) != 0 {
		t.Fatalf("empty list = %v, %v", list, err)
	}
}

func TestOverviewWarningsSortedByTime(t *testing.T) {
	env := localCluster(t, func(cmd Command) (RunResult, error) {
		args := kubectlArgs(cmd)
		switch {
		case len(args) >= 2 && args[1] == "nodes,namespaces":
			return ok(`{"items":[]}`)
		case len(args) >= 2 && strings.HasPrefix(args[1], "pods,deployments"):
			return ok(`{"items":[]}`)
		case len(args) >= 2 && args[1] == "events":
			return ok(`{"items":[
				{"involvedObject":{"kind":"Pod","name":"old"},"reason":"Old","message":"earlier","type":"Warning","lastTimestamp":"2026-12-19T10:00:00Z"},
				{"involvedObject":{"kind":"Pod","name":"new"},"reason":"New","message":"later","type":"Warning","lastTimestamp":"2026-12-19T11:00:00Z"}
			]}`)
		case len(args) >= 1 && args[0] == "version":
			return ok(`{}`)
		}
		return fail(1, "unexpected")
	})
	ov, err := env.svc.Overview(context.Background(), "prod")
	if err != nil {
		t.Fatal(err)
	}
	if len(ov.Warnings) != 2 || ov.Warnings[0].Reason != "New" {
		t.Fatalf("warnings = %+v", ov.Warnings)
	}
}

func TestDescribeUsesTarget(t *testing.T) {
	env := localCluster(t, func(cmd Command) (RunResult, error) {
		args := kubectlArgs(cmd)
		if args[0] == "describe" {
			return ok("Name: web\nNamespace: prod\n")
		}
		return fail(1, "unexpected")
	})
	out, err := env.svc.Describe(context.Background(), "prod", "deployments", "web", "prod")
	if err != nil || !strings.Contains(out, "Name: web") {
		t.Fatalf("describe = %q, %v", out, err)
	}
}

func TestUnreachableClusterHint(t *testing.T) {
	env := newTestEnv(t)
	env.userKubeconfig(`apiVersion: v1
kind: Config
clusters: []
contexts: []
`)
	installTeleportFake(t, env, "-R", teleportListAllJSON)
	_, err := env.svc.Overview(context.Background(), "prod-b")
	if err == nil || !strings.Contains(err.Error(), "tsh kube login prod-b") {
		t.Fatalf("err = %v, want login hint", err)
	}
}
