package main

import (
	"bufio"
	"context"
	"encoding/base64"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"time"
)

type FileAttachment struct {
	Name    string `json:"name"`
	Size    int64  `json:"size"`
	Type    string `json:"type"`
	Content string `json:"content,omitempty"`
}

type AgentRequest struct {
	Goal               string   `json:"goal"`
	ExpectedOutput     string   `json:"expectedOutput,omitempty"`
	Constraints        string   `json:"constraints,omitempty"`
	CompletionCriteria string   `json:"completionCriteria,omitempty"`
	FilePath           string   `json:"filePath,omitempty"`
	FilePaths          []string `json:"filePaths,omitempty"`
	WritableRoots      []string `json:"writableRoots,omitempty"`
	Skills             []string `json:"skills,omitempty"`
	// FileContents carries file text read by the caller (e.g. a master instance),
	// for files this process cannot access. See agent_filecontent.go.
	FileContents []AgentFileContent `json:"fileContents,omitempty"`
	// Orchestration is sent only by the master's orchestrator.
	Orchestration      *AgentOrchestration `json:"orchestration,omitempty"`
	attachedSkillsOnly bool
	skillsDisabled     bool
}

const (
	maxAgentAttachments         = 30
	maxAgentWritableRoots       = 8
	maxAgentImageSize           = 20 << 20
	maxAgentDocumentExtractSize = 20 << 20
	maxAgentAttachmentText      = 64 << 10
	maxAgentDirectoryExcerpt    = 1 << 10
)

var terminalAttachmentPaths []string
var terminalSkillNames []string
var terminalSkillsAuto bool

func newQuickAgentRequest(goal string) AgentRequest {
	return AgentRequest{
		Goal:               goal,
		Skills:             append([]string(nil), terminalSkillNames...),
		attachedSkillsOnly: len(terminalSkillNames) > 0,
		skillsDisabled:     len(terminalSkillNames) == 0 && !terminalSkillsAuto,
	}
}

