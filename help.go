package main

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"text/tabwriter"
)

func agentHelp() string {
	var text strings.Builder
	fmt.Fprintln(&text, accent("Agent commands:"))
	commands := [][2]string{
		{"<objective>", "Type a task to start immediately, without a form"},
		{"/agent [GOAL]", "Start a guided task form; GOAL is optional (see examples below)"},
		{"/h, /help", "Show this help"},
		{"/q", "Exit; Ctrl+C cancels an active run"},
		{"/dir", "Show current working directory"},
		{"/m", "Show the Ollama model"},
		{"/up", "Show app uptime"},
		{"/ollama", "Check whether the Ollama server is reachable"},
		{"/ollama-ps", "Show models currently loaded in Ollama"},
		{"/ollama-ls", "Show models available in Ollama"},
		{"/attach PATH", "Attach a file or directory for subsequent runs"},
		{"/attached", "List currently attached files"},
		{"/deattach [PATH]", "Clear all persistent attachments, or just PATH (/detach also works)"},
		{"/sysprompt", "Show the agent base prompt"},
		{"/editsysprompt", "Select or enter an agent base prompt"},
		{"/skills, /skill list", "List available and attached skills and automatic-selection status"},
		{"/skill attach NAME", "Use this skill for typed goals; disable automatic selection"},
		{"/skill detach [NAME]", "Detach one or all; last detach turns skills off"},
		{"/skill off", "Disable skills for typed goals (default); clear attached skills"},
		{"/skill auto", "Enable automatic selection for typed goals; clear attached skills"},
		{"/think-on", "Enable model reasoning"},
		{"/think-off", "Disable model reasoning"},
		{"/think-show [N|all]", "Expand collapsed reasoning of the current run (latest by default)"},
		{"/think-history [RUN [N|all]]", "Browse the last 10 runs with reasoning, newest first"},
		{"/usage", "Show token counts, context and generation speed for the current or last run"},
	}
	writer := tabwriter.NewWriter(&text, 0, 0, 2, ' ', 0)
	for _, command := range commands {
		fmt.Fprintf(writer, "  %s\t%s\n", command[0], command[1])
	}
	writer.Flush()
	fmt.Fprintln(&text, "\n"+accent("Starting a task:"))
	text.WriteString(`  Explain DNS         Start immediately with this goal.
  /agent              Ask for the goal, then optional details.
  /agent Explain DNS  Use this goal, then ask for optional details.
  [GOAL] means optional text; do not type the brackets.
  The form asks for expected output, constraints, completion criteria,
  an attachment, a folder where recon may write files, and skills.
  Press Enter to skip any optional field. Both ways use the same agent.

`)
	fmt.Fprintln(&text, accent("Agent tool allowlist:"))
	fmt.Fprintf(&text, "  [%s]\n", strings.Join(allowedCommandsList(), ", "))
	return text.String()
}

func showHelp(reader *bufio.Reader, text string) {
	width, height := platformTerminalSize(int(os.Stdout.Fd()))
	if !interactiveOutput(os.Stdout) || width < 24 || height < 3 {
		fmt.Print(text)
		return
	}
	restore, err := platformEnableRawMode(int(os.Stdin.Fd()))
	if err != nil {
		fmt.Print(text)
		return
	}
	err = pageHelp(reader, os.Stdout, text, width, height)
	if restoreErr := restore(); restoreErr != nil {
		fmt.Fprintln(os.Stderr, warn("Restoring terminal:"), restoreErr)
	}
	if err != nil && !errors.Is(err, io.EOF) {
		fmt.Fprintln(os.Stderr, warn("Reading help input:"), err)
	}
}

