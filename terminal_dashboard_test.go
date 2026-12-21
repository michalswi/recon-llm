package main

import (
	"bufio"
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestLiveTerminalDashboard(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	oldLimit, oldUsage, oldCtx := agentIterationLimit, terminalUsage, ollamaNumCtx
	t.Cleanup(func() { agentIterationLimit, terminalUsage, ollamaNumCtx = oldLimit, oldUsage, oldCtx })
	agentIterationLimit, terminalUsage, ollamaNumCtx = 3, runUsage{}, 200
	withTestOllamaServer(t, func(w http.ResponseWriter, r *http.Request) {
		var chat ChatRequest
		if err := json.NewDecoder(r.Body).Decode(&chat); err != nil {
			t.Error(err)
			return
		}
		reply := ChatResponse{Message: ChatMessage{Content: `{"action":"answer","text":"Hello"}`}, PromptEvalCount: new(int64(100)), EvalCount: new(int64(10)), EvalDuration: time.Second}
		if strings.Contains(chat.Messages[0].Content, "independent critic") {
			reply.Message.Content = `{"approved":true,"feedback":"","evidenceEventIds":[]}`
			reply.EvalDuration = 3 * time.Second
		}
		json.NewEncoder(w).Encode(reply)
	})
	s, err := newTerminalAgentSession(AgentRequest{Goal: "say hello"})
	if err != nil {
		t.Fatal(err)
	}
	s.usage = &terminalUsage
	output := captureStdout(t, func() {
		runWithStatus(context.Background(), s)
	})
	if s.AgentRun.Status != agentWaitingApproval || !strings.HasSuffix(output, clearStatus) || !strings.Contains(output, "iter 1/3 | 220 tok | jobs 0") {
		t.Fatalf("unexpected status: %s: %q", s.AgentRun.Status, output)
	}
	output = captureStdout(t, func() {
		decision, err := promptLineThink(bufio.NewReader(strings.NewReader("/usage\na\n")), "Accept: ")
		if err != nil || decision != "a" {
			t.Errorf("decision = %q, err = %v", decision, err)
		}
	})
	text := strings.Join(strings.Fields(output), " ")
	for _, part := range []string{"Worker 1 100 10 110 10.00", "Critic 1 100 10 110 3.33", "Total 2 200 20 220 5.00", "100/200 (50.0%)"} {
		if !strings.Contains(text, part) {
			t.Errorf("missing %q in %s", part, text)
		}
	}
}

func TestDashboardPartialCountsAndPlan(t *testing.T) {
	var usage runUsage
	usage.record("agent-summary:test", ChatResponse{EvalCount: new(int64(0))})
	usage.record("agent:test", ChatResponse{PromptEvalCount: new(int64(42))})
	var out strings.Builder
	printUsage(&out, usage)
	plan := []AgentPlanStep{{ID: 1, Description: "first"}, {ID: 2, Description: "second", Status: "completed"}, {ID: 3, Description: "third"}}
	printPlan(&out, plan)
	run := &AgentRun{Status: agentCompleted, Plan: plan, StartedAt: time.Unix(10, 0), CompletedAt: time.Unix(15, 0), Events: []AgentEvent{
		{Kind: "invalid_action"}, {Kind: "error"}, {Kind: "action", Action: "run_command_bg"}, {Kind: "observation", Action: "run_command_bg"}, {Kind: "verification"},
	}}
	printRunCard(&out, run, usage)
	text := strings.Join(strings.Fields(out.String()), " ")
	for _, part := range []string{"Compaction 1 n/a 0 0+ n/a", "Total 2 42+ 0+ 42+ n/a", "[>] 1. first [x] 2. second [ ] 3. third", "completed | 5s", "Plan 1/3 | Tools 1 | Failures 1 | Revisions 1"} {
		if !strings.Contains(text, part) {
			t.Errorf("missing %q in %s", part, text)
		}
	}
}

func TestMasterDashboardRefresh(t *testing.T) {
	node := &masterNode{label: "n1", status: agentRunning, latency: 23 * time.Millisecond, run: agentAPIRunResponse{
		SegmentIteration: 2, MaxIterations: 5, Events: []AgentEvent{{Kind: "plan\n\x1b\tupdate"}},
	}}
	nodes := []*masterNode{node, {label: "n2", status: agentCompleted}}
	var out strings.Builder
	printMasterDashboard(&out, nodes)
	initial := strings.Split(strings.TrimSuffix(out.String(), "\n"), "\n")
	if len(initial) != 3 || !strings.Contains(initial[2], "n2") || !strings.Contains(strings.Join(strings.Fields(out.String()), " "), "n1 running 2/5 - plan update 23ms") {
		t.Fatalf("dashboard: %q", out.String())
	}
	for _, line := range initial {
		if !strings.HasPrefix(line, "\x1b[2m") || !strings.HasSuffix(line, "\x1b[0m") || strings.Count(line, "\x1b") != 2 {
			t.Fatalf("expected only dim styling: %q", line)
		}
	}
	out.Reset()
	node.latency = 35 * time.Millisecond
	printMasterDashboard(&out, nodes)
	if out.Len() != 0 {
		t.Error("unchanged poll duplicated the dashboard")
	}
	nodes = append(nodes, &masterNode{label: "r3@127.0.0.1:8088", status: agentRunning})
	printMasterDashboard(&out, nodes)
	if strings.Count(out.String(), "\n") != 1 || !strings.Contains(out.String(), "r3@") {
		t.Fatalf("new dispatch repeated existing rows: %q", out.String())
	}
	out.Reset()
	node.status = agentWaitingApproval
	node.run.FinalAnswer = "private result"
	printMasterDashboard(&out, nodes)
	if strings.Count(out.String(), "\n") != 1 || strings.Contains(out.String(), "n2") || strings.Index(out.String(), "2/5")-strings.Index(out.String(), "waiting_approval") != strings.Index(initial[1], "2/5")-strings.Index(initial[1], "running") {
		t.Fatalf("expected one aligned update: %q", out.String())
	}
	if !strings.Contains(out.String(), "waiting_approval") || !strings.Contains(out.String(), "answer") || strings.Contains(out.String(), "private") {
		t.Fatalf("dashboard: %q", out.String())
	}
}
