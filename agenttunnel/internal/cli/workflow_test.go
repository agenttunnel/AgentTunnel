package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/agenttunnel/agenttunnel-go/internal/contracts"
	"github.com/agenttunnel/agenttunnel-go/internal/workflow"
)

// fakeWorkflows is a minimal workflow RPC daemon: it serves the workflow.*
// methods from memory, answers project.list, and — the part that drives the
// follow tests — pushes a terminal agent status for a stage thread right after
// serving its roster, so a followed stage turn ends deterministically, without
// sleeps.
type fakeWorkflows struct {
	mu       sync.Mutex
	defs     []workflow.Workflow
	runs     []*workflow.Run
	projects []projectsRow
	script   []*workflow.Run // workflow.runGet replies, in order; the last repeats
	fetched  int
	runCalls []workflowRunParams
	stops    []string
	asks     []workflowAskParams
	answer   string
}

// workflowAskParams is what the stop command sends; the ask tests assert on it.
type workflowAskParams struct {
	RunID    string `json:"runId"`
	Question string `json:"question"`
}

func (f *fakeWorkflows) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	ws, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	defer ws.CloseNow()
	for {
		_, data, err := ws.Read(r.Context())
		if err != nil {
			return
		}
		var req struct {
			ID     string          `json:"id"`
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
		}
		if json.Unmarshal(data, &req) != nil {
			continue
		}
		if reply, pushed, err := f.handle(req.Method, req.Params); err == nil {
			frame, _ := json.Marshal(map[string]any{"id": req.ID, "result": reply})
			if err := ws.Write(r.Context(), websocket.MessageText, frame); err != nil {
				return
			}
			if pushed != nil {
				for _, out := range pushed {
					if err := ws.Write(r.Context(), websocket.MessageText, out); err != nil {
						return
					}
				}
			}
		} else {
			frame, _ := json.Marshal(map[string]any{"id": req.ID, "error": map[string]any{"code": 1, "message": err.Error()}})
			if err := ws.Write(r.Context(), websocket.MessageText, frame); err != nil {
				return
			}
		}
	}
}

// handle answers one method. The second return value carries event frames to
// write after the reply: the roster push that ends a followed stage turn.
func (f *fakeWorkflows) handle(method string, params json.RawMessage) (any, [][]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	switch method {
	case "workflow.list":
		return f.defs, nil, nil
	case "workflow.runs":
		return f.runs, nil, nil
	case "workflow.run":
		var p workflowRunParams
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, nil, err
		}
		f.runCalls = append(f.runCalls, p)
		if len(f.script) == 0 {
			return nil, nil, fmt.Errorf("no scripted run")
		}
		return f.script[0], nil, nil
	case "workflow.runGet":
		var p struct {
			RunID string `json:"runId"`
		}
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, nil, err
		}
		idx := f.fetched
		if idx >= len(f.script) {
			idx = len(f.script) - 1
		}
		f.fetched++
		return f.script[idx], nil, nil
	case "workflow.ask":
		var p workflowAskParams
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, nil, err
		}
		f.asks = append(f.asks, p)
		if f.answer == "" {
			return nil, nil, fmt.Errorf("run %q was not found", p.RunID)
		}
		return map[string]any{"answer": f.answer}, nil, nil
	case "workflow.stop":
		var p struct {
			RunID string `json:"runId"`
		}
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, nil, err
		}
		f.stops = append(f.stops, p.RunID)
		for _, run := range f.runs {
			if run.ID == p.RunID {
				if run.Status == workflow.RunActive {
					run.Status = workflow.RunStopped
				}
				return run, nil, nil
			}
		}
		return nil, nil, fmt.Errorf("run %q was not found", p.RunID)
	case "project.list":
		return f.projects, nil, nil
	case "thread.subscribe":
		return nil, nil, nil
	case "thread.logs":
		return []contracts.LogEntry{}, nil, nil
	case "agents.list":
		var p struct {
			ThreadID string `json:"threadId"`
		}
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, nil, err
		}
		agentID := "agent-" + p.ThreadID
		roster := []struct {
			Agent contracts.Agent `json:"agent"`
		}{{Agent: contracts.Agent{ID: contracts.AgentID(agentID), Status: contracts.AgentRunning}}}
		// The turn this roster belongs to ends the moment the follower sees
		// it: push the terminal status right behind the reply.
		params, _ := json.Marshal(map[string]any{
			"threadId": p.ThreadID, "type": string(contracts.EvtAgentStatusChanged),
			"payload": contracts.AgentStatusChanged{AgentID: contracts.AgentID(agentID), Status: contracts.AgentSucceeded},
		})
		frame, _ := json.Marshal(map[string]any{"method": "thread.event", "params": json.RawMessage(params)})
		return roster, [][]byte{frame}, nil
	default:
		return nil, nil, fmt.Errorf("unknown method %q", method)
	}
}

