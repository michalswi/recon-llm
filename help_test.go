package main

import (
	"bufio"
	"errors"
	"io"
	"strings"
	"testing"
)

func TestHelpReturnsToConversation(t *testing.T) {
	reader := bufio.NewReader(strings.NewReader(" b\x1b[B\x1b[Aqnext goal\n"))
	var out strings.Builder
	if err := pageHelp(reader, &out, "first\nsecond\nthird\nfourth\n", 60, 3); err != nil {
		t.Fatal(err)
	}
	frames := strings.Split(out.String(), "\x1b[2J\x1b[H")
	if frames[0] != "\x1b[?1049h" || len(frames) != 6 || !strings.HasSuffix(out.String(), "\x1b[?1049l") {
		t.Fatalf("unexpected screen lifecycle: %q", out.String())
	}
	for i, want := range []string{"first", "third", "first", "second", "first"} {
		if !strings.HasPrefix(frames[i+1], want+"\r\n") {
			t.Errorf("frame %d: %q", i, frames[i+1])
		}
	}
	if line, err := reader.ReadString('\n'); err != nil || line != "next goal\n" {
		t.Fatalf("next input: %q, %v", line, err)
	}
}

func TestHelpNarrowScreenAndEOF(t *testing.T) {
	for _, text := range []string{agentHelp(), masterHelp()} {
		var out strings.Builder
		err := pageHelp(bufio.NewReader(strings.NewReader("")), &out, text, 24, 500)
		if !errors.Is(err, io.EOF) || !strings.HasSuffix(out.String(), "\x1b[?1049l") {
			t.Fatalf("expected screen restoration on EOF: %v", err)
		}
		body, _, _ := strings.Cut(out.String(), "\x1b[500;1H")
		for _, line := range strings.Split(body, "\r\n") {
			if visibleTerminalWidth(line) >= 24 {
				t.Errorf("line overflows: %q", line)
			}
		}
	}
}

func TestRedirectedHelpDoesNotReadInput(t *testing.T) {
	reader := bufio.NewReader(strings.NewReader("next\n"))
	text := agentHelp()
	if got := captureStdout(t, func() { showHelp(reader, text) }); got != text {
		t.Fatal("redirected help should be printed inline")
	}
	if next, err := reader.ReadString('\n'); err != nil || next != "next\n" {
		t.Fatalf("next input: %q, %v", next, err)
	}
}