func pageHelp(reader *bufio.Reader, out io.Writer, text string, width, height int) error {
	var lines []string
	for _, line := range strings.Split(strings.TrimSuffix(text, "\n"), "\n") {
		// Only the short section headings are styled. The command rows are ASCII.
		for visibleTerminalWidth(line) >= width {
			cut := strings.LastIndexByte(line[:width], ' ')
			if cut < width/2 {
				cut = width - 1
			}
			lines = append(lines, line[:cut])
			line = strings.TrimLeft(line[cut:], " ")
		}
		lines = append(lines, line)
	}
	fmt.Fprint(out, "\x1b[?1049h")
	defer fmt.Fprint(out, "\x1b[?1049l")
	top, rows := 0, height-1
	for {
		top = min(max(0, top), max(0, len(lines)-rows))
		end := min(top+rows, len(lines))
		footer := fmt.Sprintf("q close | j/k scroll | Space/b page | %d-%d/%d", top+1, end, len(lines))
		fmt.Fprintf(out, "\x1b[2J\x1b[H%s\x1b[%d;1H\x1b[7m%.*s\x1b[0m", strings.Join(lines[top:end], "\r\n"), height, width-1, footer)
		key, err := reader.ReadByte()
		if err != nil {
			return err
		}
		switch key {
		case 'q', 'Q', '\r', '\n', 3, 4:
			return nil
		case ' ', 'f':
			top += rows
		case 'b':
			top -= rows
		case 'j':
			top++
		case 'k':
			top--
		case 27:
			if prefix, err := reader.ReadByte(); err != nil {
				return err
			} else if prefix != '[' && prefix != 'O' {
				return nil
			}
			direction, err := reader.ReadByte()
			if err != nil {
				return err
			}
			switch direction {
			case 'A':
				top--
			case 'B':
				top++
			}
		}
	}
}

func printSystemPrompt() {
	fmt.Println(accent("Current agent base prompt:"))
	fmt.Println(systemPrompt)
}

func handleEditSystemPrompt() {
	files, _ := embeddedPrompts.ReadDir("prompts")
	var promptFiles []string
	for _, file := range files {
		if !file.IsDir() && strings.HasSuffix(file.Name(), ".txt") && !strings.HasPrefix(file.Name(), "_") {
			promptFiles = append(promptFiles, file.Name())
		}
	}
	sort.Strings(promptFiles)

	fmt.Println(accent("Available base prompts:"))
	for index, name := range promptFiles {
		fmt.Printf("  %d. %s\n", index+1, name)
	}
	fmt.Println("  custom: enter a custom base prompt")
	fmt.Println("  cancel: keep the current prompt")

	reader := bufio.NewReader(os.Stdin)
	choice, err := promptLine(reader, "Choose option: ")
	if err != nil || strings.EqualFold(choice, "cancel") {
		return
	}
	if strings.EqualFold(choice, "custom") {
		fmt.Println(info("Enter the prompt; finish with a line containing only EOF."))
		customPrompt, err := readUntilDelimiter(reader, "EOF")
		if err != nil {
			fmt.Println(warn("Read error:"), err)
			return
		}
		customPrompt = strings.TrimSpace(customPrompt)
		if customPrompt == "" {
			fmt.Println(warn("Prompt cannot be empty."))
			return
		}
		systemPrompt = customPrompt
		systemPromptName = "custom"
		return
	}

	index, err := strconv.Atoi(choice)
	if err != nil || index < 1 || index > len(promptFiles) {
		fmt.Println(warn("Invalid selection."))
		return
	}
	name := promptFiles[index-1]
	data, err := embeddedPrompts.ReadFile(filepath.Join("prompts", name))
	if err != nil {
		fmt.Println(warn("Read error:"), err)
		return
	}
	systemPrompt = string(data)
	systemPromptName = name
	fmt.Println(success("Agent base prompt selected: " + name))
}

func readUntilDelimiter(reader *bufio.Reader, delimiter string) (string, error) {
	var content strings.Builder
	for {
		line, err := reader.ReadString('\n')
		if err != nil && !errors.Is(err, io.EOF) {
			return "", err
		}
		if strings.TrimRight(line, "\r\n") == delimiter {
			return content.String(), nil
		}
		content.WriteString(line)
		if errors.Is(err, io.EOF) {
			return content.String(), nil
		}
	}
}