func main() {
	checkOllamaFlag := flag.Bool("check-ollama", false, "check whether the configured Ollama server is reachable, then exit")
	checkOllamaPSFlag := flag.Bool("check-ollama-ps", false, "show models currently loaded in Ollama (/api/ps), then exit")
	checkOllamaModelsFlag := flag.Bool("check-ollama-models", false, "show models available in Ollama (/api/tags), then exit")
	apiAddressFlag := flag.String("api-address", agentAPIAddress, "run the agent HTTP API at this address")
	masterFlag := flag.String("master", "", "run as master: comma-separated recon API URLs to orchestrate (e.g. http://a:8080,http://b:8080)")
	long := defaultMasterConfig()
	flag.BoolVar(&long.Unattended, "unattended", false, "with -master: approve dispatches automatically (the final answer still needs you)")
	flag.StringVar(&long.OutputDir, "output-dir", "", "with -master: existing absolute folder on every worker that dispatched runs may write to; files are collected")
	flag.DurationVar(&long.RunTimeout, "run-timeout", long.RunTimeout, "with -master: time limit of one worker run segment (max 24h)")
	flag.DurationVar(&long.NodeWait, "node-wait", long.NodeWait, "with -master: how long to retry an unreachable worker or orchestrator model")
	flag.IntVar(&long.MaxRuns, "max-runs", long.MaxRuns, "with -master: maximum runs and tasks per objective")
	flag.IntVar(&long.Parallel, "parallel", long.Parallel, "with -master: maximum active runs at once")
	flag.IntVar(&long.PerNode, "per-node", long.PerNode, "with -master: maximum active runs per worker")
	flag.IntVar(&long.TaskRetries, "task-retries", long.TaskRetries, "with -master: retries of a failed task")
	flag.IntVar(&long.ContextTokens, "context-tokens", 0, "with -master: recent-event context budget of worker runs (0 = 4096)")
	flag.IntVar(&long.MaxSteps, "max-steps", 0, "with -master: orchestrator steps before asking to continue (0 = RECON_MAX_ITERATIONS)")
	configFlag := flag.String("config", "", "load node settings (name, description, config: api_address, ollama_url, model, prompt) from a YAML file; flags and environment variables take precedence")
	versionFlag := flag.Bool("version", false, "print the version, then exit")
	flag.Usage = func() {
		fmt.Fprintf(flag.CommandLine.Output(), "recon %s\n\nUsage of %s:\n", version, os.Args[0])
		flag.PrintDefaults()
	}
	flag.Parse()

	if *versionFlag {
		fmt.Println("recon " + version)
		return
	}

	if path := strings.TrimSpace(*configFlag); path != "" {
		if strings.TrimSpace(*masterFlag) != "" {
			fmt.Println(warn("-config cannot be combined with -master."))
			os.Exit(2)
		}
		cfg, err := loadNodeConfig(path)
		if err == nil {
			err = cfg.apply(path)
		}
		if err != nil {
			fmt.Println(warn("Config failed:"), err)
			os.Exit(2)
		}
		apiFlagSet := false
		flag.Visit(func(f *flag.Flag) {
			if f.Name == "api-address" {
				apiFlagSet = true
			}
		})
		if !apiFlagSet && strings.TrimSpace(*apiAddressFlag) == "" {
			*apiAddressFlag = cfg.Config.APIAddress
		}
		if cfg.Name != "" {
			fmt.Println(info("Config: " + path + " (node " + cfg.Name + ")"))
		} else {
			fmt.Println(info("Config: " + path))
		}
	}

	if err := loadCriticPromptsFromEnv(); err != nil {
		fmt.Println(warn("Config failed:"), err)
		os.Exit(2)
	}

	if strings.TrimSpace(*masterFlag) == "" {
		masterOnly := map[string]bool{"unattended": true, "output-dir": true, "run-timeout": true, "node-wait": true, "max-runs": true, "parallel": true, "per-node": true, "task-retries": true, "context-tokens": true, "max-steps": true}
		var misused []string
		flag.Visit(func(f *flag.Flag) {
			if masterOnly[f.Name] {
				misused = append(misused, "-"+f.Name)
			}
		})
		if len(misused) > 0 {
			fmt.Println(warn(strings.Join(misused, ", ") + " can only be used with -master."))
			os.Exit(2)
		}
	}

	if strings.TrimSpace(*masterFlag) != "" {
		if strings.TrimSpace(*apiAddressFlag) != "" {
			fmt.Println(warn("-master cannot be combined with -api-address (or RECON_API_ADDRESS)."))
			os.Exit(2)
		}
		if err := long.validate(); err != nil {
			fmt.Println(warn("Config failed:"), err)
			os.Exit(2)
		}
		masterOptions = long
		if err := runMaster(*masterFlag); err != nil {
			fmt.Println(warn("Master failed:"), err)
			os.Exit(1)
		}
		return
	}

	warnIfInsecureOllamaURL(ollamaURL)
	warnIfInsecureOllamaTLS()

	if *checkOllamaFlag {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		message, err := checkOllamaReachable(ctx, ollamaURL)
		if err != nil {
			fmt.Println(warn("Ollama unreachable:"), err)
			os.Exit(1)
		}
		fmt.Println(success(message))
		return
	}

	if *checkOllamaPSFlag {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		message, err := checkOllamaPS(ctx, ollamaURL)
		if err != nil {
			fmt.Println(warn("Ollama unreachable:"), err)
			os.Exit(1)
		}
		fmt.Println(success(message))
		return
	}

	if *checkOllamaModelsFlag {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		message, err := checkOllamaModels(ctx, ollamaURL)
		if err != nil {
			fmt.Println(warn("Ollama unreachable:"), err)
			os.Exit(1)
		}
		fmt.Println(success(message))
		return
	}

	if strings.TrimSpace(*apiAddressFlag) != "" {
		if err := runAgentAPIServer(strings.TrimSpace(*apiAddressFlag)); err != nil {
			fmt.Println(warn("Agent API failed:"), err)
		}
		return
	}

	ShowBanner()
	startTime = time.Now()
	reader := bufio.NewReader(os.Stdin)
	fmt.Println(info("Enter an objective to start an agent run."))
	fmt.Println(info("Use /agent for the structured goal form or /h for help.\n"))

	for {
		line, err := readGoalLine(reader)
		if err != nil && !errors.Is(err, io.EOF) {
			fmt.Println(warn("Read error:"), err)
			return
		}
		line = strings.TrimSpace(line)
		if line == "" {
			if errors.Is(err, io.EOF) {
				return
			}
			continue
		}
		if strings.EqualFold(line, "exit") || strings.EqualFold(line, "quit") || line == "/q" {
			return
		}

		var request AgentRequest
		if strings.HasPrefix(strings.ToLower(line), "/agent") {
			initialGoal := strings.TrimSpace(strings.TrimPrefix(line, strings.Fields(line)[0]))
			request, err = readStructuredAgentRequest(reader, initialGoal)
		} else if strings.EqualFold(line, "/h") || strings.EqualFold(line, "/help") {
			showHelp(reader, agentHelp())
			continue
		} else if strings.HasPrefix(line, "/") {
			if handleAgentCLICommand(line) {
				continue
			}
			fmt.Println(warn("Unknown command:"), line)
			continue
		} else {
			request = newQuickAgentRequest(line)
		}
		if err != nil {
			fmt.Println(warn("Input error:"), err)
			continue
		}
		request.FilePaths = append(request.FilePaths, terminalAttachmentPaths...)
		if err := runTerminalAgent(reader, request); err != nil {
			fmt.Println(warn("Agent run failed:"), err)
		}
	}
}

