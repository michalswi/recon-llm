package main

import (
	"fmt"
	"strconv"
	"strings"
	"sync"
)

// terminalThinking keeps the model reasoning of the current terminal run so it
// can be expanded on demand with /think-show instead of flooding the console.
var terminalThinking = struct {
	sync.Mutex
	entries []string
}{}

func resetTerminalThinking() {
	terminalThinking.Lock()
	terminalThinking.entries = nil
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
	terminalThinking.entries = append(terminalThinking.entries, thinking)
	number := len(terminalThinking.entries)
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
	entries := append([]string(nil), terminalThinking.entries...)
	terminalThinking.Unlock()
	if len(entries) == 0 {
		fmt.Println(info("No reasoning recorded. Enable it with /think-on before starting a run."))
		return true
	}

	first, last := len(entries), len(entries)
	if len(parts) > 1 {
		if strings.EqualFold(parts[1], "all") {
			first = 1
		} else if number, err := strconv.Atoi(parts[1]); err == nil && number >= 1 && number <= len(entries) {
			first, last = number, number
		} else {
			fmt.Println(warn(fmt.Sprintf("Usage: /think-show [N|all] (1-%d)", len(entries))))
			return true
		}
	}
	for number := first; number <= last; number++ {
		fmt.Println(accent(fmt.Sprintf("Thinking #%d:", number)))
		fmt.Println(dimText(entries[number-1]))
	}
	return true
}
