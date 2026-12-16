package main

import (
	"bytes"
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

func TestTerminalThinkingIsCollapsedUntilExpanded(t *testing.T) {
	resetTerminalThinking()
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