func handleAgentCLICommand(input string) bool {
	parts := strings.Fields(input)
	switch strings.ToLower(parts[0]) {
	case "/dir":
		workingDirectory, err := os.Getwd()
		if err != nil {
			fmt.Println(warn("Working directory unavailable:"), err)
		} else {
			fmt.Println(info(workingDirectory))
		}
	case "/m":
		fmt.Println(info("Model: " + modelName))
	case "/up":
		fmt.Println(info("Uptime: " + formatUptime()))
	case "/ollama":
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		message, err := checkOllamaReachable(ctx, ollamaURL)
		cancel()
		if err != nil {
			fmt.Println(warn("Ollama unreachable:"), err)
		} else {
			fmt.Println(success(message))
		}
	case "/ollama-ps":
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		message, err := checkOllamaPS(ctx, ollamaURL)
		cancel()
		if err != nil {
			fmt.Println(warn("Ollama unreachable:"), err)
		} else {
			fmt.Println(success(message))
		}
	case "/ollama-ls":
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		message, err := checkOllamaModels(ctx, ollamaURL)
		cancel()
		if err != nil {
			fmt.Println(warn("Ollama unreachable:"), err)
		} else {
			fmt.Println(success(message))
		}
	case "/attach":
		path := strings.TrimSpace(input[len(parts[0]):])
		paths, err := resolveAttachmentPaths(path)
		if err != nil {
			fmt.Println(warn("Attachment error:"), err)
			break
		}
		updated := appendUniquePaths(append([]string(nil), terminalAttachmentPaths...), paths...)
		if len(updated) > maxAgentAttachments {
			fmt.Printf("%s maximum is %d files.\n", warn("Attachment error:"), maxAgentAttachments)
			break
		}
		terminalAttachmentPaths = updated
		fmt.Printf("%s %d file(s) attached for subsequent runs.\n", success("Attached:"), len(terminalAttachmentPaths))
	case "/attached":
		if len(terminalAttachmentPaths) == 0 {
			fmt.Println(info("No persistent attachments."))
			break
		}
		fmt.Println(accent("Attached files:"))
		for _, path := range terminalAttachmentPaths {
			fmt.Println("  " + path)
		}
	case "/deattach", "/detach":
		argument := strings.TrimSpace(input[len(parts[0]):])
		if argument == "" {
			terminalAttachmentPaths = nil
			fmt.Println(info("Persistent attachments cleared."))
			break
		}
		absolutePath, err := filepath.Abs(argument)
		if err != nil {
			fmt.Println(warn("Attachment error:"), err)
			break
		}
		updated := make([]string, 0, len(terminalAttachmentPaths))
		removed := false
		for _, path := range terminalAttachmentPaths {
			if path == absolutePath {
				removed = true
				continue
			}
			updated = append(updated, path)
		}
		if !removed {
			fmt.Printf("%s %q is not attached.\n", warn("Attachment error:"), absolutePath)
			break
		}
		terminalAttachmentPaths = updated
		fmt.Printf("%s %d file(s) remain attached.\n", info("Detached:"), len(terminalAttachmentPaths))
	case "/sysprompt":
		printSystemPrompt()
	case "/skills":
		if err := handleTerminalSkillCommand([]string{"list"}); err != nil {
			fmt.Println(warn("Skill error:"), err)
		}
	case "/skill":
		if err := handleTerminalSkillCommand(parts[1:]); err != nil {
			fmt.Println(warn("Skill error:"), err)
		}
	case "/editsysprompt":
		handleEditSystemPrompt()
	case "/think-on":
		thinkingEnabled = true
		fmt.Println(success("Thinking enabled. Reasoning is shown collapsed; use /think-show [N|all] to expand."))
	case "/think-off":
		thinkingEnabled = false
		fmt.Println(info("Thinking disabled."))
	case "/think-show":
		handleThinkShowCommand(input)
	case "/think-history":
		handleThinkHistoryCommand(input)
	case "/usage":
		printUsage(os.Stdout, terminalUsage)
	default:
		return false
	}
	return true
}

