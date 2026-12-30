package main

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"
)

const maxAgentAPIRequestSize = 1 << 20

type agentAPI struct {
	mu   sync.RWMutex
	runs map[string]*apiAgentRun
	// createMu serializes orchestrated creation so a retried request cannot
	// start a second run.
	createMu sync.Mutex
	// owner is the listen address recorded on orchestrated runs.
	owner string
}

type apiAgentRun struct {
	mu      sync.Mutex
	session *agentSession
	running bool
}

type agentAPIUsage struct {
	TotalTokens     *int64   `json:"totalTokens,omitempty"`
	Partial         bool     `json:"partial,omitempty"`
	TokensPerSecond *float64 `json:"tokensPerSecond,omitempty"`
}

type agentAPIRunResponse struct {
	Usage      *agentAPIUsage    `json:"usage,omitempty"`
	ModelCalls []modelCallMetric `json:"modelCalls,omitempty"`
	ID         string            `json:"id"`
	// SessionID names the persisted snapshot at ~/.recon/agent_runs/<sessionId>.json.
	SessionID           string          `json:"sessionId"`
	GoalSpec            AgentGoalSpec   `json:"goalSpec"`
	Status              AgentRunStatus  `json:"status"`
	Iteration           int             `json:"iteration"`
	SegmentIteration    int             `json:"segmentIteration"`
	MaxIterations       int             `json:"maxIterations"`
	StartedAt           time.Time       `json:"startedAt"`
	UpdatedAt           time.Time       `json:"updatedAt"`
	CompletedAt         time.Time       `json:"completedAt,omitempty"`
	FinalAnswer         string          `json:"finalAnswer,omitempty"`
	Error               string          `json:"error,omitempty"`
	Events              []AgentEvent    `json:"events"`
	Plan                []AgentPlanStep `json:"plan,omitempty"`
	AvailableCommands   []string        `json:"availableCommands"`
	UnavailableCommands []string        `json:"unavailableCommands,omitempty"`
	WritableRoots       []string        `json:"writableRoots,omitempty"`
	AvailableSkills     []SkillMetadata `json:"availableSkills,omitempty"`
	ActiveSkills        []SkillMetadata `json:"activeSkills,omitempty"`
}

type agentAPIFeedbackRequest struct {
	Feedback string `json:"feedback"`
}

func newAgentAPI() *agentAPI {
	return &agentAPI{runs: make(map[string]*apiAgentRun)}
}

// evictExpiredRuns drops runs that reached a terminal status
// (completed/failed/cancelled/limit_reached) more than agentAPIRetentionMinutes
// ago. Active and waiting-for-input/approval runs are never eligible: their
// AgentRun.CompletedAt stays zero until finishAgentRun sets it. The on-disk
// snapshot at ~/.recon/agent_runs/<id>.json remains the audit record — the API
// never reloads snapshots after a restart anyway — so this only bounds process
// memory, without changing any request/response shape.
func (api *agentAPI) evictExpiredRuns() {
	retention := time.Duration(agentAPIRetentionMinutes) * time.Minute
	if retention <= 0 {
		return
	}

	api.mu.RLock()
	entries := make(map[string]*apiAgentRun, len(api.runs))
	for id, entry := range api.runs {
		entries[id] = entry
	}
	api.mu.RUnlock()

	now := time.Now().UTC()
	var expired []string
	for id, entry := range entries {
		run := entry.session.agentSnapshot()
		if run == nil || run.CompletedAt.IsZero() {
			continue
		}
		if now.Sub(run.CompletedAt) >= retention {
			expired = append(expired, id)
		}
	}
	if len(expired) == 0 {
		return
	}

	api.mu.Lock()
	for _, id := range expired {
		delete(api.runs, id)
	}
	api.mu.Unlock()
}

func (api *agentAPI) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/api/health", api.handleHealth)
	mux.HandleFunc("/api/agent/runs", api.handleRuns)
	mux.HandleFunc("/api/agent/runs/", api.handleRun)
	return mux
}

