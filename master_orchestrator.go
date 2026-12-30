package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync"
	"text/tabwriter"
	"time"
)

const (
	masterObservationLimit = 8 << 10
	masterHistoryMessages  = 30
	masterMaxStrikes       = 3
	masterRegistryResult   = 800
	masterRegistryResults  = 8
	masterCriticResult     = 4000
	masterCriticTotal      = 48 << 10
)

// masterRun is one run dispatched by the orchestrator to a node. node holds the
// connection and the last state received from that node's API.
type masterRun struct {
	id       string
	alias    string
	node     *masterNode
	goal     string
	accepted bool
	result   string
	taskID   string
	// pending is the create request until the node confirms the run.
	pending *AgentRequest
	// interrupted marks a run cancelled because the user interrupted the
	// orchestration, so resume can start its task again.
	interrupted  bool
	failingSince time.Time
	nextPoll     time.Time
	backoff      time.Duration
}

type masterAction struct {
	Action         string           `json:"action"`
	Node           string           `json:"node,omitempty"`
	Goal           string           `json:"goal,omitempty"`
	ExpectedOutput string           `json:"expectedOutput,omitempty"`
	Constraints    string           `json:"constraints,omitempty"`
	Files          []string         `json:"files,omitempty"`
	Inputs         []string         `json:"inputs,omitempty"`
	RunID          string           `json:"runId,omitempty"`
	Decision       string           `json:"decision,omitempty"`
	Text           string           `json:"text,omitempty"`
	Tasks          []masterTaskSpec `json:"tasks,omitempty"`
	Name           string           `json:"name,omitempty"`
	Offset         int              `json:"offset,omitempty"`
	Pattern        string           `json:"pattern,omitempty"`
}

var masterActionFields = map[string]struct{ required, optional []string }{
	"list_nodes":            {},
	"create_tasks":          {required: []string{"tasks"}},
	"run_tasks":             {},
	"read_artifact":         {required: []string{"name"}, optional: []string{"offset"}},
	"search_memory":         {required: []string{"pattern"}},
	"dispatch_run":          {required: []string{"node", "goal"}, optional: []string{"expectedOutput", "constraints", "files", "inputs"}},
	"check_run":             {required: []string{"runId"}},
	"respond_run":           {required: []string{"runId", "decision"}, optional: []string{"text"}},
	"request_clarification": {required: []string{"text"}},
	"answer":                {required: []string{"text"}},
}

func (a masterAction) presentFields() map[string]bool {
	present := map[string]bool{}
	for name, set := range map[string]bool{
		"node": a.Node != "", "goal": a.Goal != "", "expectedOutput": a.ExpectedOutput != "",
		"constraints": a.Constraints != "", "files": len(a.Files) > 0, "runId": a.RunID != "",
		"decision": a.Decision != "", "text": a.Text != "", "inputs": len(a.Inputs) > 0,
		"tasks": len(a.Tasks) > 0, "name": a.Name != "", "offset": a.Offset != 0, "pattern": a.Pattern != "",
	} {
		if set {
			present[name] = true
		}
	}
	return present
}

// parseMasterAction decodes exactly one JSON action and rejects unknown fields,
// fields outside the action's schema and missing required fields.
func parseMasterAction(raw string) (masterAction, error) {
	decoder := json.NewDecoder(strings.NewReader(strings.TrimSpace(raw)))
	decoder.DisallowUnknownFields()
	var action masterAction
	if err := decoder.Decode(&action); err != nil {
		return masterAction{}, fmt.Errorf("invalid JSON action: %w", err)
	}
	if decoder.Decode(&struct{}{}) != io.EOF {
		return masterAction{}, errors.New("response must contain exactly one JSON object")
	}
	for _, field := range []*string{&action.Node, &action.Goal, &action.ExpectedOutput, &action.Constraints, &action.RunID, &action.Decision, &action.Text} {
		*field = strings.TrimSpace(*field)
	}
	schema, ok := masterActionFields[action.Action]
	if !ok {
		return masterAction{}, fmt.Errorf("unknown action %q", action.Action)
	}
	allowed := map[string]bool{}
	for _, name := range append(append([]string(nil), schema.required...), schema.optional...) {
		allowed[name] = true
	}
	present := action.presentFields()
	for name := range present {
		if !allowed[name] {
			return masterAction{}, fmt.Errorf("field %q is not allowed for action %s", name, action.Action)
		}
	}
	for _, name := range schema.required {
		if !present[name] {
			return masterAction{}, fmt.Errorf("action %s requires %q", action.Action, name)
		}
	}
	if action.Action == "respond_run" {
		switch action.Decision {
		case "feedback":
			if action.Text == "" {
				return masterAction{}, errors.New(`decision "feedback" requires "text"`)
			}
		case "accept", "continue", "cancel":
			if action.Text != "" {
				return masterAction{}, fmt.Errorf(`"text" is only allowed with decision "feedback"`)
			}
		default:
			return masterAction{}, fmt.Errorf("unknown decision %q; use accept, feedback, continue or cancel", action.Decision)
		}
	}
	return action, nil
}