func readStructuredAgentRequest(reader *bufio.Reader, initialGoal string) (AgentRequest, error) {
	request := AgentRequest{Goal: strings.TrimSpace(initialGoal)}
	var err error
	if request.Goal == "" {
		request.Goal, err = promptLine(reader, "Objective: ")
		if err != nil {
			return AgentRequest{}, err
		}
	}
	request.ExpectedOutput, err = promptLine(reader, "Expected output (optional): ")
	if err != nil {
		return AgentRequest{}, err
	}
	request.Constraints, err = promptLine(reader, "Constraints (optional): ")
	if err != nil {
		return AgentRequest{}, err
	}
	request.CompletionCriteria, err = promptLine(reader, "Completion criteria (optional): ")
	if err != nil {
		return AgentRequest{}, err
	}
	request.FilePath, err = promptLine(reader, "Attachment path (optional): ")
	if err != nil {
		return AgentRequest{}, err
	}
	writableRoot, err := promptLine(reader, "Writable root (optional): ")
	if errors.Is(err, io.EOF) {
		return request, nil
	}
	if strings.TrimSpace(writableRoot) != "" {
		request.WritableRoots = []string{writableRoot}
	}
	if err != nil {
		return AgentRequest{}, err
	}
	skills, err := promptLine(reader, "Skills (optional, comma-separated names; /skills lists them): ")
	if errors.Is(err, io.EOF) {
		return request, nil
	}
	if err != nil {
		return AgentRequest{}, err
	}
	if skills != "" {
		for _, name := range strings.Split(skills, ",") {
			request.Skills = append(request.Skills, strings.TrimSpace(name))
		}
	}
	return request, nil
}

func runTerminalAgent(reader *bufio.Reader, request AgentRequest) error {
	sess, err := newTerminalAgentSession(request)
	if err != nil {
		return err
	}
	startTerminalThinking(request.Goal)
	terminalUsage = runUsage{}
	sess.usage = &terminalUsage
	live := interactiveOutput(os.Stdout)
	if live {
		defer func() { printRunCard(os.Stdout, sess.agentSnapshot(), terminalUsage) }()
	}

	signalContext, stopSignals := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stopSignals()

	for {
		run := sess.agentSnapshot()
		if run == nil {
			return errors.New("agent run was not initialized")
		}

		if run.Status == agentRunning {
			runContext, cancel := agentRunContext(signalContext)
			sess.mu.Lock()
			sess.agentCancel = cancel
			sess.mu.Unlock()
			if live {
				runWithStatus(runContext, sess)
			} else {
				runAgent(runContext, sess)
			}
			cancel()
			if signalContext.Err() != nil {
				if current := sess.agentSnapshot(); current != nil && current.Status == agentRunning {
					finishAgent(sess, agentCancelled, "", "stopped by user")
				}
				fmt.Println(warn("Agent stopped."))
				return nil
			}
			run = sess.agentSnapshot()
		}

		switch run.Status {
		case agentWaitingContinue:
			decision, err := promptLineThink(reader, "Iteration budget reached. Continue [c] or stop [s]: ")
			if err != nil {
				finishAgent(sess, agentCancelled, "", "continuation input closed")
				_ = sess.persist()
				return err
			}
			switch strings.ToLower(decision) {
			case "c", "continue":
				resumeAgent(sess, "")
			case "s", "stop":
				finishAgent(sess, agentCancelled, "", "stopped by user")
				_ = sess.persist()
				return nil
			default:
				fmt.Println(warn("Choose c or s."))
			}
		case agentWaitingInput:
			feedback, err := promptLineThink(reader, "Clarification: ")
			if err != nil {
				return err
			}
			if feedback == "" {
				fmt.Println(warn("Clarification cannot be empty."))
				continue
			}
			resumeAgent(sess, feedback)
		case agentWaitingApproval:
			fmt.Println(separatorLine())
			fmt.Println(assistantLabel(), run.FinalAnswer)
			decision, err := promptLineThink(reader, "Accept [a], revise [r], or stop [s]: ")
			if err != nil {
				return err
			}
			switch strings.ToLower(decision) {
			case "a", "accept":
				finishAgent(sess, agentCompleted, run.FinalAnswer, "")
				_ = sess.persist()
				fmt.Println(success("Agent result accepted."))
				return nil
			case "r", "revise":
				feedback, err := promptLineThink(reader, "Revision feedback: ")
				if err != nil {
					return err
				}
				if feedback == "" {
					fmt.Println(warn("Revision feedback cannot be empty."))
					continue
				}
				resumeAgent(sess, feedback)
			case "s", "stop":
				finishAgent(sess, agentCancelled, "", "stopped by user")
				_ = sess.persist()
				return nil
			default:
				fmt.Println(warn("Choose a, r, or s."))
			}
		case agentCompleted:
			fmt.Println(success("Agent run completed."))
			return nil
		case agentFailed, agentCancelled, agentLimitReached:
			if run.Error != "" {
				return fmt.Errorf("agent %s: %s", run.Status, run.Error)
			}
			return fmt.Errorf("agent %s", run.Status)
		default:
			return fmt.Errorf("unsupported agent status %q", run.Status)
		}
	}
}