// requireAPIToken rejects requests lacking the expected bearer token. Both values
// are hashed first so the comparison is constant-time regardless of length.
func requireAPIToken(token string, next http.Handler) http.Handler {
	expected := sha256.Sum256([]byte(token))
	return http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		provided, ok := strings.CutPrefix(request.Header.Get("Authorization"), "Bearer ")
		actual := sha256.Sum256([]byte(provided))
		if !ok || provided == "" || subtle.ConstantTimeCompare(expected[:], actual[:]) != 1 {
			response.Header().Set("WWW-Authenticate", "Bearer")
			writeAgentAPIError(response, http.StatusUnauthorized, "unauthorized")
			return
		}
		next.ServeHTTP(response, request)
	})
}

func isLoopbackAddress(address string) bool {
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return false
	}
	return isLoopbackHost(host)
}

func runAgentAPIServer(address string) error {
	api := newAgentAPI()
	api.owner = address
	handler := api.handler()
	if agentAPIToken != "" {
		handler = requireAPIToken(agentAPIToken, handler)
	} else if !isLoopbackAddress(address) {
		fmt.Println(warn(fmt.Sprintf("Warning: the API at %s is reachable beyond loopback without authentication and can execute commands. Set RECON_API_TOKEN or bind to 127.0.0.1.", address)))
	}
	server := &http.Server{
		Addr:              address,
		Handler:           handler,
		ReadHeaderTimeout: 5 * time.Second,
		IdleTimeout:       time.Minute,
	}
	// Listen before restoring, so a second process on a busy port resumes nothing.
	listener, err := net.Listen("tcp", address)
	if err != nil {
		return err
	}
	if restored := api.restoreOrchestratedRuns(address); restored > 0 {
		fmt.Println(info(fmt.Sprintf("Restored %d orchestrated run(s) after restart.", restored)))
	}
	fmt.Printf("recon %s - Agent API listening on http://%s\n", version, address)
	if agentAPIToken != "" {
		fmt.Println(info("Bearer token authentication is enabled (RECON_API_TOKEN)."))
	}
	return server.Serve(listener)
}