func truncateMasterText(text string, limit int) string {
	if len(text) <= limit {
		return text
	}
	return text[:limit] + "\n... (truncated)"
}

type masterOrchestrator struct {
	ctx       context.Context
	reader    *bufio.Reader
	out       io.Writer
	nodes     []*masterNode
	runs      []*masterRun
	objective string
	feedback  []string
	messages  []ChatMessage
	autoAllow bool
	files     []masterAttachment

	id         string
	status     string
	createdAt  time.Time
	opts       masterConfig
	tasks      []*masterTask
	down       map[string]time.Time
	nextRun    int
	saveWarned bool
}

func newMasterOrchestrator(ctx context.Context, reader *bufio.Reader, nodes []*masterNode, objective string, out io.Writer) *masterOrchestrator {
	return &masterOrchestrator{
		ctx: ctx, reader: reader, out: out, nodes: nodes, objective: objective,
		files:     append([]masterAttachment(nil), masterAttachments...),
		messages:  []ChatMessage{{Role: "user", Content: "Begin. Decide which subtasks to dispatch to which nodes, or answer directly if no node is needed."}},
		id:        fmt.Sprintf("orc_%d", time.Now().UnixNano()),
		status:    orchestrationActive,
		createdAt: time.Now().UTC(),
		opts:      masterOptions,
	}
}

func masterAlias(index int) string { return fmt.Sprintf("n%d", index+1) }

func (o *masterOrchestrator) findNode(ref string) (*masterNode, string, bool) {
	ref = strings.TrimSpace(ref)
	for i, node := range o.nodes {
		if strings.EqualFold(ref, masterAlias(i)) || strings.EqualFold(ref, fmt.Sprint(i+1)) || ref == node.label || ref == node.base {
			return node, masterAlias(i), true
		}
	}
	return nil, "", false
}

func (o *masterOrchestrator) findRun(id string) (*masterRun, bool) {
	for _, run := range o.runs {
		if strings.EqualFold(run.id, strings.TrimSpace(id)) {
			return run, true
		}
	}
	return nil, false
}

func (o *masterOrchestrator) nodesText() string {
	var text strings.Builder
	for i, node := range o.nodes {
		fmt.Fprintf(&text, "%s: %s\n", masterAlias(i), node.label)
	}
	return strings.TrimSpace(text.String())
}

func (o *masterOrchestrator) registryText() string {
	if len(o.runs) == 0 {
		return "No runs dispatched yet."
	}
	var text strings.Builder
	accepted := 0
	for _, run := range o.runs {
		if run.accepted {
			accepted++
		}
	}
	for _, run := range o.runs {
		fmt.Fprintf(&text, "%s | node %s | status %s | accepted: %v | goal: %s\n", run.id, run.alias, run.node.status, run.accepted, truncateMasterText(run.goal, 200))
		if run.accepted {
			// Only recent results are inlined, to keep the prompt bounded.
			if accepted <= masterRegistryResults {
				fmt.Fprintf(&text, "  accepted result: %s\n", truncateMasterText(sanitizeRemoteText(run.result), masterRegistryResult))
			} else {
				fmt.Fprintf(&text, "  accepted result: use read_artifact %s\n", resultArtifact(run.id))
			}
			accepted--
		}
	}
	return strings.TrimSpace(text.String())
}

