package main

// Worker-side support for long-running runs dispatched by a master orchestrator.
// Everything here applies only to runs that carry AgentOrchestration; terminal
// runs, plain API runs and /broadcast never set it.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	maxOrchestrationTimeout       = 24 * time.Hour
	maxOrchestrationContextTokens = 128 << 10
	maxOrchestrationRequestID     = 128
)

type AgentOrchestration struct {
	// RequestID makes run creation idempotent, so the master can retry safely.
	RequestID             string `json:"requestId"`
	SegmentTimeoutSeconds int    `json:"segmentTimeoutSeconds,omitempty"`
	ContextTokens         int    `json:"contextTokens,omitempty"`
	// Owner is the listen address of the node that runs it, set by that node, so
	// nodes sharing a home directory never restore each other's runs.
	Owner string `json:"owner,omitempty"`
}

func validateAgentOrchestration(o *AgentOrchestration) error {
	switch {
	case o == nil:
		return nil
	case o.RequestID == "" || len(o.RequestID) > maxOrchestrationRequestID:
		return fmt.Errorf("orchestration.requestId must be 1-%d bytes", maxOrchestrationRequestID)
	case o.SegmentTimeoutSeconds < 0 || o.SegmentTimeoutSeconds > int(maxOrchestrationTimeout/time.Second):
		return fmt.Errorf("orchestration.segmentTimeoutSeconds must be between 0 and %d", int(maxOrchestrationTimeout/time.Second))
	case o.ContextTokens < 0 || o.ContextTokens > maxOrchestrationContextTokens:
		return fmt.Errorf("orchestration.contextTokens must be between 0 and %d", maxOrchestrationContextTokens)
	}
	return nil
}

func (run *AgentRun) segmentTimeout() time.Duration {
	if o := run.Orchestration; o != nil && o.SegmentTimeoutSeconds > 0 {
		return time.Duration(o.SegmentTimeoutSeconds) * time.Second
	}
	return agentRunTimeout
}

func (run *AgentRun) contextTokens() int {
	if o := run.Orchestration; o != nil && o.ContextTokens > 0 {
		return o.ContextTokens
	}
	return agentContextTokens
}

// stopAgentOnContext ends a segment whose context is done. An orchestrated run
// that hits its deadline is checkpointed for the master to continue instead of
// losing its work.
func stopAgentOnContext(sess *agentSession, cause error) {
	run := sess.agentSnapshot()
	timedOut := errors.Is(cause, context.DeadlineExceeded)
	if timedOut && run != nil && run.Orchestration != nil {
		sess.mu.Lock()
		if sess.AgentRun.Status != agentRunning {
			sess.mu.Unlock()
			return
		}
		sess.AgentRun.Status = agentWaitingContinue
		sess.AgentRun.UpdatedAt = time.Now().UTC()
		sess.AwaitingDecision = true
		sess.mu.Unlock()
		sess.appendAgentEvent(AgentEvent{Kind: "status", Text: "Segment time limit reached; work is checkpointed. Continue or cancel."})
		if err := sess.persist(); err != nil {
			logAgentError(sess.ID, err)
		}
		return
	}
	status := agentCancelled
	if timedOut {
		status = agentLimitReached
	}
	finishAgent(sess, status, "", cause.Error())
}

type agentRunFile struct {
	Name    string `json:"name"`
	Content string `json:"content"`
}

type agentRunFilesResponse struct {
	Files   []agentRunFile `json:"files"`
	Skipped []string       `json:"skipped,omitempty"`
}

// readWrittenFile re-reads a file the run wrote, refusing anything that has since
// become a symlink, a non-regular file or left the writable roots.
func readWrittenFile(run *AgentRun, path string) (name, content string, err error) {
	info, err := os.Lstat(path)
	if err != nil {
		return "", "", err
	}
	if !info.Mode().IsRegular() || info.Size() > agentMaxWriteSize {
		return "", "", errors.New("not a regular file within the size limit")
	}
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		return "", "", err
	}
	for _, root := range run.WritableRoots {
		relative, relErr := filepath.Rel(root, resolved)
		if relErr != nil || !filepath.IsLocal(relative) {
			continue
		}
		data, err := os.ReadFile(resolved)
		if err != nil {
			return "", "", err
		}
		return filepath.ToSlash(relative), string(data), nil
	}
	return "", "", errors.New("outside the writable roots")
}