func newTerminalAgentSession(request AgentRequest) (*agentSession, error) {
	request.Goal = strings.TrimSpace(request.Goal)
	if request.Goal == "" {
		return nil, errors.New("objective is required")
	}
	attachmentPaths := append([]string(nil), request.FilePaths...)
	if strings.TrimSpace(request.FilePath) != "" {
		attachmentPaths = append(attachmentPaths, request.FilePath)
	}
	if len(attachmentPaths) == 0 {
		if path := imagePathFromGoal(request.Goal); path != "" {
			attachmentPaths = append(attachmentPaths, path)
		}
	}
	attachmentPaths = appendUniquePaths(nil, attachmentPaths...)
	if len(attachmentPaths) > maxAgentAttachments {
		return nil, fmt.Errorf("more than %d attachment paths provided", maxAgentAttachments)
	}
	if err := validateAgentOrchestration(request.Orchestration); err != nil {
		return nil, err
	}
	writableRoots, err := resolveAgentWritableRoots(request.WritableRoots)
	if err != nil {
		return nil, err
	}
	var skills []AgentSkill
	var skillIssues []skillIssue
	if !request.skillsDisabled {
		skills, skillIssues, err = discoverAgentSkills()
		if err != nil {
			return nil, err
		}
	}

	sessionID := fmt.Sprintf("run_%d", time.Now().UnixNano())
	sess := &agentSession{
		ID:                 sessionID,
		CreatedAt:          time.Now().UTC(),
		AgentMode:          true,
		AgentGoal:          request.Goal,
		OriginalPrompt:     systemPrompt,
		OriginalPromptName: systemPromptName,
		AgentStart:         0,
		ThinkingEnabled:    thinkingEnabled,
		skillCatalog:       skills,
	}
	sess.eventSink = printAgentEvent
	goalDescription := request.Goal
	var attachmentNote strings.Builder
	attachmentTextRemaining := maxAgentAttachmentText
	resolvedAttachments := make(map[string]bool)
	for _, attachmentPath := range attachmentPaths {
		paths, err := resolveAttachmentPaths(attachmentPath)
		if err != nil {
			return nil, err
		}
		sourceInfo, err := os.Stat(strings.TrimSpace(attachmentPath))
		if err != nil {
			return nil, fmt.Errorf("open attachment: %w", err)
		}
		directoryAttachment := sourceInfo.IsDir()
		for _, absolutePath := range paths {
			if resolvedAttachments[absolutePath] {
				continue
			}
			if len(resolvedAttachments) >= maxAgentAttachments {
				return nil, fmt.Errorf("more than %d files resolved from attachment paths", maxAgentAttachments)
			}
			resolvedAttachments[absolutePath] = true
			fileInfo, err := os.Stat(absolutePath)
			if err != nil {
				return nil, fmt.Errorf("open attachment: %w", err)
			}
			attachment := &FileAttachment{Name: fileInfo.Name(), Size: fileInfo.Size()}
			if isSupportedImagePath(absolutePath) {
				if fileInfo.Size() > maxAgentImageSize {
					return nil, fmt.Errorf("image attachment exceeds %d MiB limit", maxAgentImageSize>>20)
				}
				data, err := os.ReadFile(absolutePath)
				if err != nil {
					return nil, fmt.Errorf("read image attachment: %w", err)
				}
				attachment.Type = "image"
				attachment.Content = base64.StdEncoding.EncodeToString(data)
			}
			if sess.AttachedFile == nil {
				sess.AttachedFile = attachment
				sess.AttachedFilePath = absolutePath
			}
			sess.AttachedFiles = append(sess.AttachedFiles, attachment)
			sess.AttachedFilePaths = append(sess.AttachedFilePaths, absolutePath)
			fmt.Fprintf(&attachmentNote, "\n\nFILE AVAILABLE: %s (%d bytes) at path: %s", fileInfo.Name(), fileInfo.Size(), absolutePath)
			if attachment.Type == "image" {
				attachmentNote.WriteString("\nThe image is attached directly to the model message for visual analysis.")
			} else if extractedText, extractErr := extractAttachmentText(absolutePath, fileInfo.Size()); extractErr == nil {
				excerptLimit := agentMaxObservation
				if directoryAttachment {
					excerptLimit = maxAgentDirectoryExcerpt
				}
				excerpt, truncated := attachmentTextExcerpt(extractedText, excerptLimit, attachmentTextRemaining)
				attachmentTextRemaining -= len(excerpt)
				if excerpt != "" {
					fmt.Fprintf(&attachmentNote, "\nExtracted content:\n%s", excerpt)
				}
				if directoryAttachment || truncated {
					attachmentNote.WriteString("\nExcerpt only; use the allowed tools to inspect the file path for more detail.")
				}
			} else {
				attachmentNote.WriteString("\nUse the allowed command-line tools to inspect this file when needed.")
			}
		}
	}

	if err := validateAgentFileContents(request.FileContents, len(resolvedAttachments)); err != nil {
		return nil, err
	}
	fileContentNote, _ := agentFileContentNote(request.FileContents, attachmentTextRemaining)
	attachmentNote.WriteString(fileContentNote)

	if _, err := composeAgentPrompt(systemPrompt, goalDescription, "No previous attempts yet."); err != nil {
		return nil, fmt.Errorf("load agent prompt: %w", err)
	}
	run := newAgentRun(sessionID, goalDescription, systemPrompt, systemPromptName)
	run.WritableRoots = writableRoots
	run.Orchestration = request.Orchestration
	run.AvailableSkills = agentSkillMetadata(skills)
	run.AttachmentNote = strings.TrimSpace(attachmentNote.String())
	run.GoalSpec = normalizeAgentGoalSpec(AgentGoalSpec{
		Objective:          request.Goal,
		ExpectedOutput:     request.ExpectedOutput,
		Constraints:        request.Constraints,
		CompletionCriteria: request.CompletionCriteria,
	})
	sess.AgentRun = run
	for _, name := range request.Skills {
		if err := sess.activateAgentSkill(name); err != nil {
			return nil, skillSelectionError(err, name, skillIssues)
		}
	}
	run.SkillsDisabled = request.skillsDisabled
	if request.attachedSkillsOnly {
		run.ManualSkills = true
		sess.skillCatalog = append([]AgentSkill(nil), run.ActiveSkills...)
		run.AvailableSkills = agentSkillMetadata(sess.skillCatalog)
	}
	for _, issue := range skillIssues {
		sess.appendAgentEvent(AgentEvent{Kind: "warning", Text: skillIssueWarning(issue)})
	}
	if text := sess.skillContextWarning(); text != "" {
		sess.appendAgentEvent(AgentEvent{Kind: "warning", Text: text})
	}
	if err := sess.persist(); err != nil {
		return nil, err
	}
	return sess, nil
}