func (o *masterOrchestrator) systemPrompt() (string, error) {
	data, err := embeddedPrompts.ReadFile("prompts/_master.txt")
	if err != nil {
		return "", err
	}
	feedback := "None."
	if len(o.feedback) > 0 {
		feedback = "- " + strings.Join(o.feedback, "\n- ")
	}
	output := "Nodes cannot write files; ask for results as text."
	if o.opts.OutputDir != "" {
		output = "Nodes may write files with their write_file action under this existing folder on the node: " + o.opts.OutputDir + ". Written files are collected as artifacts."
	}
	return strings.NewReplacer(
		"{TASKS}", o.tasksText(),
		"{ARTIFACTS}", o.artifactsText(),
		"{OUTPUT}", output,
		"{OBJECTIVE}", o.objective,
		"{NODES}", o.nodesText(),
		"{RUNS}", o.registryText(),
		"{FILES}", masterAttachmentsPromptText(o.files),
		"{FEEDBACK}", feedback,
	).Replace(strings.TrimSpace(string(data))), nil
}

func (o *masterOrchestrator) window(system string) []ChatMessage {
	history := o.messages
	if len(history) > masterHistoryMessages {
		history = append([]ChatMessage{o.messages[0]}, o.messages[len(o.messages)-(masterHistoryMessages-1):]...)
	}
	return append([]ChatMessage{{Role: "system", Content: system}}, history...)
}

func (o *masterOrchestrator) add(role, content string) {
	o.messages = append(o.messages, ChatMessage{Role: role, Content: content})
}

func (o *masterOrchestrator) say(format string, args ...any) {
	fmt.Fprintf(o.out, "%s %s\n", accent("[Master]"), fmt.Sprintf(format, args...))
}

// execute performs one validated action. It returns the observation for the model
// and whether orchestration is finished; a non-nil error is fatal (e.g. closed input).
func (o *masterOrchestrator) execute(action masterAction) (string, bool, error) {
	switch action.Action {
	case "list_nodes":
		return o.listNodes(), false, nil
	case "dispatch_run":
		return o.dispatch(action)
	case "create_tasks":
		return o.createTasks(action.Tasks), false, nil
	case "run_tasks":
		observation, err := o.runTasks()
		return observation, false, err
	case "read_artifact":
		return o.readArtifactText(action.Name, action.Offset), false, nil
	case "search_memory":
		return o.searchMemory(action.Pattern), false, nil
	case "check_run":
		run, ok := o.findRun(action.RunID)
		if !ok {
			return fmt.Sprintf("Unknown run %q. Known runs:\n%s", action.RunID, o.registryText()), false, nil
		}
		o.say("waiting for %s on %s ...", run.id, run.node.label)
		return o.checkRun(run), false, nil
	case "respond_run":
		run, ok := o.findRun(action.RunID)
		if !ok {
			return fmt.Sprintf("Unknown run %q. Known runs:\n%s", action.RunID, o.registryText()), false, nil
		}
		return o.respond(run, action), false, nil
	case "request_clarification":
		fmt.Fprintln(o.out, accent("Orchestrator needs clarification:"), action.Text)
		answer, err := promptLine(o.reader, "Clarification: ")
		if err != nil {
			return "", false, err
		}
		if answer == "" {
			return "The user gave no answer. Proceed with reasonable assumptions or ask a different question.", false, nil
		}
		o.feedback = append(o.feedback, "Clarification for \""+truncateMasterText(action.Text, 200)+"\": "+answer)
		return "User clarification: " + answer, false, nil
	case "answer":
		return o.finalAnswer(action.Text)
	}
	return "", false, fmt.Errorf("unhandled action %q", action.Action)
}

func (o *masterOrchestrator) listNodes() string {
	errs := make([]error, len(o.nodes))
	var wg sync.WaitGroup
	for i, node := range o.nodes {
		wg.Add(1)
		go func(i int, node *masterNode) {
			defer wg.Done()
			errs[i] = node.health(o.ctx)
		}(i, node)
	}
	wg.Wait()
	var text strings.Builder
	for i, node := range o.nodes {
		status := "ok"
		if errs[i] != nil {
			status = "unreachable: " + sanitizeRemoteText(errs[i].Error())
		}
		fmt.Fprintf(&text, "%s (%s): %s\n", masterAlias(i), node.label, status)
	}
	return strings.TrimSpace(text.String())
}