func agentRunFiles(run *AgentRun) agentRunFilesResponse {
	result := agentRunFilesResponse{Files: []agentRunFile{}}
	seen := make(map[string]bool)
	total := 0
	for _, event := range run.Events {
		if event.Kind != "observation" || event.Action != "write_file" || !event.Success || seen[event.Path] {
			continue
		}
		seen[event.Path] = true
		name, content, err := readWrittenFile(run, event.Path)
		if err == nil && total+len(content) > agentMaxWriteBytes {
			err = errors.New("total size limit reached")
		}
		if err != nil {
			result.Skipped = append(result.Skipped, event.Path+": "+err.Error())
			continue
		}
		total += len(content)
		result.Files = append(result.Files, agentRunFile{Name: name, Content: content})
	}
	return result
}

func (api *agentAPI) findOrchestrationRequest(requestID string) *apiAgentRun {
	api.mu.RLock()
	defer api.mu.RUnlock()
	for _, entry := range api.runs {
		if run := entry.session.agentSnapshot(); run != nil && run.Orchestration != nil && run.Orchestration.RequestID == requestID {
			return entry
		}
	}
	return nil
}

// restoreOrchestratedRuns reloads this node's orchestrated runs from their
// snapshots after a restart and resumes the ones that were running.
func (api *agentAPI) restoreOrchestratedRuns(owner string) int {
	home, err := reconHomeDir()
	if err != nil {
		return 0
	}
	paths, _ := filepath.Glob(filepath.Join(home, "agent_runs", "*.json"))
	retention := time.Duration(agentAPIRetentionMinutes) * time.Minute
	if retention <= 0 {
		retention = 24 * time.Hour
	}
	restored := 0
	for _, path := range paths {
		data, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		var state persistedAgentState
		if err := json.Unmarshal(data, &state); err != nil {
			continue
		}
		run := state.Run
		if run == nil || run.Orchestration == nil || run.Orchestration.Owner != owner || state.SessionID == "" {
			continue
		}
		if !run.CompletedAt.IsZero() && time.Since(run.CompletedAt) >= retention {
			continue
		}
		sess := restoreAgentSession(state)
		entry := &apiAgentRun{session: sess}
		api.mu.Lock()
		api.runs[run.ID] = entry
		api.mu.Unlock()
		restored++
		entry.start()
	}
	return restored
}

func restoreAgentSession(state persistedAgentState) *agentSession {
	run := state.Run
	sess := &agentSession{
		ID:              state.SessionID,
		Messages:        state.Messages,
		Stats:           state.Stats,
		CreatedAt:       run.StartedAt,
		AgentGoal:       run.Goal,
		CommandCount:    state.Stats.CommandsRun,
		ThinkingEnabled: thinkingEnabled,
		AgentRun:        run,
		usage:           &runUsage{},
		skillCatalog:    append([]AgentSkill(nil), run.ActiveSkills...),
		AgentMode:       run.CompletedAt.IsZero(),
	}
	if !run.SkillsDisabled && !run.ManualSkills {
		if skills, _, err := discoverAgentSkills(); err == nil {
			sess.skillCatalog = skills
		} else {
			log.Printf("[orchestration][%s] skills unavailable after restart: %v", run.ID, err)
		}
	}
	for i := range run.Events {
		event := &run.Events[i]
		if event.Kind == "observation" && event.Action == "write_file" && event.Success {
			if _, content, err := readWrittenFile(run, event.Path); err == nil {
				event.FileContent = content
			}
		}
	}
	sess.AwaitingDecision = run.Status == agentWaitingApproval || run.Status == agentWaitingInput || run.Status == agentWaitingContinue
	sess.eventSink = func(event AgentEvent) {
		if event.Kind == "warning" {
			fmt.Fprintf(os.Stderr, "[AGENT] session=%s warning: %s\n", sess.ID, event.Text)
		}
	}
	if run.Status == agentRunning {
		note := "The node restarted. Background jobs started before the restart are lost."
		if n := len(run.Events); n > 0 && run.Events[n-1].Kind == "action" {
			note += " The last action (" + strings.TrimSpace(run.Events[n-1].Action+" "+run.Events[n-1].Command) + ") was in progress and may or may not have completed; verify before repeating it."
		}
		sess.appendAgentEvent(AgentEvent{Kind: "warning", Text: "Run restored after a node restart."})
		sess.appendAgentEvent(AgentEvent{Kind: "observation", Action: "restart", Text: note})
	}
	return sess
}