// newFakeWorkflowsEnv wires a fake daemon behind an Env with separate stdout
// and stderr buffers, so a test can assert both.
func newFakeWorkflowsEnv(t *testing.T, fake *fakeWorkflows) (*Env, *bytes.Buffer, *bytes.Buffer) {
	t.Helper()
	srv := httptest.NewServer(fake)
	t.Cleanup(srv.Close)
	var out, errOut bytes.Buffer
	env := &Env{
		DaemonURL: "ws" + strings.TrimPrefix(srv.URL, "http"),
		HomeDir:   t.TempDir(),
		Out:       &out,
		Err:       &errOut,
	}
	return env, &out, &errOut
}

// swapWorkflowStdin replaces the task prompt's stdin seams and restores them
// when the test ends.
func swapWorkflowStdin(t *testing.T, terminal bool, r io.Reader) {
	t.Helper()
	oldR, oldT := workflowStdin, workflowStdinTerminal
	workflowStdin, workflowStdinTerminal = r, func() bool { return terminal }
	t.Cleanup(func() { workflowStdin, workflowStdinTerminal = oldR, oldT })
}

// twoStageDef is a workflow whose run the follow tests script: a design stage
// feeding a build stage.
func twoStageDef() workflow.Workflow {
	return workflow.Workflow{
		ID: "wf-build", Name: "Design then build",
		Nodes: []workflow.Node{
			{ID: "prompt", Key: "prompt", Kind: workflow.KindPrompt, Label: "Task", Y: 0},
			{ID: "design", Key: "design", Kind: workflow.KindDesign, Label: "Design", Y: 100},
			{ID: "build", Key: "build", Kind: workflow.KindImplement, Label: "Build", Y: 200},
		},
		Edges: []workflow.Edge{
			{From: "prompt", To: "design"},
			{From: "design", To: "build"},
		},
		UpdatedAt: time.Now().UTC(),
	}
}

// stagedRun is a script entry: each stage gets a status and, when running, its
// own stage thread.
func stagedRun(id string, runStatus workflow.RunStatus, design, build workflow.NodeStatus, designThread, buildThread string) *workflow.Run {
	def := twoStageDef()
	return &workflow.Run{
		ID: id, WorkflowID: def.ID, Def: def, ProjectID: "pr_1", Task: "ship it",
		Status: runStatus, StartedAt: time.Now().UTC(),
		Nodes: map[string]*workflow.NodeRun{
			"design": {Status: design, ThreadID: designThread, Turn: 1},
			"build":  {Status: build, ThreadID: buildThread, Turn: 1},
		},
	}
}

func TestWorkflowListTable(t *testing.T) {
	fake := &fakeWorkflows{defs: []workflow.Workflow{
		{ID: "wf-b", Name: "Bovárd", Inputs: []workflow.Input{{Name: "env"}, {Name: "branch", Default: "main"}}, UpdatedAt: time.Now().UTC()},
		{ID: "wf-a", Name: "alpha", UpdatedAt: time.Now().UTC()},
	}}
	env, out, _ := newFakeWorkflowsEnv(t, fake)

	if err := runWorkflowList(context.Background(), env, nil); err != nil {
		t.Fatalf("list: %v", err)
	}
	got := out.String()
	for _, want := range []string{"ID", "NAME", "INPUTS", "UPDATED", "wf-b", "Bovárd", "env, branch=main", "wf-a", "-"} {
		if !strings.Contains(got, want) {
			t.Fatalf("table missing %q:\n%s", want, got)
		}
	}
}