func (o *masterOrchestrator) dispatch(action masterAction) (string, bool, error) {
	template, alias, ok := o.findNode(action.Node)
	if !ok {
		return fmt.Sprintf("Unknown node %q. Available nodes:\n%s", action.Node, o.nodesText()), false, nil
	}
	if message := o.capacityError(alias); message != "" {
		return message, false, nil
	}
	spec := masterDispatch{goal: action.Goal, expectedOutput: action.ExpectedOutput, constraints: action.Constraints, files: action.Files, inputs: action.Inputs}
	observation, _, _, err := o.startRun(template, alias, spec)
	return observation, false, err
}

func (o *masterOrchestrator) showDashboard() {
	nodes := make([]*masterNode, 0, len(o.runs))
	for _, run := range o.runs {
		nodes = append(nodes, run.node)
	}
	showMasterDashboard(o.out, nodes)
}

func (o *masterOrchestrator) checkRun(run *masterRun) string {
	node := run.node
	run.reprobe()
	// Nodes enforce their own segment deadline; this only bounds a silent node.
	limit := o.opts.RunTimeout + 5*time.Minute
	deadline := time.Now().Add(limit)
	for node.status == agentRunning {
		o.pollRun(run)
		if o.ctx.Err() != nil {
			return "Interrupted by the user."
		}
		node.printNewEvents(o.out)
		o.showDashboard()
		if node.status != agentRunning {
			break
		}
		if time.Now().After(deadline) {
			return fmt.Sprintf("Run %s is still running after %s. Check again later or cancel it.", run.id, limit)
		}
		select {
		case <-o.ctx.Done():
			return "Interrupted by the user."
		case <-time.After(masterPollInterval):
		}
	}
	return o.describeRun(run)
}

func (o *masterOrchestrator) describeRun(run *masterRun) string {
	node := run.node
	var text strings.Builder
	fmt.Fprintf(&text, "Run %s on %s: status=%s iterations=%d\n", run.id, run.alias, node.status, node.run.Iteration)
	var commands []string
	for _, event := range node.run.Events {
		if event.Kind == "action" && event.Command != "" {
			commands = append(commands, event.Command)
		}
	}
	if len(commands) > 8 {
		commands = commands[len(commands)-8:]
	}
	if len(commands) > 0 {
		text.WriteString("Commands executed on the node:\n")
		for _, command := range commands {
			text.WriteString("- " + command + "\n")
		}
	}
	switch node.status {
	case agentWaitingApproval:
		text.WriteString("Candidate answer (already verified by the node's critic):\n" + truncateMasterText(node.run.FinalAnswer, masterObservationLimit) + "\nNext: respond_run with accept, feedback, or cancel.")
	case agentCompleted:
		text.WriteString("Accepted result:\n" + truncateMasterText(node.run.FinalAnswer, masterObservationLimit))
	case agentWaitingInput:
		text.WriteString("The node asks for clarification: " + node.lastClarification() + "\nNext: respond_run with decision feedback and the answer, or request_clarification to ask the user.")
	case agentWaitingContinue:
		text.WriteString("The node reached its iteration budget or segment time limit. Next: respond_run with continue or cancel.")
	case agentFailed, agentCancelled, agentLimitReached:
		text.WriteString("The run ended without a result. Error: " + node.run.Error)
	case masterNodeUnreachable:
		text.WriteString("The node became unreachable: " + node.errText)
	}
	if node.status == agentWaitingApproval || node.status == agentCompleted {
		result := node.run.FinalAnswer
		if run.accepted {
			result = run.result
		}
		files := o.saveRunResult(run, result)
		fmt.Fprintf(&text, "\nFull result: read_artifact %s", resultArtifact(run.id))
		if len(files) > 0 {
			fmt.Fprintf(&text, "\nCollected files: %s", strings.Join(files, ", "))
		}
	}
	return sanitizeRemoteText(strings.TrimSpace(text.String()))
}