func resolveAgentWritableRoots(paths []string) ([]string, error) {
	if len(paths) > maxAgentWritableRoots {
		return nil, fmt.Errorf("more than %d writable roots provided", maxAgentWritableRoots)
	}
	resolved := make([]string, 0, len(paths))
	seen := make(map[string]bool, len(paths))
	for _, path := range paths {
		absolutePath, err := filepath.Abs(strings.TrimSpace(path))
		if err != nil {
			return nil, fmt.Errorf("resolve writable root: %w", err)
		}
		canonicalPath, err := filepath.EvalSymlinks(absolutePath)
		if err != nil {
			return nil, fmt.Errorf("resolve writable root %q: %w", path, err)
		}
		info, err := os.Stat(canonicalPath)
		if err != nil {
			return nil, fmt.Errorf("open writable root %q: %w", path, err)
		}
		if !info.IsDir() {
			return nil, fmt.Errorf("writable root %q is not a directory", path)
		}
		if !seen[canonicalPath] {
			seen[canonicalPath] = true
			resolved = append(resolved, canonicalPath)
		}
	}
	return resolved, nil
}

func attachmentTextExcerpt(text string, perFileLimit, remaining int) (string, bool) {
	limit := min(perFileLimit, remaining)
	if limit <= 0 {
		return "", len(text) > 0
	}
	if len(text) <= limit {
		return text, false
	}
	return text[:limit], true
}

