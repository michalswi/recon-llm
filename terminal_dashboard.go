package main

import (
	"context"
	"fmt"
	"io"
	"log"
	"os"
	"strings"
	"sync"
	"text/tabwriter"
	"time"
)

type tokenCounts struct {
	calls, inputs, outputs int
	in, out, measured      int64
	duration               time.Duration
}

func (c *tokenCounts) add(r ChatResponse) {
	c.calls++
	if r.PromptEvalCount != nil && *r.PromptEvalCount >= 0 {
		c.in += *r.PromptEvalCount
		c.inputs++
	}
	if r.EvalCount != nil && *r.EvalCount >= 0 {
		c.out += *r.EvalCount
		c.outputs++
		if r.EvalDuration > 0 {
			c.measured += *r.EvalCount
			c.duration += r.EvalDuration
		}
	}
}

func (c tokenCounts) rate() string {
	if c.duration == 0 {
		return "n/a"
	}
	return fmt.Sprintf("%.2f", float64(c.measured)/c.duration.Seconds())
}

func tokenValue(value int64, reported, calls int) string {
	if reported == 0 {
		return "n/a"
	}
	if reported < calls {
		return fmt.Sprintf("%d+", value)
	}
	return fmt.Sprint(value)
}

func (c tokenCounts) tokens() string {
	return tokenValue(c.in+c.out, c.inputs+c.outputs, 2*c.calls)
}

type runUsage struct {
	worker, critic, summary, total tokenCounts
	lastPrompt                     *int64
}

var terminalUsage runUsage

func (u *runUsage) record(origin string, r ChatResponse) {
	switch {
	case strings.HasPrefix(origin, "agent-critic:"):
		u.critic.add(r)
	case strings.HasPrefix(origin, "agent-summary:"):
		u.summary.add(r)
	default:
		u.worker.add(r)
	}
	u.total.add(r)
	u.lastPrompt = r.PromptEvalCount
}

func printUsage(out io.Writer, u runUsage) {
	if u.total.calls == 0 {
		fmt.Fprintln(out, "No successful model calls yet.")
		return
	}
	w := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "Tokens\tCalls\tInput\tOutput\tTotal\tGen tok/s")
	row := func(name string, c tokenCounts) {
		fmt.Fprintf(w, "%s\t%d\t%s\t%s\t%s\t%s\n", name, c.calls, tokenValue(c.in, c.inputs, c.calls), tokenValue(c.out, c.outputs, c.calls), c.tokens(), c.rate())
	}
	row("Worker", u.worker)
	row("Critic", u.critic)
	row("Compaction", u.summary)
	row("Total", u.total)
	w.Flush()
	context := "n/a"
	if u.lastPrompt != nil && *u.lastPrompt >= 0 {
		context = fmt.Sprintf("%d tokens", *u.lastPrompt)
		if ollamaNumCtx > 0 {
			context = fmt.Sprintf("%d/%d (%.1f%%)", *u.lastPrompt, ollamaNumCtx, 100*float64(*u.lastPrompt)/float64(ollamaNumCtx))
		}
	}
	fmt.Fprintf(out, "Last prompt context: %s | + partial counts, n/a unavailable\n", context)
}

func interactiveOutput(out io.Writer) bool {
	if out != os.Stdout || os.Getenv("TERM") == "dumb" {
		return false
	}
	for _, f := range []*os.File{os.Stdin, os.Stdout} {
		stat, err := f.Stat()
		if err != nil || stat.Mode()&os.ModeCharDevice == 0 {
			return false
		}
	}
	return true
}

func dashboardText(s string) string {
	return strings.Join(strings.Fields(sanitizeRemoteText(s)), " ")
}

func planProgress(plan []AgentPlanStep) string {
	if len(plan) == 0 {
		return "-"
	}
	done := 0
	for _, step := range plan {
		if step.Status == "completed" {
			done++
		}
	}
	return fmt.Sprintf("%d/%d", done, len(plan))
}

func printPlan(out io.Writer, plan []AgentPlanStep) {
	fmt.Fprintf(out, "Plan: %s completed  [>] next pending\n", planProgress(plan))
	next := true
	for _, step := range plan {
		mark := " "
		if step.Status == "completed" {
			mark = "x"
		} else if next {
			mark, next = ">", false
		}
		fmt.Fprintf(out, "  [%s] %d. %s\n", mark, step.ID, dashboardText(step.Description))
	}
}

func printRunCard(out io.Writer, run *AgentRun, u runUsage) {
	tools, failures, revisions := 0, 0, 0
	for _, e := range run.Events {
		switch e.Kind {
		case "action":
			switch e.Action {
			case "run_command", "run_command_bg", "check_job", "get_job", "cancel_job", "list_jobs", "load_skill", "list_directory", "search_files", "write_file":
				tools++
			}
		case "observation":
			switch e.Action {
			case "run_command", "check_job", "get_job", "load_skill", "list_directory", "search_files", "write_file":
				if !e.Success {
					failures++
				}
			}
		case "error":
			failures++
		case "verification":
			revisions++
		}
	}
	end := run.CompletedAt
	if end.IsZero() {
		end = time.Now()
	}
	fmt.Fprintln(out, separatorLine())
	fmt.Fprintf(out, "Run summary | %s | %s | %s\n", run.Status, end.Sub(run.StartedAt).Round(time.Millisecond), run.ID)
	fmt.Fprintf(out, "Iterations %d | Plan %s | Tools %d | Failures %d | Revisions %d\n", run.Iteration, planProgress(run.Plan), tools, failures, revisions)
	fmt.Fprintf(out, "%s | %d model calls | %s tokens | %s tok/s | /usage\n", dashboardText(modelName), u.total.calls, u.total.tokens(), u.total.rate())
	fmt.Fprintln(out, separatorLine())
}