func (o *masterOrchestrator) respond(run *masterRun, action masterAction) string {
	node := run.node
	need := func(statuses ...AgentRunStatus) string {
		for _, status := range statuses {
			if node.status == status {
				return ""
			}
		}
		return fmt.Sprintf("Run %s is %s; decision %q does not apply. Use check_run first.", run.id, node.status, action.Decision)
	}
	var suffix string
	var body any
	switch action.Decision {
	case "accept":
		if message := need(agentWaitingApproval); message != "" {
			return message
		}
		suffix = "/approve"
	case "feedback":
		if message := need(agentWaitingApproval, agentWaitingInput); message != "" {
			return message
		}
		suffix, body = "/feedback", agentAPIFeedbackRequest{Feedback: action.Text}
	case "continue":
		if message := need(agentWaitingContinue); message != "" {
			return message
		}
		suffix = "/continue"
	case "cancel":
		if node.finished() {
			return fmt.Sprintf("Run %s already finished (%s).", run.id, node.status)
		}
		suffix = "/cancel"
	}
	o.say("%s: %s", run.id, action.Decision)
	var updated agentAPIRunResponse
	if err := node.call(o.ctx, http.MethodPost, node.runPath(suffix), body, &updated); err != nil {
		// The node may have applied an approval whose response was lost.
		if action.Decision != "accept" || node.call(o.ctx, http.MethodGet, node.runPath(""), nil, &updated) != nil || updated.Status != agentCompleted {
			var status *nodeHTTPError
			switch {
			case errors.As(err, &status) && status.code == http.StatusNotFound:
				node.status, node.run.Error = agentFailed, "the node no longer has this run"
			case !errors.As(err, &status) || status.code >= 500:
				// Poll it again, so a node that stays down ends as unreachable.
				node.status = agentRunning
				run.failingSince, run.nextPoll, run.backoff = time.Time{}, time.Time{}, 0
			}
			return fmt.Sprintf("Request for %s failed: %s. Use check_run or run_tasks to see its state.", run.id, sanitizeRemoteText(err.Error()))
		}
	}
	previous := node.run.FinalAnswer
	node.update(updated)
	run.failingSince, run.nextPoll, run.backoff = time.Time{}, time.Time{}, 0
	o.logEvent("%s: %s %s", run.id, action.Decision, action.Text)
	o.showDashboard()
	switch action.Decision {
	case "accept":
		run.accepted = true
		node.printFinalUsage(o.out)
		run.result = updated.FinalAnswer
		if run.result == "" {
			run.result = previous
		}
		files := o.saveRunResult(run, run.result)
		note := ""
		if len(files) > 0 {
			note = " Collected files: " + strings.Join(files, ", ") + "."
		}
		return fmt.Sprintf("Run %s accepted.%s", run.id, note)
	case "feedback", "continue":
		return fmt.Sprintf("Sent to %s. Status: %s. Use check_run to wait for it.", run.id, node.status)
	}
	return fmt.Sprintf("Run %s cancelled.", run.id)
}

func (o *masterOrchestrator) verify(candidate string) (AgentVerification, error) {
	var evidence strings.Builder
	perRun := min(masterCriticResult, max(600, masterCriticTotal/max(1, len(o.runs))))
	for _, run := range o.runs {
		fmt.Fprintf(&evidence, "Run %s on node %s: status=%s accepted=%v\nGoal: %s\n", run.id, run.alias, run.node.status, run.accepted, truncateMasterText(run.goal, 500))
		result := run.result
		if result == "" {
			result = run.node.run.FinalAnswer
		}
		if result != "" {
			fmt.Fprintf(&evidence, "Result:\n%s\n", truncateMasterText(sanitizeRemoteText(result), perRun))
		}
		if run.node.run.Error != "" {
			fmt.Fprintf(&evidence, "Error: %s\n", sanitizeRemoteText(run.node.run.Error))
		}
		evidence.WriteString("\n")
	}
	if evidence.Len() == 0 {
		evidence.WriteString("No runs were dispatched.")
	}
	if len(o.tasks) > 0 {
		fmt.Fprintf(&evidence, "\nTASK GRAPH:\n%s\n", o.tasksText())
	}
	feedback := "None."
	if len(o.feedback) > 0 {
		feedback = "- " + strings.Join(o.feedback, "\n- ")
	}
	content := fmt.Sprintf("OBJECTIVE:\n%s\n\nUSER FEEDBACK:\n%s\n\nFILES ATTACHED BY THE USER (excerpts; the user's own data):\n%s\n\nNODE RUNS (the only evidence):\n%s\nCANDIDATE ANSWER:\n%s", o.objective, feedback, masterAttachmentsPromptText(o.files), evidence.String(), candidate)
	messages := []ChatMessage{
		{Role: "system", Content: criticSystemPrompt("_critic_master.txt", masterCriticExtra)},
		{Role: "user", Content: content},
	}
	response, err := callOllamaMessageWithRetry(o.ctx, "master-critic", messages, true, false)
	if err != nil {
		return AgentVerification{}, err
	}
	decoder := json.NewDecoder(strings.NewReader(strings.TrimSpace(response.Message.Content)))
	decoder.DisallowUnknownFields()
	var verification AgentVerification
	if err := decoder.Decode(&verification); err != nil {
		return AgentVerification{}, fmt.Errorf("invalid critic JSON: %w", err)
	}
	if decoder.Decode(&struct{}{}) != io.EOF {
		return AgentVerification{}, errors.New("critic response must contain exactly one JSON object")
	}
	return verification, nil
}