func imagePathFromGoal(goal string) string {
	for _, field := range strings.Fields(goal) {
		candidate := strings.Trim(field, "\"'(),.;:[]{}")
		if filepath.IsAbs(candidate) && isSupportedImagePath(candidate) {
			if info, err := os.Stat(candidate); err == nil && info.Mode().IsRegular() {
				return candidate
			}
		}
	}
	return ""
}

func isSupportedImagePath(path string) bool {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".jpg", ".jpeg", ".png", ".webp":
		return true
	default:
		return false
	}
}

// extractAttachmentText returns readable text for a non-image attachment via
// fileextract.go, skipping files too large to extract synchronously at attach time.
func extractAttachmentText(path string, size int64) (string, error) {
	if size > maxAgentDocumentExtractSize {
		return "", fmt.Errorf("attachment exceeds %d MiB extraction limit", maxAgentDocumentExtractSize>>20)
	}
	text, err := ExtractTextFromFile(path)
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(text) == "" {
		return "", fmt.Errorf("no text extracted from %s", path)
	}
	return text, nil
}

func resolveAttachmentPaths(path string) ([]string, error) {
	path = strings.TrimSpace(path)
	if path == "" {
		return nil, errors.New("path is required")
	}
	absolutePath, err := filepath.Abs(path)
	if err != nil {
		return nil, fmt.Errorf("resolve attachment path: %w", err)
	}
	info, err := os.Stat(absolutePath)
	if err != nil {
		return nil, fmt.Errorf("open attachment: %w", err)
	}
	if info.Mode().IsRegular() {
		return []string{absolutePath}, nil
	}
	if !info.IsDir() {
		return nil, errors.New("attachment must be a regular file or directory")
	}
	entries, err := os.ReadDir(absolutePath)
	if err != nil {
		return nil, fmt.Errorf("read attachment directory: %w", err)
	}
	paths := make([]string, 0, len(entries))
	for _, entry := range entries {
		if entry.Type().IsRegular() {
			paths = append(paths, filepath.Join(absolutePath, entry.Name()))
		}
	}
	if len(paths) == 0 {
		return nil, errors.New("attachment directory contains no regular files")
	}
	if len(paths) > maxAgentAttachments {
		return nil, fmt.Errorf("attachment directory contains more than %d regular files", maxAgentAttachments)
	}
	return paths, nil
}

func appendUniquePaths(existing []string, paths ...string) []string {
	seen := make(map[string]bool, len(existing)+len(paths))
	for _, path := range existing {
		seen[path] = true
	}
	for _, path := range paths {
		if path != "" && !seen[path] {
			existing = append(existing, path)
			seen[path] = true
		}
	}
	return existing
}

