package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func useMasterOptions(t *testing.T, change func(*masterConfig)) {
	t.Helper()
	previous := masterOptions
	change(&masterOptions)
	t.Cleanup(func() { masterOptions = previous })
}

func TestOrchestratorSchedulesDependentTasks(t *testing.T) {
	a := &fakeMasterNode{answer: "open port 22"}
	b := &fakeMasterNode{answer: "report"}
	nodes := masterTestNodes(t, "tok", a, b)
	useMasterOptions(t, func(c *masterConfig) { c.Unattended = true })
	fake := &fakeOllama{actions: []string{
		`{"action":"create_tasks","tasks":[{"id":"x","goal":"loop","dependsOn":["y"]},{"id":"y","goal":"loop","dependsOn":["x"]}]}`,
		`{"action":"create_tasks","tasks":[{"id":"scan","node":"n1","goal":"scan host"},{"id":"report","node":"n2","goal":"write report","dependsOn":["scan"]}]}`,
		`{"action":"run_tasks"}`,
		`{"action":"respond_run","runId":"r1","decision":"accept"}`,
		`{"action":"run_tasks"}`,
		`{"action":"respond_run","runId":"r2","decision":"accept"}`,
		`{"action":"read_artifact","name":"r1-result.md"}`,
		`{"action":"answer","text":"done"}`,
	}}
	// The only prompt left in unattended mode is the final answer.
	out, err := runOrchestrator(t, fake, "a\n", nodes)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out, "Allow this dispatch?") {
		t.Fatalf("unexpected output:\n%s", out)
	}
	if len(a.files) != 0 || len(b.files) != 1 || b.files[0].Name != "r1-result.md" || b.files[0].Content != "open port 22" {
		t.Fatalf("the dependent task should receive its dependency's result: %#v %#v", a.files, b.files)
	}
	state := listOrchestrations()[0]
	if state.Status != orchestrationDone || len(state.Tasks) != 2 || state.Tasks[0].Status != taskDone || state.Tasks[1].Status != taskDone {
		t.Fatalf("unexpected saved state: %s %#v", state.Status, state.Tasks)
	}
	if last := fake.systems[len(fake.systems)-1]; !strings.Contains(last, "r1-result.md") {
		t.Fatalf("artifacts should be listed for the orchestrator:\n%s", last)
	}
}

func TestOrchestratorResumesWithoutRedispatching(t *testing.T) {
	a := &fakeMasterNode{answer: "answer A"}
	nodes := masterTestNodes(t, "tok", a)
	fake := &fakeOllama{actions: []string{
		`{"action":"dispatch_run","node":"n1","goal":"inspect host A"}`,
		`{"action":"request_clarification","text":"which port?"}`,
	}}
	// Input closes at the clarification, so the orchestration stops with an error.
	out, err := runOrchestrator(t, fake, "y\n", nodes)
	if err == nil {
		t.Fatalf("expected closed input to interrupt:\n%s", out)
	}
	if a.called("POST /api/agent/runs/run_1/cancel") {
		t.Fatal("an interrupted orchestration must leave its runs active")
	}
	state, err := findResumableOrchestration(nil)
	if err != nil {
		t.Fatal(err)
	}
	resumed := &fakeOllama{actions: []string{
		`{"action":"check_run","runId":"r1"}`,
		`{"action":"respond_run","runId":"r1","decision":"accept"}`,
		`{"action":"answer","text":"answer A"}`,
	}}
	server := httptest.NewServer(resumed)
	t.Cleanup(server.Close)
	ollamaURL = server.URL
	a.calls = nil
	var buffer bytes.Buffer
	if err := resumeMasterOrchestration(context.Background(), bufio.NewReader(strings.NewReader("a\n")), nodes, state, &buffer); err != nil {
		t.Fatal(err)
	}
	if a.called("POST /api/agent/runs") || !a.called("POST /api/agent/runs/run_1/approve") {
		t.Fatalf("resume must reattach to the run: %v", a.calls)
	}
	if _, err := findResumableOrchestration([]string{state.ID}); err == nil {
		t.Fatal("a finished orchestration must not be resumable")
	}
}

func TestOrchestratedRunIsIdempotentRestoredAndCollectsFiles(t *testing.T) {
	root := t.TempDir()
	root, _ = filepath.EvalSymlinks(root)
	target := filepath.Join(root, "out.txt")
	useFakeOllama(t, &fakeOllama{actions: []string{
		`{"action":"write_file","path":"` + target + `","content":"hello"}`,
		`{"action":"answer","text":"written"}`,
	}})
	api := newAgentAPI()
	api.owner = "node-a"
	request := AgentRequest{Goal: "save a greeting", WritableRoots: []string{root}, Orchestration: &AgentOrchestration{RequestID: "orc-r1", SegmentTimeoutSeconds: 600}}
	create := func(api *agentAPI) agentAPIRunResponse {
		body, _ := json.Marshal(request)
		response := httptest.NewRecorder()
		api.handler().ServeHTTP(response, httptest.NewRequest(http.MethodPost, "/api/agent/runs", bytes.NewReader(body)))
		var run agentAPIRunResponse
		if err := json.Unmarshal(response.Body.Bytes(), &run); err != nil || run.ID == "" {
			t.Fatalf("create failed: %s", response.Body)
		}
		return run
	}
	first := create(api)
	apiServer := httptest.NewServer(api.handler())
	t.Cleanup(apiServer.Close)
	waitForAgentAPIStatus(t, apiServer.URL, first.ID, agentWaitingApproval)
	if second := create(api); second.ID != first.ID {
		t.Fatalf("a repeated request id must not start another run: %s %s", first.ID, second.ID)
	}

	if other := newAgentAPI(); other.restoreOrchestratedRuns("node-b") != 0 {
		t.Fatal("a node must not restore another node's runs")
	}
	restarted := newAgentAPI()
	if restarted.restoreOrchestratedRuns("node-a") != 1 {
		t.Fatal("expected the run to be restored")
	}
	response := httptest.NewRecorder()
	restarted.handler().ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/api/agent/runs/"+first.ID+"/files", nil))
	var files agentRunFilesResponse
	if err := json.Unmarshal(response.Body.Bytes(), &files); err != nil || len(files.Files) != 1 || files.Files[0] != (agentRunFile{Name: "out.txt", Content: "hello"}) {
		t.Fatalf("unexpected files: %s", response.Body)
	}

	// A file swapped for a symlink after the write must not be served.
	secret := filepath.Join(t.TempDir(), "secret")
	if err := os.WriteFile(secret, []byte("secret"), 0600); err != nil {
		t.Fatal(err)
	}
	_ = os.Remove(target)
	if err := os.Symlink(secret, target); err != nil {
		t.Fatal(err)
	}
	run := restarted.runs[first.ID].session.agentSnapshot()
	if got := agentRunFiles(run); len(got.Files) != 0 || len(got.Skipped) != 1 {
		t.Fatalf("symlink must be skipped: %#v", got)
	}
}

func TestSegmentDeadlineCheckpointsOnlyOrchestratedRuns(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	for _, orchestration := range []*AgentOrchestration{nil, {RequestID: "x"}} {
		sess, err := newTerminalAgentSession(AgentRequest{Goal: "explain DNS", skillsDisabled: true, Orchestration: orchestration})
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
		runAgent(ctx, sess)
		cancel()
		want := agentLimitReached
		if orchestration != nil {
			want = agentWaitingContinue
		}
		if got := sess.agentSnapshot().Status; got != want {
			t.Fatalf("orchestration %v: status %s, want %s", orchestration, got, want)
		}
	}
}