func (o *masterOrchestrator) finalAnswer(candidate string) (string, bool, error) {
	verification, err := o.verify(candidate)
	if err != nil {
		if o.ctx.Err() != nil {
			return "Interrupted by the user.", false, nil
		}
		return "Answer verification failed: " + err.Error() + ". Submit the answer again.", false, nil
	}
	if !verification.Approved {
		feedback := strings.TrimSpace(verification.Feedback)
		if feedback == "" {
			feedback = "The candidate did not satisfy the objective or is not supported by the node results."
		}
		o.say("critic requested revision: %s", feedback)
		return "The independent critic rejected the candidate: " + feedback, false, nil
	}
	fmt.Fprintln(o.out, separatorLine())
	fmt.Fprintln(o.out, assistantLabel(), accent("[Master] candidate:"))
	fmt.Fprintln(o.out, candidate)
	// Kept even if the input is closed, so an unattended result is not lost.
	if err := o.writeArtifact("answer.md", candidate); err != nil {
		fmt.Fprintln(o.out, warn("Cannot store the candidate:"), err)
	}
	decision, err := promptLine(o.reader, "Accept [a], revise [r], or stop [s]: ")
	if err != nil {
		return "", false, err
	}
	switch strings.ToLower(decision) {
	case "a", "accept":
		o.status = orchestrationDone
		o.logEvent("final answer accepted")
		fmt.Fprintln(o.out, success("Orchestrator result accepted."))
		return "", true, nil
	case "r", "revise":
		text, err := promptLine(o.reader, "Revision feedback: ")
		if err != nil {
			return "", false, err
		}
		if text == "" {
			return "The user chose to revise but gave no feedback. Review the candidate and resubmit or continue the work.", false, nil
		}
		o.feedback = append(o.feedback, text)
		return "The user requested a revision: " + text, false, nil
	case "s", "stop":
		o.status = orchestrationStopped
		fmt.Fprintln(o.out, warn("Orchestrator stopped by user."))
		return "", true, nil
	}
	return "The user gave an unrecognized decision. Resubmit the answer.", false, nil
}

// cleanup cancels every run that has not finished so nothing keeps running on a
// node after the orchestration ends.
func (o *masterOrchestrator) cleanup() {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var wg sync.WaitGroup
	for _, run := range o.runs {
		if (run.node.finished() && run.node.status != masterNodeUnreachable) || run.node.run.ID == "" {
			continue
		}
		wg.Add(1)
		go func(run *masterRun) {
			defer wg.Done()
			var updated agentAPIRunResponse
			if err := run.node.call(ctx, http.MethodPost, run.node.runPath("/cancel"), nil, &updated); err == nil {
				run.node.update(updated)
				run.interrupted = o.ctx.Err() != nil
				fmt.Fprintln(o.out, warn("["+run.node.label+"] run cancelled."))
			}
		}(run)
	}
	wg.Wait()
}

func (o *masterOrchestrator) printRuns() {
	if len(o.runs) == 0 {
		return
	}
	fmt.Fprintln(o.out, separatorLine())
	fmt.Fprintln(o.out, accent("Dispatched runs:"))
	writer := tabwriter.NewWriter(o.out, 0, 0, 2, ' ', 0)
	for _, run := range o.runs {
		fmt.Fprintf(writer, "  %s\t%s\t%s\taccepted: %v\n", run.id, run.node.label, run.node.status, run.accepted)
	}
	writer.Flush()
}