func resumeAgent(sess *agentSession, feedback string) {
	feedback = strings.TrimSpace(feedback)
	if feedback != "" {
		sess.appendAgentEvent(AgentEvent{Kind: "feedback", Text: feedback})
	}
	sess.mu.Lock()
	if feedback != "" {
		sess.AgentRun.UserRequirements = append(sess.AgentRun.UserRequirements, feedback)
	}
	sess.AgentRun.SegmentIteration = 0
	sess.AgentRun.ConsecutiveErrors = 0
	sess.AwaitingDecision = false
	sess.AgentMode = true
	sess.AgentRun.Status = agentRunning
	sess.AgentRun.FinalAnswer = ""
	sess.AgentRun.UpdatedAt = time.Now().UTC()
	sess.mu.Unlock()
}

func printAgentEvent(event AgentEvent) {
	recordTerminalThinking(event.Thinking)
	switch event.Kind {
	case "status":
		if event.Text == "Agent run started" {
			fmt.Printf("%s waiting for non-streaming model response (timeout %s); press Ctrl+C to stop.\n", info("[Agent working]:"), agentModelTimeout)
		} else if event.Action == "check_job" || event.Action == "get_job" {
			fmt.Println(info("[Agent working]:"), event.Text)
		}
	case "action":
		if event.Command != "" {
			fmt.Printf("%s %s\n", runningLabel(), event.Command)
		}
	case "observation":
		if event.Output != "" {
			fmt.Println(outputLabel())
			fmt.Println(event.Output)
		} else if event.Text != "" {
			fmt.Println(info(event.Text))
		}
	case "plan":
		fmt.Println(accent("Plan:"))
		fmt.Println(event.Text)
	case "clarification":
		fmt.Println(accent("Agent needs clarification:"), event.Text)
	case "verification":
		fmt.Println(info("Critic requested revision:"), event.Text)
	case "error", "invalid_action":
		fmt.Println(warn("Agent error:"), formatAgentDisplayText(event.Text))
	case "warning":
		fmt.Fprintln(os.Stderr, warn("Warning: "+event.Text))
	}
}

const maxAgentDisplayTextLength = 2000

// formatAgentDisplayText renders raw, possibly-undecoded model text for the terminal only;
// persisted events keep the original, unmodified text.
func formatAgentDisplayText(text string) string {
	text = strings.ReplaceAll(text, "\\r\\n", "\n")
	text = strings.ReplaceAll(text, "\\n", "\n")
	text = strings.ReplaceAll(text, "\\t", "\t")
	text = strings.ReplaceAll(text, "\r", "")
	if len(text) > maxAgentDisplayTextLength {
		text = text[:maxAgentDisplayTextLength] + "\n... (truncated for display)"
	}
	return strings.TrimSpace(text)
}

func promptLine(reader *bufio.Reader, label string) (string, error) {
	if line, err, ok := readInteractiveLine(reader, accent(label)); ok {
		return line, err
	}
	fmt.Print(accent(label))
	line, err := reader.ReadString('\n')
	if err != nil && (!errors.Is(err, io.EOF) || strings.TrimSpace(line) == "") {
		return "", err
	}
	return strings.TrimSpace(line), nil
}

// promptLineThink handles inspection commands without submitting them as feedback.
func promptLineThink(reader *bufio.Reader, label string) (string, error) {
	for {
		line, err := promptLine(reader, label)
		if err == nil && strings.EqualFold(line, "/usage") {
			printUsage(os.Stdout, terminalUsage)
			continue
		}
		if err != nil || (!handleThinkShowCommand(line) && !handleThinkHistoryCommand(line)) {
			return line, err
		}
	}
}

func readGoalLine(reader *bufio.Reader) (string, error) {
	if line, err, ok := readInteractiveLine(reader, goalLabel("[goal]: ")); ok {
		return line, err
	}
	fmt.Print(goalLabel("[goal]: "))
	line, err := reader.ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return "", err
	}
	return strings.TrimSpace(line), nil
}

func composeAgentPrompt(basePrompt, goal, history string) (string, error) {
	data, err := embeddedPrompts.ReadFile("prompts/_agent.txt")
	if err != nil {
		return "", err
	}
	protocol := strings.ReplaceAll(string(data), "{GOAL_DESCRIPTION}", goal)
	protocol = strings.ReplaceAll(protocol, "{ITERATION_HISTORY}", history)
	return strings.TrimSpace(basePrompt) + "\n\n---\n\n" + protocol, nil
}