func TestWorkflowListEmptyAndJSON(t *testing.T) {
	fake := &fakeWorkflows{}
	env, out, _ := newFakeWorkflowsEnv(t, fake)
	if err := runWorkflowList(context.Background(), env, nil); err != nil {
		t.Fatalf("empty list: %v", err)
	}
	if !strings.Contains(out.String(), "no workflows saved yet") {
		t.Fatalf("empty output = %q", out.String())
	}

	var empty bytes.Buffer
	envJSON, _, _ := newFakeWorkflowsEnv(t, &fakeWorkflows{})
	envJSON.JSON, envJSON.Out = true, &empty
	if err := runWorkflowList(context.Background(), envJSON, nil); err != nil {
		t.Fatalf("json list: %v", err)
	}
	if strings.TrimSpace(empty.String()) != "[]" {
		t.Fatalf("json = %q, want an empty array", empty.String())
	}
}

func TestWorkflowRunsTableAndFilter(t *testing.T) {
	defA := twoStageDef()
	defB := workflow.Workflow{ID: "wf-review", Name: "Review only"}
	mk := func(id string, def workflow.Workflow, status workflow.RunStatus, node workflow.NodeStatus) *workflow.Run {
		return &workflow.Run{
			ID: id, WorkflowID: def.ID, Def: def, Task: "first line\nsecond line",
			Status: status, StartedAt: time.Now().UTC(),
			Nodes: map[string]*workflow.NodeRun{"design": {Status: node, ThreadID: "th_" + id}},
		}
	}
	fake := &fakeWorkflows{runs: []*workflow.Run{
		mk("run-active", defA, workflow.RunActive, workflow.StatusRunning),
		mk("run-failed", defA, workflow.RunActive, workflow.StatusFailed),
		mk("run-done", defB, workflow.RunDone, workflow.StatusDone),
	}}
	env, out, _ := newFakeWorkflowsEnv(t, fake)

	if err := runWorkflowRuns(context.Background(), env, nil); err != nil {
		t.Fatalf("runs: %v", err)
	}
	got := out.String()
	for _, want := range []string{"RUN", "WORKFLOW", "STATUS", "STARTED", "TASK", "run-active", "running", "run-failed", "failed", "run-done", "done", "first line"} {
		if !strings.Contains(got, want) {
			t.Fatalf("table missing %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "second line") {
		t.Fatalf("task not clipped to its first line:\n%s", got)
	}

	// Filter by name, case-insensitive.
	var filtered bytes.Buffer
	envF, _, _ := newFakeWorkflowsEnv(t, fake)
	envF.Out = &filtered
	if err := runWorkflowRuns(context.Background(), envF, []string{"design then BUILD"}); err != nil {
		t.Fatalf("runs by name: %v", err)
	}
	if !strings.Contains(filtered.String(), "run-active") || !strings.Contains(filtered.String(), "run-failed") {
		t.Fatalf("filtered table:\n%s", filtered.String())
	}
	if strings.Contains(filtered.String(), "run-done") {
		t.Fatalf("filter leaked another workflow's run:\n%s", filtered.String())
	}

	// Filter by a unique workflow id prefix.
	var prefixed bytes.Buffer
	envP, _, _ := newFakeWorkflowsEnv(t, fake)
	envP.Out = &prefixed
	if err := runWorkflowRuns(context.Background(), envP, []string{"wf-review"}); err != nil {
		t.Fatalf("runs by id: %v", err)
	}
	if !strings.Contains(prefixed.String(), "run-done") || strings.Contains(prefixed.String(), "run-active") {
		t.Fatalf("id-filtered table:\n%s", prefixed.String())
	}

	// An unknown workflow is an error, not an empty table.
	envU, _, _ := newFakeWorkflowsEnv(t, fake)
	if err := runWorkflowRuns(context.Background(), envU, []string{"no such workflow"}); err == nil {
		t.Fatal("expected an error for an unknown workflow")
	}
}

func TestWorkflowRunStatusLabel(t *testing.T) {
	def := twoStageDef()
	mk := func(run workflow.RunStatus, design, build workflow.NodeStatus) *workflow.Run {
		return &workflow.Run{Status: run, Def: def, Nodes: map[string]*workflow.NodeRun{
			"design": {Status: design}, "build": {Status: build},
		}}
	}
	cases := []struct {
		run  *workflow.Run
		want string
	}{
		{mk(workflow.RunDone, workflow.StatusDone, workflow.StatusDone), "done"},
		{mk(workflow.RunStopped, workflow.StatusDone, workflow.StatusSkipped), "stopped"},
		{mk(workflow.RunActive, workflow.StatusDone, workflow.StatusRunning), "running"},
		{mk(workflow.RunActive, workflow.StatusRunning, workflow.StatusPending), "running"},
		{mk(workflow.RunActive, workflow.StatusFailed, workflow.StatusDone), "failed"},
		{mk(workflow.RunActive, workflow.StatusDone, workflow.StatusWaiting), "waiting"},
		{mk(workflow.RunActive, workflow.StatusDone, workflow.StatusSkipped), "starting"},
	}
	for _, tc := range cases {
		if got := workflowRunStatusLabel(tc.run); got != tc.want {
			t.Fatalf("label(%s/%s+%s) = %q, want %q", tc.run.Status, tc.run.Nodes["design"].Status, tc.run.Nodes["build"].Status, got, tc.want)
		}
	}
}

func TestWorkflowStopByPrefixAndAlreadyFinished(t *testing.T) {
	fake := &fakeWorkflows{runs: []*workflow.Run{
		stagedRun("run-aaa111", workflow.RunActive, workflow.StatusRunning, workflow.StatusPending, "th_1", ""),
		stagedRun("run-bbb222", workflow.RunDone, workflow.StatusDone, workflow.StatusDone, "", ""),
	}}
	env, out, _ := newFakeWorkflowsEnv(t, fake)

	// A unique id prefix resolves.
	if err := runWorkflowStop(context.Background(), env, []string{"run-aaa"}); err != nil {
		t.Fatalf("stop: %v", err)
	}
	if !strings.Contains(out.String(), "stopped run run-aaa111") {
		t.Fatalf("output = %q", out.String())
	}
	if len(fake.stops) != 1 || fake.stops[0] != "run-aaa111" {
		t.Fatalf("stops = %v", fake.stops)
	}

	// A finished run reports its real status instead of claiming a stop.
	var done bytes.Buffer
	env2, _, _ := newFakeWorkflowsEnv(t, fake)
	env2.Out = &done
	if err := runWorkflowStop(context.Background(), env2, []string{"run-bbb222"}); err != nil {
		t.Fatalf("stop finished: %v", err)
	}
	if !strings.Contains(done.String(), "already done") {
		t.Fatalf("output = %q", done.String())
	}

	env3, _, _ := newFakeWorkflowsEnv(t, fake)
	if err := runWorkflowStop(context.Background(), env3, []string{"run-zzz"}); err == nil {
		t.Fatal("expected an error for an unknown run")
	}
}

func TestWorkflowAskResolvesRunAndPrintsAnswer(t *testing.T) {
	fake := &fakeWorkflows{runs: []*workflow.Run{
		stagedRun("run-aaa111", workflow.RunActive, workflow.StatusRunning, workflow.StatusPending, "th_1", ""),
	}, answer: "the build is halfway through the lexer"}
	env, out, _ := newFakeWorkflowsEnv(t, fake)

	// Args join into one question; a unique id prefix resolves the run.
	if err := runWorkflowAsk(context.Background(), env, []string{"run-aaa", "what", "is running?"}); err != nil {
		t.Fatalf("ask: %v", err)
	}
	if !strings.Contains(out.String(), "the build is halfway through the lexer") {
		t.Fatalf("output = %q", out.String())
	}
	if len(fake.asks) != 1 || fake.asks[0].RunID != "run-aaa111" || fake.asks[0].Question != "what is running?" {
		t.Fatalf("asks = %+v", fake.asks)
	}

	// A question with no words behind the run id is refused before any call.
	env2, _, _ := newFakeWorkflowsEnv(t, fake)
	if err := runWorkflowAsk(context.Background(), env2, []string{"run-aaa"}); err == nil {
		t.Fatal("expected an error for a missing question")
	}
	if len(fake.asks) != 1 {
		t.Fatalf("asks = %+v, want still one", fake.asks)
	}

	// An unknown run is refused while resolving it, before any call.
	fake.answer = ""
	env3, _, _ := newFakeWorkflowsEnv(t, fake)
	if err := runWorkflowAsk(context.Background(), env3, []string{"run-zzz", "hello?"}); err == nil ||
		!strings.Contains(err.Error(), "no run matches") {
		t.Fatalf("unknown run err = %v, want no run matches", err)
	}
}

func TestMatchWorkflowRefTiers(t *testing.T) {
	defs := []workflow.Workflow{
		{ID: "wf-11111111aaaa", Name: "alpha"},
		{ID: "wf-22222222bbbb", Name: "Beta build"},
	}
	if w, err := matchWorkflow(defs, "wf-11111111aaaa"); err != nil || w.Name != "alpha" {
		t.Fatalf("exact id: %v %+v", err, w)
	}
	if w, err := matchWorkflow(defs, "beta BUILD"); err != nil || w.ID != "wf-22222222bbbb" {
		t.Fatalf("name fold: %v %+v", err, w)
	}
	if w, err := matchWorkflow(defs, "wf-111"); err != nil || w.Name != "alpha" {
		t.Fatalf("id prefix: %v %+v", err, w)
	}
	if _, err := matchWorkflow(defs, "wf-"); err == nil || !strings.Contains(err.Error(), "candidates") {
		t.Fatalf("ambiguity: %v", err)
	}
	if _, err := matchWorkflow(defs, "gamma"); err == nil || !strings.Contains(err.Error(), "no workflow matches") {
		t.Fatalf("unknown: %v", err)
	}
}

func TestWorkflowRunFollowsStagesToCompletion(t *testing.T) {
	resolved, err := filepath.Abs(".")
	if err != nil {
		t.Fatal(err)
	}
	fake := &fakeWorkflows{
		defs:     []workflow.Workflow{{ID: "wf-build", Name: "Design then build"}},
		projects: []projectsRow{{ID: "pr_1", Name: "acme", Path: resolved}},
	}
	def := twoStageDef()
	scriptRun := func(design, build workflow.NodeStatus, status workflow.RunStatus, thread string) *workflow.Run {
		return &workflow.Run{
			ID: "run-happy1", WorkflowID: def.ID, Def: def, ProjectID: "pr_1", Task: "ship it",
			Status: status, StartedAt: time.Now().UTC(),
			Nodes: map[string]*workflow.NodeRun{
				"design": {Status: design, ThreadID: "th_1", Turn: 1},
				"build":  {Status: build, ThreadID: thread, Turn: 1},
			},
		}
	}
	fake.script = []*workflow.Run{
		scriptRun(workflow.StatusRunning, workflow.StatusPending, workflow.RunActive, "th_2"),
		scriptRun(workflow.StatusDone, workflow.StatusRunning, workflow.RunActive, "th_2"),
		scriptRun(workflow.StatusDone, workflow.StatusDone, workflow.RunDone, "th_2"),
	}
	env, out, _ := newFakeWorkflowsEnv(t, fake)

	done := make(chan error, 1)
	go func() {
		done <- runWorkflowRun(context.Background(), env, []string{
			"Design then build", "--task", "ship it", "--input", "env=staging", "--project", "acme",
		})
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("run: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("run never finished")
	}

	got := out.String()
	for _, want := range []string{
		"run run-happy1", `"Design then build"`, "task: ship it",
		"Design: running", "Design: done", "Build: running", "Build: done",
		"Design — thread th_1", "Build — thread th_2",
		"run run-happy1 done",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("output missing %q:\n%s", want, got)
		}
	}
	if len(fake.runCalls) != 1 {
		t.Fatalf("workflow.run calls = %d", len(fake.runCalls))
	}
	call := fake.runCalls[0]
	if call.WorkflowID != "wf-build" || call.ProjectID != "pr_1" || call.Task != "ship it" || call.Inputs["env"] != "staging" {
		t.Fatalf("workflow.run params = %+v", call)
	}
}

func TestWorkflowRunExitsNonZeroWhenAStageFails(t *testing.T) {
	failed := stagedRun("run-fail1", workflow.RunActive, workflow.StatusDone, workflow.StatusFailed, "", "th_1")
	failed.Nodes["build"].Note = "an agent failed"
	fake := &fakeWorkflows{
		defs:     []workflow.Workflow{{ID: "wf-build", Name: "Design then build"}},
		projects: []projectsRow{{ID: "pr_1", Name: "acme", Path: "."}},
		script:   []*workflow.Run{failed},
	}
	env, _, errOut := newFakeWorkflowsEnv(t, fake)

	done := make(chan error, 1)
	go func() {
		done <- runWorkflowRun(context.Background(), env, []string{"wf-build", "--task", "break it"})
	}()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("a failed stage must exit non-zero")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("run never finished")
	}
	msg := errOut.String()
	if !strings.Contains(msg, `stage "Build" failed`) || !strings.Contains(msg, "workflow stop run-fail1") {
		t.Fatalf("stderr = %q", msg)
	}
}

func TestWorkflowRunExitsNonZeroWaitingForADecision(t *testing.T) {
	waiting := stagedRun("run-wait1", workflow.RunActive, workflow.StatusDone, workflow.StatusWaiting, "", "")
	waiting.Nodes["build"].Note = "the review gave no verdict"
	fake := &fakeWorkflows{
		defs:     []workflow.Workflow{{ID: "wf-build", Name: "Design then build"}},
		projects: []projectsRow{{ID: "pr_1", Name: "acme", Path: "."}},
		script:   []*workflow.Run{waiting},
	}
	env, _, errOut := newFakeWorkflowsEnv(t, fake)

	done := make(chan error, 1)
	go func() {
		done <- runWorkflowRun(context.Background(), env, []string{"wf-build", "--task", "gate it"})
	}()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("a gated run must exit non-zero")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("run never finished")
	}
	msg := errOut.String()
	if !strings.Contains(msg, `waiting at "Build" for a decision`) {
		t.Fatalf("stderr = %q", msg)
	}
}