func (api *agentAPI) handleHealth(response http.ResponseWriter, request *http.Request) {
	if request.Method != http.MethodGet {
		writeAgentAPIError(response, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	writeAgentAPIJSON(response, http.StatusOK, map[string]string{"status": "ok"})
}

func (api *agentAPI) handleRuns(response http.ResponseWriter, request *http.Request) {
	if request.URL.Path != "/api/agent/runs" {
		writeAgentAPIError(response, http.StatusNotFound, "not found")
		return
	}
	if request.Method != http.MethodPost {
		writeAgentAPIError(response, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	api.evictExpiredRuns()

	var agentRequest AgentRequest
	if err := decodeAgentAPIJSON(response, request, &agentRequest); err != nil {
		writeAgentAPIError(response, http.StatusBadRequest, err.Error())
		return
	}
	if o := agentRequest.Orchestration; o != nil {
		api.createMu.Lock()
		defer api.createMu.Unlock()
		if existing := api.findOrchestrationRequest(o.RequestID); existing != nil {
			writeAgentAPIJSON(response, http.StatusAccepted, newAgentAPIRunResponse(existing.session.agentSnapshot()))
			return
		}
		o.Owner = api.owner
	}
	session, err := newTerminalAgentSession(agentRequest)
	if err != nil {
		writeAgentAPIError(response, http.StatusBadRequest, err.Error())
		return
	}
	session.usage = &runUsage{}
	session.eventSink = func(event AgentEvent) {
		if event.Kind == "warning" {
			fmt.Fprintf(os.Stderr, "[AGENT] session=%s warning: %s\n", session.ID, event.Text)
		}
	}
	entry := &apiAgentRun{session: session}
	run := session.agentSnapshot()

	api.mu.Lock()
	api.runs[run.ID] = entry
	api.mu.Unlock()
	entry.start()

	writeAgentAPIJSON(response, http.StatusAccepted, newAgentAPIRunResponse(session.agentSnapshot()))
}

func (api *agentAPI) handleRun(response http.ResponseWriter, request *http.Request) {
	api.evictExpiredRuns()
	path := strings.TrimPrefix(request.URL.Path, "/api/agent/runs/")
	parts := strings.Split(strings.Trim(path, "/"), "/")
	if len(parts) == 0 || parts[0] == "" || len(parts) > 2 {
		writeAgentAPIError(response, http.StatusNotFound, "not found")
		return
	}

	api.mu.RLock()
	entry, ok := api.runs[parts[0]]
	api.mu.RUnlock()
	if !ok {
		writeAgentAPIError(response, http.StatusNotFound, "agent run not found")
		return
	}

	action := ""
	if len(parts) == 2 {
		action = parts[1]
	}
	switch {
	case request.Method == http.MethodGet && action == "":
		writeAgentAPIJSON(response, http.StatusOK, newAgentAPIRunResponse(entry.session.agentSnapshot()))
	case request.Method == http.MethodGet && action == "files":
		run := entry.session.agentSnapshot()
		if run.Orchestration == nil {
			writeAgentAPIError(response, http.StatusNotFound, "not found")
			return
		}
		writeAgentAPIJSON(response, http.StatusOK, agentRunFiles(run))
	case request.Method == http.MethodPost && action == "feedback":
		api.handleFeedback(response, request, entry)
	case request.Method == http.MethodPost && action == "approve":
		api.handleApprove(response, entry)
	case request.Method == http.MethodPost && action == "continue":
		api.handleContinue(response, entry)
	case request.Method == http.MethodPost && action == "cancel":
		api.handleCancel(response, entry)
	default:
		writeAgentAPIError(response, http.StatusMethodNotAllowed, "method not allowed")
	}
}

func (api *agentAPI) handleFeedback(response http.ResponseWriter, request *http.Request, entry *apiAgentRun) {
	var feedbackRequest agentAPIFeedbackRequest
	if err := decodeAgentAPIJSON(response, request, &feedbackRequest); err != nil {
		writeAgentAPIError(response, http.StatusBadRequest, err.Error())
		return
	}
	if strings.TrimSpace(feedbackRequest.Feedback) == "" {
		writeAgentAPIError(response, http.StatusBadRequest, "feedback is required")
		return
	}

	entry.mu.Lock()
	run := entry.session.agentSnapshot()
	if run.Status != agentWaitingInput && run.Status != agentWaitingApproval {
		entry.mu.Unlock()
		writeAgentAPIError(response, http.StatusConflict, "agent is not waiting for feedback")
		return
	}
	resumeAgent(entry.session, feedbackRequest.Feedback)
	persistOrchestratedResume(entry.session)
	entry.mu.Unlock()
	entry.start()
	writeAgentAPIJSON(response, http.StatusAccepted, newAgentAPIRunResponse(entry.session.agentSnapshot()))
}

func (api *agentAPI) handleContinue(response http.ResponseWriter, entry *apiAgentRun) {
	entry.mu.Lock()
	if entry.session.agentSnapshot().Status != agentWaitingContinue {
		entry.mu.Unlock()
		writeAgentAPIError(response, http.StatusConflict, "agent is not waiting for continuation")
		return
	}
	resumeAgent(entry.session, "")
	persistOrchestratedResume(entry.session)
	entry.mu.Unlock()
	entry.start()
	writeAgentAPIJSON(response, http.StatusAccepted, newAgentAPIRunResponse(entry.session.agentSnapshot()))
}

func (api *agentAPI) handleApprove(response http.ResponseWriter, entry *apiAgentRun) {
	entry.mu.Lock()
	defer entry.mu.Unlock()
	run := entry.session.agentSnapshot()
	if run.Status != agentWaitingApproval {
		writeAgentAPIError(response, http.StatusConflict, "agent is not waiting for approval")
		return
	}
	finishAgent(entry.session, agentCompleted, run.FinalAnswer, "")
	if err := entry.session.persist(); err != nil {
		writeAgentAPIError(response, http.StatusInternalServerError, err.Error())
		return
	}
	writeAgentAPIJSON(response, http.StatusOK, newAgentAPIRunResponse(entry.session.agentSnapshot()))
}

func (api *agentAPI) handleCancel(response http.ResponseWriter, entry *apiAgentRun) {
	entry.mu.Lock()
	defer entry.mu.Unlock()
	run := entry.session.agentSnapshot()
	if run.Status != agentRunning && run.Status != agentWaitingInput && run.Status != agentWaitingApproval && run.Status != agentWaitingContinue {
		writeAgentAPIError(response, http.StatusConflict, "agent run is already finished")
		return
	}
	entry.session.cancelAgentRun()
	finishAgent(entry.session, agentCancelled, "", "cancelled through API")
	if err := entry.session.persist(); err != nil {
		writeAgentAPIError(response, http.StatusInternalServerError, err.Error())
		return
	}
	writeAgentAPIJSON(response, http.StatusOK, newAgentAPIRunResponse(entry.session.agentSnapshot()))
}

func (entry *apiAgentRun) start() {
	entry.mu.Lock()
	if entry.running {
		entry.mu.Unlock()
		return
	}
	run := entry.session.agentSnapshot()
	if run == nil || run.Status != agentRunning {
		entry.mu.Unlock()
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), run.segmentTimeout())
	entry.session.mu.Lock()
	entry.session.agentCancel = cancel
	entry.session.mu.Unlock()
	entry.running = true
	entry.mu.Unlock()

	go func() {
		runAgent(ctx, entry.session)
		entry.mu.Lock()
		entry.running = false
		current := entry.session.agentSnapshot()
		restart := current != nil && current.Status == agentRunning && ctx.Err() == nil
		if current != nil && current.Status == agentRunning && ctx.Err() != nil {
			stopAgentOnContext(entry.session, ctx.Err())
		}
		entry.mu.Unlock()
		cancel()
		if restart {
			entry.start()
		}
	}()
}

// persistOrchestratedResume saves a resume decision immediately, so it survives a
// node restart that happens before the next action.
func persistOrchestratedResume(sess *agentSession) {
	if run := sess.agentSnapshot(); run.Orchestration != nil {
		if err := sess.persist(); err != nil {
			logAgentError(sess.ID, err)
		}
	}
}

func newAgentAPIRunResponse(run *AgentRun) agentAPIRunResponse {
	var usage *agentAPIUsage
	if c := run.usageTotal; run.Status == agentCompleted && c.inputs+c.outputs > 0 {
		usage = &agentAPIUsage{TotalTokens: new(c.in + c.out), Partial: c.inputs+c.outputs < 2*c.calls}
		if c.duration > 0 {
			usage.TokensPerSecond = new(float64(c.measured) / c.duration.Seconds())
		}
	}
	return agentAPIRunResponse{
		Usage:               usage,
		ID:                  run.ID,
		SessionID:           run.SessionID,
		GoalSpec:            run.GoalSpec,
		Status:              run.Status,
		Iteration:           run.Iteration,
		SegmentIteration:    run.SegmentIteration,
		MaxIterations:       run.MaxIterations,
		StartedAt:           run.StartedAt,
		UpdatedAt:           run.UpdatedAt,
		CompletedAt:         run.CompletedAt,
		FinalAnswer:         run.FinalAnswer,
		Error:               run.Error,
		Events:              run.Events,
		ModelCalls:          run.ModelCalls,
		Plan:                run.Plan,
		AvailableCommands:   run.AvailableCommands,
		UnavailableCommands: run.UnavailableCommands,
		WritableRoots:       append([]string(nil), run.WritableRoots...),
		AvailableSkills:     append([]SkillMetadata(nil), run.AvailableSkills...),
		ActiveSkills:        agentSkillMetadata(run.ActiveSkills),
	}
}

func decodeAgentAPIJSON(response http.ResponseWriter, request *http.Request, destination any) error {
	defer request.Body.Close()
	decoder := json.NewDecoder(http.MaxBytesReader(response, request.Body, maxAgentAPIRequestSize))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(destination); err != nil {
		return fmt.Errorf("invalid JSON request: %w", err)
	}
	if err := decoder.Decode(&struct{}{}); err != io.EOF {
		return errors.New("request must contain exactly one JSON object")
	}
	return nil
}

func writeAgentAPIError(response http.ResponseWriter, status int, message string) {
	writeAgentAPIJSON(response, status, map[string]string{"error": message})
}

func writeAgentAPIJSON(response http.ResponseWriter, status int, value any) {
	response.Header().Set("Content-Type", "application/json")
	response.WriteHeader(status)
	_ = json.NewEncoder(response).Encode(value)
}