const clearStatus = "\r\x1b[2K"

type statusLog struct {
	mu  *sync.Mutex
	out io.Writer
}

func (l statusLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	fmt.Print(clearStatus)
	return l.out.Write(p)
}

func drawStatus(sess *agentSession) {
	sess.mu.Lock()
	run := sess.AgentRun
	id, start, iter, limit := run.ID, run.StartedAt, run.SegmentIteration, run.MaxIterations
	plan, tokens := planProgress(run.Plan), sess.usage.total.tokens()
	sess.mu.Unlock()
	active := 0
	for _, job := range jobStore.listBySession(sess.ID) {
		if job.RunID == id && job.Status == "running" {
			active++
		}
	}
	line := fmt.Sprintf("%s | iter %d/%d | %s tok | jobs %d | plan %s | %s", time.Since(start).Truncate(time.Second), iter, limit, tokens, active, plan, dashboardText(modelName))
	width := platformTerminalWidth(int(os.Stdout.Fd()))
	fmt.Print(clearStatus, dimText(fmt.Sprintf("%.*s", max(0, width-1), line)))
}

func runWithStatus(ctx context.Context, sess *agentSession) {
	var mu sync.Mutex
	previous := sess.eventSink
	sess.eventSink = func(e AgentEvent) {
		mu.Lock()
		defer mu.Unlock()
		fmt.Print(clearStatus)
		if e.Kind == "plan" {
			printPlan(os.Stdout, sess.agentSnapshot().Plan)
		} else {
			previous(e)
		}
		drawStatus(sess)
	}
	writer := log.Writer()
	if writer == os.Stderr {
		log.SetOutput(statusLog{&mu, writer})
		defer log.SetOutput(writer)
	}
	stop, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		ticker := time.NewTicker(time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-stop:
				return
			case <-ticker.C:
				mu.Lock()
				drawStatus(sess)
				mu.Unlock()
			}
		}
	}()
	defer func() {
		close(stop)
		<-done
		sess.eventSink = previous
		fmt.Print(clearStatus)
	}()
	runAgent(ctx, sess)
}

func (n *masterNode) printFinalUsage(out io.Writer) {
	run := n.run
	if run.Status != agentCompleted {
		return
	}
	tokens, speed, elapsed := "n/a", "n/a", "n/a"
	if u := run.Usage; u != nil {
		if u.TotalTokens != nil && *u.TotalTokens >= 0 {
			tokens = fmt.Sprint(*u.TotalTokens)
			if u.Partial {
				tokens += "+"
			}
		}
		if u.TokensPerSecond != nil && *u.TokensPerSecond >= 0 {
			speed = fmt.Sprintf("%.2f", *u.TokensPerSecond)
		}
	}
	if !run.StartedAt.IsZero() && !run.CompletedAt.Before(run.StartedAt) {
		elapsed = run.CompletedAt.Sub(run.StartedAt).Round(time.Millisecond).String()
	}
	line := fmt.Sprintf("%s | %d iterations | %s tokens | %s tok/s | %s", dashboardText(n.label), run.Iteration, tokens, speed, elapsed)
	if interactiveOutput(out) {
		line = dimText(line)
	}
	fmt.Fprintln(out, line)
}

func showMasterDashboard(out io.Writer, nodes []*masterNode) {
	if interactiveOutput(out) {
		printMasterDashboard(out, nodes)
	}
}

func printMasterDashboard(out io.Writer, nodes []*masterNode) {
	width := 16
	for _, node := range nodes {
		width = max(width, min(32, len([]rune(dashboardText(node.label)))))
	}
	format := func(label, status, iter, plan, result string) string {
		return fmt.Sprintf("  %-*.32s  %-16.20s  %7s  %5s  %-14.14s", width, label, status, iter, plan, result)
	}
	if len(nodes) > 0 && nodes[0].lastDashboard == "" {
		fmt.Fprintln(out, dimText(format("Node", "Status", "Iter", "Plan", "Result")+"  Latency"))
	}
	for _, node := range nodes {
		run := node.run
		iter := fmt.Sprint(run.Iteration)
		if run.MaxIterations > 0 {
			iter = fmt.Sprintf("%d/%d", run.SegmentIteration, run.MaxIterations)
		}
		result := "-"
		switch {
		case node.failures > 0 || run.Error != "" || node.errText != "":
			result = "error"
		case run.FinalAnswer != "":
			result = "answer"
		case len(run.Events) > 0:
			result = dashboardText(run.Events[len(run.Events)-1].Kind)
		}
		status, plan := dashboardText(string(node.status)), planProgress(run.Plan)
		progress := strings.Join([]string{status, iter, plan, result}, "\t")
		if progress == node.lastDashboard {
			continue
		}
		node.lastDashboard = progress
		row := format(dashboardText(node.label), status, iter, plan, result)
		fmt.Fprintln(out, dimText(fmt.Sprintf("%s  %7s", row, node.latency.Round(time.Millisecond))))
	}
}