func TestWorkflowRunArgsRejectedBeforeConnecting(t *testing.T) {
	// A closed port: any dial would fail with a connect error, proving these
	// invocations never reach the daemon.
	srv := httptest.NewServer(http.NotFoundHandler())
	url := srv.URL
	srv.Close()

	cases := [][]string{
		{},
		{"wf-1", "--bogus"},
		{"wf-1", "--task"},
		{"wf-1", "--input", "novalue"},
		{"wf-1", "--input", "a=1", "--input", "a=2"},
		{"wf-1", "extra"},
	}
	for _, args := range cases {
		env := &Env{DaemonURL: "ws" + url, HomeDir: t.TempDir(), Out: &bytes.Buffer{}, Err: &bytes.Buffer{}}
		err := runWorkflowRun(context.Background(), env, args)
		if err == nil {
			t.Fatalf("args %v: expected a usage error", args)
		}
		if strings.Contains(err.Error(), "connect") || strings.Contains(err.Error(), "daemon") {
			t.Fatalf("args %v reached the daemon: %v", args, err)
		}
	}
}

func TestWorkflowRunTaskSources(t *testing.T) {
	swapWorkflowStdin(t, false, strings.NewReader("from a pipe"))
	env := &Env{Out: &bytes.Buffer{}, Err: &bytes.Buffer{}}
	err := runWorkflowRun(context.Background(), env, []string{"wf-1"})
	if err == nil || !strings.Contains(err.Error(), "--task") {
		t.Fatalf("err = %v, want a --task requirement without a terminal", err)
	}

	// With a terminal, the same invocation prompts and reads the task.
	swapWorkflowStdin(t, true, strings.NewReader("\n  typed at the prompt  \n"))
	task, err := readWorkflowTask(env)
	if err != nil {
		t.Fatalf("read task: %v", err)
	}
	if task != "typed at the prompt" {
		t.Fatalf("task = %q", task)
	}
}