// orchestrateMaster runs the LLM-driven orchestrator: the master's own model plans
// subtasks, dispatches them to nodes through their API, reviews the results, and
// returns a merged answer that is verified by a critic and approved by the user.
func orchestrateMaster(ctx context.Context, reader *bufio.Reader, nodes []*masterNode, objective string, out io.Writer) error {
	o := newMasterOrchestrator(ctx, reader, nodes, objective, out)
	if err := lockOrchestration(o.id); err != nil {
		// Without a saved state there is nothing to protect.
		fmt.Fprintln(out, warn("Cannot lock the orchestration:"), err)
	}
	defer unlockOrchestration(o.id)
	o.say("orchestration %s (/status shows progress)", o.id)
	o.logEvent("started: %s", objective)
	o.save()
	return o.run()
}

// findResumableOrchestration returns the named orchestration, or else the most
// recent one that did not finish.
func findResumableOrchestration(args []string) (*orchestrationState, error) {
	if len(args) > 0 {
		state, err := loadOrchestration(args[0])
		if err == nil && (state.Status == orchestrationDone || state.Status == orchestrationStopped) {
			err = fmt.Errorf("orchestration %s is already %s", state.ID, state.Status)
		}
		return state, err
	}
	for _, state := range listOrchestrations() {
		// "active" with no live owner means the master died before it could say otherwise.
		if (state.Status == orchestrationInterrupted || state.Status == orchestrationActive) && orchestrationOwner(state.ID) == 0 {
			return state, nil
		}
	}
	return nil, errors.New("no interrupted orchestration to resume")
}

// resumeMasterOrchestration reattaches to the runs of a saved orchestration and
// continues it. Its nodes must be in the -master list; their order may differ.
func resumeMasterOrchestration(ctx context.Context, reader *bufio.Reader, nodes []*masterNode, state *orchestrationState, out io.Writer) error {
	if err := lockOrchestration(state.ID); err != nil {
		return err
	}
	defer unlockOrchestration(state.ID)
	o := newMasterOrchestrator(ctx, reader, nodes, state.Objective, out)
	o.id, o.createdAt, o.autoAllow, o.nextRun = state.ID, state.CreatedAt, state.AutoAllow, state.NextRun
	o.feedback, o.messages, o.files, o.tasks = state.Feedback, state.Messages, state.Files, state.Tasks
	// The workers' folder the user approved for this orchestration still applies.
	o.opts.OutputDir = state.OutputDir

	for _, saved := range state.Runs {
		index := slices.IndexFunc(nodes, func(node *masterNode) bool { return node.base == saved.Node })
		if index < 0 {
			return fmt.Errorf("run %s belongs to %s, which is not in the -master list", saved.ID, saved.Node)
		}
		template := nodes[index]
		node := &masterNode{base: template.base, label: saved.ID + "@" + template.label, token: template.token, client: template.client, status: saved.Status}
		node.run = agentAPIRunResponse{ID: saved.RemoteID, Status: saved.Status, Error: saved.Error}
		o.runs = append(o.runs, &masterRun{
			id: saved.ID, alias: masterAlias(index), node: node, goal: saved.Goal, taskID: saved.TaskID,
			accepted: saved.Accepted, result: saved.Result, interrupted: saved.Interrupted, pending: saved.Pending,
		})
	}
	// Aliases follow the current node order.
	for _, task := range o.tasks {
		if task.NodeBase == "" {
			continue
		}
		index := slices.IndexFunc(nodes, func(node *masterNode) bool { return node.base == task.NodeBase })
		if index < 0 {
			return fmt.Errorf("task %s is pinned to %s, which is not in the -master list", task.ID, task.NodeBase)
		}
		task.Node = masterAlias(index)
	}
	o.say("resuming orchestration %s: %s", o.id, truncateMasterCell(dashboardText(o.objective), 200))
	o.logEvent("resumed")
	for _, run := range o.runs {
		switch {
		case run.pending != nil:
			if err := o.createRun(run); err != nil {
				run.pending = nil
				run.node.status, run.node.run.Error = masterNodeRejected, err.Error()
			}
		case run.accepted || run.node.run.ID == "" || (run.node.finished() && run.node.status != masterNodeUnreachable):
		default:
			run.node.status = agentRunning
			o.pollRun(run)
			// The master stopped after the node accepted but before saving it.
			if run.node.status == agentCompleted {
				run.accepted, run.result = true, run.node.run.FinalAnswer
				o.saveRunResult(run, run.result)
			}
		}
	}
	o.status = orchestrationActive
	o.add("user", "Observation:\nThe orchestration was interrupted and has been resumed. Check the RUN REGISTRY and TASK GRAPH before dispatching anything again.")
	o.save()
	return o.run()
}

