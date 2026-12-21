package main

import (
	"bufio"
	"bytes"
	"fmt"
	"io"
	"os"
	"strings"
	"testing"
)

func captureStdout(t *testing.T, fn func()) string {
	t.Helper()
	original := os.Stdout
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stdout = w
	defer func() { os.Stdout = original }()
	fn()
	w.Close()
	var buf bytes.Buffer
	io.Copy(&buf, r)
	return buf.String()
}

func TestThinkHistory(t *testing.T) {
	captureStdout(t, func() {
		for i := 1; i <= 11; i++ {
			startTerminalThinking(fmt.Sprintf("goal-%02d", i))
			recordTerminalThinking(fmt.Sprintf("first-%02d", i))
			recordTerminalThinking(fmt.Sprintf("last-%02d", i))
		}
		startTerminalThinking("no reasoning")
	})
	list := captureStdout(t, func() { handleAgentCLICommand("/think-history") })
	if !strings.Contains(list, "1. [2 steps] goal-11") || !strings.Contains(list, "10. [2 steps] goal-02") || strings.Contains(list, "goal-01") || strings.Contains(list, "first-") {
		t.Fatalf("unexpected history: %q", list)
	}
	for command, want := range map[string]string{
		"/think-history 2":    "last-10",
		"/think-history 10 1": "first-02",
		"/think-history 11":   "Usage:",
		"/think-history 1 3":  "Usage:",
		"/think-show":         "No reasoning recorded",
	} {
		out := captureStdout(t, func() { handleAgentCLICommand(command) })
		if !strings.Contains(out, want) {
			t.Errorf("%s: got %q, want %q", command, out, want)
		}
	}
	out := captureStdout(t, func() {
		answer, err := promptLineThink(bufio.NewReader(strings.NewReader("/think-history 2 all\na\n")), "Accept: ")
		if err != nil || answer != "a" {
			t.Errorf("answer %q, err %v", answer, err)
		}
	})
	if !strings.Contains(out, "first-10") || !strings.Contains(out, "last-10") {
		t.Errorf("missing history at approval: %q", out)
	}
}

func TestTerminalThinkingIsCollapsedUntilExpanded(t *testing.T) {
	startTerminalThinking("test")
	collapsed := captureStdout(t, func() {
		printAgentEvent(AgentEvent{Kind: "action", Action: "run_command", Command: "ping -c 1 x", Thinking: "secret reasoning one"})
		printAgentEvent(AgentEvent{Kind: "action", Action: "run_command", Command: "ls", Thinking: "secret reasoning two"})
		printAgentEvent(AgentEvent{Kind: "action", Action: "run_command", Command: "pwd"})
	})
	if strings.Contains(collapsed, "secret reasoning") {
		t.Fatalf("reasoning must stay collapsed: %q", collapsed)
	}
	if !strings.Contains(collapsed, "thinking #1") || !strings.Contains(collapsed, "thinking #2") || strings.Contains(collapsed, "thinking #3") {
		t.Fatalf("expected two collapsed markers: %q", collapsed)
	}

	latest := captureStdout(t, func() {
		if !handleThinkShowCommand("/think-show") {
			t.Fatal("command not handled")
		}
	})
	if !strings.Contains(latest, "secret reasoning two") || strings.Contains(latest, "secret reasoning one") {
		t.Fatalf("default should show latest only: %q", latest)
	}
	all := captureStdout(t, func() { handleThinkShowCommand("/think-show all") })
	if !strings.Contains(all, "secret reasoning one") || !strings.Contains(all, "secret reasoning two") {
		t.Fatalf("all should show every entry: %q", all)
	}
	if out := captureStdout(t, func() { handleThinkShowCommand("/think-show 9") }); !strings.Contains(out, "Usage") {
		t.Fatalf("out-of-range should print usage: %q", out)
	}
	if handleThinkShowCommand("a") {
		t.Fatal("other input must not be handled")
	}
}
