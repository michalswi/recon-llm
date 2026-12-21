package main

import (
	"fmt"
	"strconv"
	"strings"
	"sync"
)

const thinkingHistoryLimit = 10

type thinkingRun struct {
	goal    string
	entries []string
}

var terminalThinking = struct {
	sync.Mutex
	goal       string
	hasCurrent bool
	history    []thinkingRun
}{}

func startTerminalThinking(goal string) {
	terminalThinking.Lock()
	terminalThinking.goal = fmt.Sprintf("%.80s", dashboardText(goal))
	terminalThinking.hasCurrent = false
	terminalThinking.Unlock()
}

func dimText(text string) string { return "\x1b[2m" + text + "\x1b[0m" }

// recordTerminalThinking stores reasoning and prints a single collapsed line.
func recordTerminalThinking(thinking string) {
	thinking = strings.TrimSpace(thinking)
	if thinking == "" {
		return
	}
	terminalThinking.Lock()
	if !terminalThinking.hasCurrent {
		history := terminalThinking.history
		history = history[:min(len(history), thinkingHistoryLimit-1)]
		terminalThinking.history = append([]thinkingRun{{goal: terminalThinking.goal}}, history...)
		terminalThinking.hasCurrent = true
	}
	run := &terminalThinking.history[0]
	run.entries = append(run.entries, thinking)
	number := len(run.entries)
	terminalThinking.Unlock()
	fmt.Println(dimText(fmt.Sprintf("▸ thinking #%d (%d chars) - /think-show %d to expand", number, len([]rune(thinking)), number)))
}

// handleThinkShowCommand handles "/think-show [N|all]" and reports whether the input was that command.
// Without an argument it shows the latest reasoning.
func handleThinkShowCommand(input string) bool {
	parts := strings.Fields(input)
	if len(parts) == 0 || !strings.EqualFold(parts[0], "/think-show") {
		return false
	}
	terminalThinking.Lock()
	var entries []string
	if terminalThinking.hasCurrent {
		entries = terminalThinking.history[0].entries
	}
	terminalThinking.Unlock()
	showThinking(entries, parts[1:], "/think-show")
	return true
}

func handleThinkHistoryCommand(input string) bool {
	parts := strings.Fields(input)
	if len(parts) == 0 || !strings.EqualFold(parts[0], "/think-history") {
		return false
	}
	terminalThinking.Lock()
	history := append([]thinkingRun(nil), terminalThinking.history...)
	terminalThinking.Unlock()
	if len(history) == 0 {
		fmt.Println(info("No reasoning recorded. Enable it with /think-on before starting a run."))
		return true
	}
	if len(parts) == 1 {
		fmt.Println(accent("Thinking history (newest first):"))
		for i, run := range history {
			fmt.Printf("  %d. [%d steps] %s\n", i+1, len(run.entries), run.goal)
		}
		fmt.Println(info("Use /think-history RUN [N|all] to expand."))
		return true
	}
	index, err := strconv.Atoi(parts[1])
	if err != nil || index < 1 || index > len(history) || len(parts) > 3 {
		fmt.Println(warn(fmt.Sprintf("Usage: /think-history RUN [N|all] (RUN 1-%d)", len(history))))
		return true
	}
	showThinking(history[index-1].entries, parts[2:], fmt.Sprintf("/think-history %d", index))
	return true
}

func showThinking(entries, args []string, command string) {
	if len(entries) == 0 {
		fmt.Println(info("No reasoning recorded. Enable it with /think-on before starting a run."))
		return
	}

	first, last := len(entries), len(entries)
	if len(args) > 0 {
		if strings.EqualFold(args[0], "all") {
			first = 1
		} else if number, err := strconv.Atoi(args[0]); err == nil && number >= 1 && number <= len(entries) {
			first, last = number, number
		} else {
			fmt.Println(warn(fmt.Sprintf("Usage: %s [N|all] (1-%d)", command, len(entries))))
			return
		}
	}
	for number := first; number <= last; number++ {
		fmt.Println(accent(fmt.Sprintf("Thinking #%d:", number)))
		fmt.Println(dimText(entries[number-1]))
	}
}