// modelBackoff waits before retrying an unavailable orchestrator model.
func (o *masterOrchestrator) modelBackoff(delay time.Duration) {
	fmt.Fprintln(o.out, info("Retrying the orchestrator model in "+delay.String()+"."))
	select {
	case <-o.ctx.Done():
	case <-time.After(delay):
	}
}

// finish closes the orchestration. Runs are cancelled unless it was stopped by
// an error, in which case they keep working and /resume reattaches to them.
func (o *masterOrchestrator) finish() {
	if o.status == orchestrationActive {
		o.status = orchestrationInterrupted
	}
	if o.status != orchestrationInterrupted || o.ctx.Err() != nil {
		o.cleanup()
	} else if o.activeRuns("") > 0 {
		o.say("runs stay active on the nodes until they are resumed or reach their limits")
	}
	o.refreshTasks()
	o.printRuns()
	o.logEvent("ended: %s", o.status)
	o.save()
	if o.status == orchestrationInterrupted {
		o.say("continue later with /resume %s", o.id)
	}
}

func (o *masterOrchestrator) run() error {
	defer o.finish()
	ctx, out := o.ctx, o.out
	maxSteps := o.opts.MaxSteps
	if maxSteps == 0 {
		maxSteps = agentIterationLimit
	}
	strikes, segment := 0, 0
	var outage time.Time
	delay := masterRetryBaseBackoff
	for {
		if ctx.Err() != nil {
			fmt.Fprintln(out, warn("Master stopped."))
			return nil
		}
		if segment >= maxSteps {
			decision, err := promptLine(o.reader, "Iteration budget reached. Continue [c] or stop [s]: ")
			if err != nil {
				return err
			}
			switch strings.ToLower(decision) {
			case "c", "continue":
				segment = 0
			case "s", "stop":
				o.status = orchestrationStopped
				return nil
			default:
				fmt.Fprintln(out, warn("Choose c or s."))
			}
			continue
		}
		segment++

		o.refreshTasks()
		system, err := o.systemPrompt()
		if err != nil {
			return err
		}
		response, err := callOllamaMessageWithRetry(ctx, "master", o.window(system), true, thinkingEnabled)
		if err != nil {
			if ctx.Err() != nil {
				continue
			}
			fmt.Fprintln(out, warn("Orchestrator model request failed:"), err)
			// An outage is waited out for NodeWait; other failures are strikes.
			if isRetryableOllamaTransportError(err) {
				if outage.IsZero() {
					outage = time.Now()
				}
				if time.Since(outage) >= o.opts.NodeWait {
					return fmt.Errorf("orchestrator model unavailable for %s: %w", o.opts.NodeWait, err)
				}
				segment--
				o.modelBackoff(delay)
				delay = min(2*delay, masterRetryMaxBackoff)
				continue
			}
			strikes++
			if strikes >= masterMaxStrikes {
				return fmt.Errorf("orchestrator model failed %d times in a row: %w", strikes, err)
			}
			continue
		}
		outage, delay = time.Time{}, masterRetryBaseBackoff
		raw := strings.TrimSpace(response.Message.Content)
		action, err := parseMasterAction(raw)
		if err != nil {
			strikes++
			fmt.Fprintln(out, warn("Orchestrator returned an invalid action:"), err)
			o.add("assistant", raw)
			o.add("user", "Invalid action: "+err.Error()+". Return exactly one valid JSON action from the schemas.")
			if strikes >= masterMaxStrikes {
				return fmt.Errorf("orchestrator returned %d invalid actions in a row", strikes)
			}
			continue
		}
		strikes = 0
		o.add("assistant", raw)
		observation, done, err := o.execute(action)
		if err != nil {
			return err
		}
		if done {
			return nil
		}
		o.add("user", "Observation:\n"+truncateMasterText(observation, masterObservationLimit))
		o.save()
	}
}