func TestWorkflowRunsAcceptsReplyOverDefaultLimit(t *testing.T) {
	// workflow.runs carries every run with its reports, so it outgrows the
	// client's 4 MiB default frame cap; the workflow commands raise it.
	big := stagedRun("run-big", workflow.RunDone, workflow.StatusDone, workflow.StatusDone, "", "")
	big.Task = strings.Repeat("x", 5<<20)
	fake := &fakeWorkflows{runs: []*workflow.Run{big}}
	env, out, _ := newFakeWorkflowsEnv(t, fake)

	if err := runWorkflowRuns(context.Background(), env, nil); err != nil {
		t.Fatalf("runs over the default limit: %v", err)
	}
	if !strings.Contains(out.String(), "run-big") {
		t.Fatalf("table missing the run:\n%s", out.String())
	}
}

func TestWorkflowGroupRegistered(t *testing.T) {
	var group *Command
	for i, cmd := range Commands() {
		if cmd.Name == "workflow" {
			group = &Commands()[i]
			break
		}
	}
	if group == nil {
		t.Fatal("workflow command not registered")
	}
	want := map[string]bool{"list": false, "run": false, "runs": false, "ask": false, "stop": false}
	for _, sub := range group.Subcommands {
		if _, ok := want[sub.Name]; !ok {
			t.Fatalf("unexpected subcommand %q", sub.Name)
		}
		want[sub.Name] = true
		if sub.Run == nil {
			t.Fatalf("subcommand %q has no Run", sub.Name)
		}
	}
	for name, seen := range want {
		if !seen {
			t.Fatalf("subcommand %q missing", name)
		}
	}
}
