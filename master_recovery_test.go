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
	"slices"
	"strconv"
	"strings"
	"testing"
)

func testOrchestrator(t *testing.T, nodes []*masterNode) *masterOrchestrator {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	useMasterOptions(t, func(c *masterConfig) { c.Unattended, c.NodeWait = true, 0 })
	return newMasterOrchestrator(context.Background(), bufio.NewReader(strings.NewReader("")), nodes, "objective", &bytes.Buffer{})
}

func TestDependentTaskReceivesResultsAndFilesBesideLargeAttachment(t *testing.T) {
	node := &fakeMasterNode{}
	o := testOrchestrator(t, masterTestNodes(t, "tok", node))
	o.files = []masterAttachment{{Name: "big.txt", Size: maxAgentAttachmentText, Text: strings.Repeat("a", maxAgentAttachmentText)}}
	for name, content := range map[string]string{"r1-result.md": "facts", "r1/report.txt": "file body"} {
		if err := o.writeArtifact(name, content); err != nil {
			t.Fatal(err)
		}
	}
	o.tasks = []*masterTask{
		{masterTaskSpec: masterTaskSpec{ID: "a", Goal: "collect"}, Status: taskDone, RunID: "r1"},
		{masterTaskSpec: masterTaskSpec{ID: "b", Goal: "report", DependsOn: []string{"a"}}, Status: taskPending},
	}
	if err := o.startTask(o.tasks[1], o.nodes[0], "n1"); err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, file := range node.files {
		got[file.Name] = file.Content
	}
	if got["r1-result.md"] != "facts" || got["r1_report.txt"] != "file body" || len(got["big.txt"]) == 0 {
		t.Fatalf("results=%q file=%q attachment=%d bytes", got["r1-result.md"], got["r1_report.txt"], len(got["big.txt"]))
	}
}

func TestLargeContextBudgetSummarizesEveryCompactedEvent(t *testing.T) {
	var inputs []string
	server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		var chat ChatRequest
		_ = json.NewDecoder(request.Body).Decode(&chat)
		inputs = append(inputs, chat.Messages[1].Content)
		writeAgentAPIJSON(response, http.StatusOK, ChatResponse{Message: ChatMessage{Role: "assistant", Content: "summary"}})
	}))
	defer server.Close()
	previous := ollamaURL
	ollamaURL = server.URL
	defer func() { ollamaURL = previous }()

	sess := &agentSession{AgentRun: &AgentRun{ID: "run", Orchestration: &AgentOrchestration{RequestID: "x", ContextTokens: 32 << 10}}}
	for i := range 40 {
		sess.appendAgentEvent(AgentEvent{Kind: "observation", Text: "marker-" + strconv.Itoa(i) + "-end", Output: strings.Repeat("x", 8<<10)})
	}
	compactAgentContext(context.Background(), sess)

	through := sess.agentSnapshot().CompactedThrough
	if through == 0 {
		t.Fatal("expected compaction")
	}
	all := strings.Join(inputs, "")
	for i := range through {
		if !strings.Contains(all, "marker-"+strconv.Itoa(i)+"-end") {
			t.Fatalf("event %d of %d was compacted without being summarized", i+1, through)
		}
	}
}

func TestSchedulerAvoidsNodeThatFailedToStartARun(t *testing.T) {
	dead := httptest.NewServer(http.NotFoundHandler())
	dead.Close()
	alive := httptest.NewServer(&fakeMasterNode{token: "tok", answer: "ok"})
	defer alive.Close()
	nodes, err := parseMasterNodes(dead.URL+","+alive.URL, "tok")
	if err != nil {
		t.Fatal(err)
	}
	o := testOrchestrator(t, nodes)
	o.createTasks([]masterTaskSpec{{ID: "a", Goal: "one"}, {ID: "b", Goal: "two"}})
	if _, err := o.runTasks(); err != nil {
		t.Fatal(err)
	}
	if o.tasks[1].Attempts != 1 {
		t.Fatalf("the second task should skip the dead node, took %d attempts", o.tasks[1].Attempts)
	}
}

func TestDecisionForDeadNodeDoesNotLeaveRunWaiting(t *testing.T) {
	server := httptest.NewServer(http.NotFoundHandler())
	server.Close()
	nodes, err := parseMasterNodes(server.URL, "")
	if err != nil {
		t.Fatal(err)
	}
	o := testOrchestrator(t, nodes)
	nodes[0].status, nodes[0].run.ID = agentWaitingApproval, "run_1"
	run := &masterRun{id: "r1", alias: "n1", node: nodes[0]}
	o.runs = []*masterRun{run}
	o.respond(run, masterAction{Action: "respond_run", RunID: "r1", Decision: "accept"})
	o.checkRun(run)
	if run.node.status != masterNodeUnreachable {
		t.Fatalf("status %s: a dead node must end as unreachable so its task can be retried", run.node.status)
	}
}

func TestResumeRefusesOrchestrationOwnedByLiveProcess(t *testing.T) {
	o := testOrchestrator(t, masterTestNodes(t, "tok", &fakeMasterNode{}))
	o.save()
	dir, _ := orchestrationDir(o.id)
	if err := os.WriteFile(filepath.Join(dir, "lock"), []byte(strconv.Itoa(os.Getppid())), 0600); err != nil {
		t.Fatal(err)
	}
	if state, err := findResumableOrchestration(nil); err == nil {
		t.Fatalf("an orchestration in use must not be picked: %s", state.ID)
	}
	err := resumeMasterOrchestration(context.Background(), o.reader, o.nodes, o.snapshot(), &bytes.Buffer{})
	if err == nil || !slices.Contains(strings.Fields(err.Error()), "process") {
		t.Fatalf("expected the lock to be reported, got %v", err)
	}
}
