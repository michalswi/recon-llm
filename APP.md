# recon Application Context

<application_context>

## Purpose

`recon` is a Go application that runs an autonomous agent against an Ollama-compatible chat endpoint. It is an orchestrator, not a model runtime. It has a terminal interface and an opt-in headless HTTP API for integration testing and automation. There is no browser UI or user account system.

A user submits an objective. The backend worker repeatedly asks the model for one strict JSON action, executes or records that action, and feeds observations back to the model. A separate critic verifies candidate answers before the terminal asks the user to accept or revise them.

## Repository Map

- `runtime.go`: shared data types, Ollama client, Ollama reachability check, background jobs, statistics, and persistence helpers.
- `agent_terminal.go`: terminal entry point, structured goal input, attachment paths, live event rendering, clarification, approval, revision, and cancellation.
- `terminal_dashboard.go`: interactive status line, plan checklist, run summary, `/usage` and master progress table. Usage aggregates successful Ollama responses across segments under the session lock. Completed API runs can include `usage` (`totalTokens`, `partial`, `tokensPerSecond`) for the master's per-node approval summary. Persisted snapshots are unchanged. The status ticker stops before each input prompt. The master dashboard uses existing node responses without additional API requests.
- `agent_api.go`: opt-in HTTP entry point for creating, inspecting, resuming, approving, and cancelling agent runs.
- `agent_worker.go`: run/event model, limits, strict action parser, planning, context compaction, tool execution, critic verification, and cleanup.
- `skills.go`: external skill discovery, YAML metadata validation, frozen per-run catalogs, activation limits, and shared worker/critic instruction context.
- `nodeconfig.go`: optional `-config` YAML file (`name`, `description`, `config.{api_address,ollama_url,model,prompt,critic_prompt}`); strict decoding, built-in-or-file prompt resolution, and application of values only where no environment variable is set.
- `criticprompt.go`, `prompts/_critic_agent.txt`, `prompts/_critic_master.txt`: the agent and master critic system prompts are embedded files. `criticSystemPrompt` appends optional operator criteria (`RECON_CRITIC_PROMPT`, `RECON_MASTER_CRITIC_PROMPT`, YAML `critic_prompt`) under an `ADDITIONAL ACCEPTANCE CRITERIA` heading; the built-in rules and JSON output contract are never replaced. Tests locate the critic call by the substring `independent critic` in the system message, so keep it in both files.
- `comm.go`: command-name allowlist.
- `help.go`: `/h` and `/help` use a temporary alternate screen in interactive agent and master terminals, with inline fallback. Also handles system-prompt selection.
- `fileextract.go`: local document and packet-capture extraction utilities.
- `procgroup_unix.go`/`procgroup_other.go`: background-job process-group start/kill, platform-specific.
- `vars.go`: version, built-in prompt, environment configuration, and process state.
- `master.go`: opt-in `-master` mode: node client for the recon API, `/broadcast` fan-out with per-node approval, terminal loop, and bearer-token/redirect/output-sanitizing safeguards.
- `master_attach.go`: master-side `/attach`, `/attached` and `/detach`; files are read on the master and sent as text in the API's `fileContents` field under recon's inline limits (64 KiB for a single file, 1 KiB per directory file, 64 KiB per goal).
- `master_orchestrator.go` and `prompts/_master.txt`: the master's LLM orchestrator (strict actions `list_nodes`, `create_tasks`, `run_tasks`, `dispatch_run`, `check_run`, `respond_run`, `read_artifact`, `search_memory`, `request_clarification`, `answer`), its run registry, master critic, resume, and cleanup.
- `master_tasks.go`: task dependency graph, scheduler, concurrency limits, dispatch and approval (`-unattended`), retry/backoff, and artifact and file collection.
- `master_state.go`: `-master` long-running settings and the durable state in `~/.recon/orchestrations/<id>/` (`state.json`, `progress.md`, `events.log`, `artifacts/`); `/runs`, `/status`.
- `orchestration.go`: worker side of orchestrated runs. Only requests carrying `orchestration` (sent solely by the orchestrator, never by terminal, plain API or `/broadcast`) get idempotent creation by `requestId`, a configurable segment deadline that pauses as `waiting_continue` instead of `limit_reached`, a configurable context budget, job timeouts matching the deadline, reload after restart (same listen address and home directory), and `GET /api/agent/runs/{id}/files`. Keep new worker behaviour for long tasks behind this field. See [README](README.md#long-running-tasks).
- `prompts/_agent.txt`: strict agent action protocol embedded at build time.
- `prompts/*.txt` (no `_` prefix): selectable base prompts embedded at build time. The `_` prefix marks internal protocol prompts (`_agent.txt`, `_master.txt`, `_default.txt`); they are loaded by name and explicitly excluded from the base-prompt menu in `help.go`.
- `skills/`: maintainer's staging area for skills, e.g. the `ping-report` example in `skills/ping/SKILL.md` and the receive-only SDR skills `adsb-aircraft-report`, `satellite-tle-report` and `drone-remote-id-report` (pair them with the `sdr_airspace_space.txt` base prompt). Not read by recon; copy a skill to `~/.recon/skills/<name>/` to install it.

## Runtime Configuration

| Variable | Default | Meaning |
|---|---|---|
| `OLLAMA_URL` | `http://localhost:11434/api/chat` | Ollama-compatible chat endpoint |
| `OLLAMA_MODEL` | `qwen3.5:0.8b` | Model used for worker and critic calls |
| `OLLAMA_CA_CERT` | unset | Optional path to a PEM CA certificate trusted in addition to the system pool, for a self-signed cert on a TLS-terminating Ollama reverse proxy; has no effect unless `OLLAMA_URL` uses `https://` |
| `OLLAMA_INSECURE_SKIP_VERIFY` | `false` | Disables TLS certificate validation for Ollama connections and ignores `OLLAMA_CA_CERT`. Testing only — a network attacker can impersonate the endpoint undetected |
| `OLLAMA_NUM_PREDICT` | `-1` (no limit) | Sent as `options.num_predict` on every chat request, overriding any smaller default baked into a model's Modelfile so long answers (e.g. generated code) aren't truncated mid-response |
| `OLLAMA_NUM_CTX` | unset | Sent as `options.num_ctx` when set to a positive integer; otherwise omitted and the model/server default applies |
| `RECON_MODEL_TIMEOUT` | `5m` | Maximum duration of one model request, using Go duration syntax such as `90s` or `10m`; local timeouts are not retried |
| `RECON_MAX_ITERATIONS` | `30` | Iterations per execution segment; must be a positive integer, otherwise defaults to 30 |
| `SYSTEM_PROMPT` | unset | Optional path to the initial base prompt |
| `RECON_API_ADDRESS` | unset | Run the HTTP API at this address instead of the terminal |
| `RECON_API_RUN_RETENTION_MINUTES` | `30` | Minutes after a run reaches a terminal status (`completed`/`failed`/`cancelled`/`limit_reached`) before it is evicted from the in-memory API run registry; `0` disables eviction. The on-disk snapshot remains the audit record either way |
| `RECON_API_TOKEN` | unset | When set, the API requires `Authorization: Bearer <token>` on every endpoint (constant-time comparison). In master mode the same variable is sent to every node |
| `RECON_CRITIC_PROMPT` | unset | Operator acceptance criteria (built-in prompt name or file path, max 16 KiB) appended to the agent critic prompt; also `config.critic_prompt` in the `-config` YAML, where the environment variable wins |
| `RECON_MASTER_CRITIC_PROMPT` | unset | Same for the master critic (`-master`) |

`-config FILE` loads the settings `api_address`, `ollama_url`, `model`, `prompt` and `critic_prompt` from YAML (see [README](README.md#yaml-config-file--config)). Precedence is flag, then environment variable, then YAML, then default; YAML only fills values whose environment variable is unset, and `-config` cannot be combined with `-master`. Config errors (unknown key, missing file, unresolvable prompt) exit with code 2.

All Ollama requests go through a shared HTTP client (`ollamaHTTPClient` in [runtime.go](runtime.go)). If `OLLAMA_URL` uses plain HTTP to a non-loopback host, a startup warning is printed since prompts and responses would cross the network unencrypted and readable/alterable by a network attacker; use `https://` (optionally with `OLLAMA_CA_CERT`) or an encrypted tunnel instead.


The application sends non-streaming chat requests. Agent calls set `format: "json"`; thinking is controlled with `/think-on` and `/think-off`. In the terminal, reasoning is shown as one collapsed line per step. `/think-show [N|all]` expands the current run; `/think-history [RUN [N|all]]` browses the last 10 runs with reasoning, newest first (`terminal_thinking.go`, in memory only). Master mode has no think commands. A model response that is cut off mid-JSON (e.g. a long code answer hitting the model's own output limit) is detected and treated as a revision request asking for a shorter, complete answer, rather than spending one of the run's 3 consecutive-failure strikes.

## Diagnostics

`-check-ollama` queries the configured `OLLAMA_URL` host's `/api/tags` endpoint, prints reachability and model count, and exits without starting the terminal or API. The terminal `/ollama` command runs the same check interactively during a session.

`-check-ollama-ps` queries the host's `/api/ps` endpoint, prints currently loaded models with size and expiry, and exits the same way. The terminal `/ollama-ps` command runs the same check interactively.

`-check-ollama-models` queries the host's `/api/tags` endpoint, prints available models with size and modified time, and exits the same way. The terminal `/ollama-ls` command runs the same check interactively.

## Terminal Line Editing

On macOS and Linux, interactive stdin prompts (`[goal]:`, clarification, revision feedback, structured `/agent` fields) support arrow-key cursor movement and up/down history recall, implemented with direct termios ioctl calls (`termios_darwin.go`, `termios_linux.go`) and no external dependency. History is persisted to `~/.recon/history`. Non-interactive or piped stdin automatically falls back to plain line reading, preserving existing scripted and test behavior.

## Terminal Lifecycle

Interactive prompts enable bracketed paste while reading. A multiline paste stays in the edit buffer until Enter; newline markers are for display only. Pasted text is normalized to `\n`, stripped of control characters other than newline and tab, and capped at 256 KiB. The editor is rune-aware, so cursor movement and backspace work on whole UTF-8 characters. Multiline history entries are quoted on disk so recall restores one prompt, not separate lines; entries over 16 KiB are submitted but not saved to history. Non-interactive input remains line-oriented.

Plain terminal input starts a run using that text as the objective. `/agent [GOAL]` collects the full `AgentGoalSpec`: objective, expected output, constraints, completion criteria, optional attachment path, an optional writable root, and optional comma-separated skill names. Runs without an explicitly authorized writable root remain answer-only for generated file content.

The selected system prompt is captured as the immutable base prompt for each run and combined with the embedded agent protocol. An attachment remains at its existing local path. Supported image attachments are base64-encoded into Ollama messages for worker and critic vision analysis, capped at 20 MiB. Other attachments have their text extracted via `fileextract.go` (PDF, DOCX, PPTX, DOC, PCAP/PCAPNG/CAP, and plain text, capped at 20 MiB) and share a 64 KiB inline-text budget per run. Files attached through a directory initially include at most a 1 KiB excerpt each; metadata and paths remain in the prompt so the worker can inspect selected files with allowed tools. If extraction fails or the file is too large, the note names the path for tool-based inspection. A plain objective can infer an existing absolute image path, while `/agent` and the API accept explicit attachment paths. `/attach` persists a file or directory's regular files across subsequent terminal runs. `/deattach`/`/detach` clears all persistent attachments, or a single one when given a path; `/attached` lists the current set. At most 30 files are attached per run. Attached file metadata is carried on the run as `AttachmentNote` and included in the objective seen by the worker and critic; images are additionally sent as native Ollama message content.

The worker runs synchronously and model responses are non-streaming. The terminal immediately displays a working status with the configured model-request timeout, then emits plans, commands, observations, errors, and verification feedback as they occur. Ctrl+C cancels the active context and run-owned jobs. The worker pauses in:

- `waiting_input`: the terminal collects clarification and resumes with it as a cumulative requirement.
- `waiting_approval`: the terminal displays the verified candidate and allows accept, revision feedback, or stop.
- `waiting_continue`: the iteration budget is exhausted; the terminal offers continue [c] or stop [s]. Continuing grants fresh iteration/time budgets while preserving history, plans, requirements, attachments, and jobs.

Explicit clarification and revision feedback also renew the segment budget. `iteration` remains the lifetime total; `segmentIteration` resets to zero on resumption, and `maxIterations` is the per-segment limit captured at run creation. Automatic critic revisions and retries do not renew the budget. The 30-minute active-segment deadline remains terminal (`limit_reached`), not a continuation pause.

Terminal run snapshots are persisted under `~/.recon/agent_runs/<run-id>.json`. They provide an audit record; automatic restart/resume is not currently implemented.

## API Lifecycle

The API is enabled with `-api-address <address>` or `RECON_API_ADDRESS`; it is disabled by default and replaces the interactive terminal loop for that process. It reuses the terminal session constructor and worker rather than implementing a separate agent engine.

- `POST /api/agent/runs` creates and asynchronously starts a run from an `AgentRequest` JSON object. Optional `fileContents` entries (`name`, `size`, `content`, `truncated`, `note`; see `agent_filecontent.go`) carry file text read by the caller, e.g. a master instance; they are validated (30 files shared with attachments, 64 KiB of text per file and in total, plain names, UTF-8) and stored in `AttachmentNote` like local attachments, never in the objective, so keyword heuristics on the goal (`goalRequiresCodeDeliverable`, `requiredGoalCommand`) cannot be triggered by file text. Optional `writableRoots` entries must name existing directories; they authorize native `write_file` actions beneath those roots for that run.
- `GET /api/agent/runs/{id}` returns sanitized run state, events, plans, and candidate output.
- `POST /api/agent/runs/{id}/feedback` resumes clarification or revises a candidate.
- `POST /api/agent/runs/{id}/approve` accepts a verified candidate.
- `POST /api/agent/runs/{id}/continue` explicitly resumes `waiting_continue` with fresh iteration/time budgets; no request body is required. It rejects other states, including terminal runs. `/feedback` and `/approve` do not resume an iteration-limit pause.
- `POST /api/agent/runs/{id}/cancel` cancels active work and run-owned jobs.

API responses and persisted snapshots expose lifetime `iteration`, current `segmentIteration`, and per-segment `maxIterations`. The `waiting_continue` state is nonterminal and is not subject to retention eviction.

The in-memory API registry is process-local. Persisted snapshots remain audit records and are not loaded after restart. The API has no authentication unless `RECON_API_TOKEN` is set, and must remain loopback-bound or be protected by a trusted authenticated proxy or the bearer token over an encrypted transport; binding beyond loopback without a token prints a startup warning. Runs that reach a terminal status (`completed`/`failed`/`cancelled`/`limit_reached`) are evicted from the registry after `RECON_API_RUN_RETENTION_MINUTES` (default 30, `0` disables eviction); active and waiting runs are never evicted. Eviction is swept opportunistically on `POST /api/agent/runs` and `GET|POST /api/agent/runs/{id}...`, not via a background timer.

## Agent Actions

Supported actions are:

- `create_plan`
- `complete_step`
- `run_command`
- `run_command_bg`
- `check_job`
- `get_job`
- `cancel_job`
- `list_jobs`
- `load_skill`
- `list_directory`
- `search_files`
- `write_file`
- `update_findings`
- `request_clarification`
- `answer`

The decoder requires exactly one JSON object and rejects unknown fields or trailing content. Tool failures become observations so the agent can recover.

`list_directory` and `search_files` are native Go implementations, not shell commands; they bypass the command allowlist entirely and cannot fail on shell syntax. `list_directory` walks a directory up to `maxDepth` (default and max 6), capped at 2000 entries. `search_files` runs a Go regular expression across a file or a directory's text files (skipping binaries and files over 2 MiB), capped at 200 matches.

`write_file` is a native Go operation for complete file content, including multiline source. It is available only beneath existing writable roots explicitly authorized at run creation. Parent directories must already exist. Destinations default to no-overwrite; explicit overwrite replaces only an existing regular file. Writes use restrictive permissions and per-file atomic commit, are capped at 256 KiB per file, 50 files and 1 MiB per run, and record only resolved path and byte-count evidence rather than file content. Up to 32 KiB of written content is retained only in memory for the independent critic; it is excluded from API events, model history, logs, and persisted snapshots. Symlink escapes and non-regular destinations are rejected. Successful file creation completes a write-only code goal; it does not authorize building, testing, running, starting, or probing generated code.

## External Skills

Skills are reusable task instructions stored at `~/.recon/skills/<name>/SKILL.md`. They are external, not built into the binary. See the [README example](README.md#external-skills) for the file format and setup.

The repository's `skills/` folder (e.g. `skills/ping/SKILL.md`, the `ping-report` example) is a staging area for the maintainer's own skills and is not scanned by recon; there is no project-local discovery. A skill takes effect only after it is copied to `~/.recon/skills/<name>/SKILL.md`, where the destination folder name must match the skill's `name` (so `skills/ping/` is installed as `~/.recon/skills/ping-report/`).

**Prompts define the role; skills explain a task.** A run uses one base prompt and can load several skills. Both follow the embedded agent protocol and the user's constraints.

- **Selection:** `/skills` lists available skills. `/agent` accepts comma-separated names; the API accepts `"skills":["report"]`. The worker can also select a skill using `{"action":"load_skill","skill":"report"}`, consuming one iteration.
- **Typed goals:** skills are off by default (`skillsDisabled: true`); disabled runs skip discovery and cannot load skills. `/skill auto` enables automatic selection. `/skill attach NAME` enables attached-only mode: all attached skills are activated and the loadable catalog is restricted to them (`manualSkills: true`). `/skill detach NAME` removes one, or `/skill detach` clears all; the last detach returns to off. `/skill off` disables skills. Both `off` and `auto` clear attached names. `/skill list` (alias `/skills`) shows available skills, attached names, and mode. Settings are process-local, affect new runs only, and do not change `/agent` or API behavior. Missing or invalid attached skills fail explicitly rather than switching to automatic selection.
- **Run lifecycle:** files are read once when a run starts. Only names and descriptions reach the worker until selected. Active instructions stay in worker and critic context through compaction, feedback, and continuation. Disk edits affect new runs only.
- **Audit:** snapshots save active instructions but do not support restart/resume. API fields `availableSkills` and `activeSkills` expose names and descriptions, not instruction bodies.
- **Discovery:** only immediate, non-hidden skill folders are scanned. Directory symlinks and folders without `SKILL.md` are ignored; skill files cannot be symlinks. No skills directory is required. An invalid skill file is skipped with a warning (stderr in the terminal; a `warning` run event, also logged to stderr, in the API) and does not block other skills or the run; issues are identified by folder name. Explicitly selecting a skipped or unknown skill prevents run creation, and the error states why. More than 64 skill folders (valid or not) is a hard error. Worker loading errors become observations.
- **Limits:** 64 installed skills, 16 KiB per UTF-8 file, and 8 active skills totaling at most 64 KiB of instructions. Active instructions add to the normal context budget. When `OLLAMA_NUM_CTX` is set, a `warning` event is emitted if the estimated active-skill tokens reach 25% of it; the estimate is advisory and excludes the rest of the prompt.

Install only trusted skills without secrets: active instructions are sent to Ollama and saved locally. Skills cannot grant command, write, or generated-code execution permissions, and loading one does not prove its steps were performed. This version supports instructions only, with no automatic script execution, supporting-file loading, downloads, or project-local discovery.

## Limits and Verification

- Default 30 iterations per segment, configurable through `RECON_MAX_ITERATIONS`; exhaustion pauses for explicit continuation rather than ending the run.
- A 30-minute active-segment deadline; expiry ends the run with `limit_reached` and cleans up its jobs.
- Configurable model-request deadline (default 5 minutes) and a two-minute foreground-command deadline.
- 4096-token recent-event context plus a 768-token compaction instruction budget.
- 32 KiB maximum observation size in model context.
- Three consecutive protocol or model failures.
- Explicit code goals require a non-empty fenced code block.
- Explicit command goals require a real matching command observation.
- Completed plan steps require valid evidence event references, but a pending plan step alone does not block critic approval; the plan guides execution and progress reporting, and the critic can still reject a candidate that skipped substantive planned work.
- Candidate answers require independent critic approval before user approval.
- Critic rejection and user feedback remain in revision context after event compaction.

`check_job` and `get_job` wait for running jobs to finish, using their completion signal rather than repeated model polling. A check consumes one iteration, but the wait consumes no additional iterations or model calls. Already-finished jobs return immediately. Cancellation and the active segment deadline interrupt the wait. `list_jobs` remains an immediate overview; repeated calls still consume iterations. Background jobs have a separate 1-hour timeout and continue during user-decision pauses, including `waiting_continue`; ending the run cleans them up.

### Automatic checks

**Agent mode** (each model response passes these in order):

1. **Strict parsing:** exactly one JSON action; unknown fields and trailing content are rejected. A response cut off mid-JSON asks for a shorter answer and does not count as a failure.
2. **State and field scope:** the action must be valid in the run's current state and may carry only the fields that action allows.
3. **Command validation:** a single physical line, a name on the allowlist, and `sh`/`xargs` invocations inspected. The allowlist is not a security boundary.
4. **Write validation:** `write_file` needs an authorized writable root, size limits, no overwrite by default, and no symlink or non-regular destination.
5. **Heuristic gates:** code goals need a fenced code block and command goals need a matching command observation, otherwise the candidate is blocked (`[agent-heuristic]` log lines).
6. **Evidence:** completed plan steps must cite valid event references.
7. **Failure and time limits:** three consecutive failures, the iteration budget, the 30-minute segment deadline, and model-request and command timeouts.
8. **Critic:** a separate model call must approve the candidate; a rejection returns to the worker as revision feedback.
9. **User approval:** accept, revise or stop.

**Master (orchestrator) mode:**

1. **Strict parsing:** one JSON action from the master's own action set.
2. **Dispatch approval:** the user approves every dispatch to nodes, unless the master runs with `-unattended`.
3. **Node requests:** bearer token, no redirects followed, warning for plain HTTP.
4. **Node responses:** treated as untrusted data; control characters are stripped and text is truncated before the orchestrator sees it.
5. **Node-side checks:** each node already ran the agent checks above, including its critic, before returning a candidate.
6. **Master critic:** checks the merged answer against the node results and rejects unsupported claims and glossed-over failed or unreachable runs.
7. **User approval:** the user approves the final answer.

## Command and Trust Boundary

The nominal command allowlist is defined in `comm.go`. Agent commands are validated before execution, but execution is not sandboxed and uses the operating-system permissions of the recon process. Background commands use `bash -c`; run cleanup cancels jobs owned by that run.

Do not claim the allowlist is a security boundary. Use recon only in a trusted environment and only for authorized targets. Instances/runs share no coordination — do not point multiple instances at the same target or attachment path without external coordination. Master mode (`-master`) is the one explicit coordinator: its orchestrator only dispatches subtasks to nodes through their public API, asks the user to approve every dispatch unless started with `-unattended` (the final answer always needs approval), and does not deduplicate or split work beyond what its model decides.

New base prompts (`prompts/*.txt`) inherit `run_command`/`run_command_bg`'s single-physical-line rule from `_agent.txt` — don't restate or override it. Deliver requested files with `write_file`, never shell redirection or heredocs. Be aware of a known model pitfall: a raw newline character in the JSON `command` string is always rejected as a multi-line command, but a shell escape sequence the model wants to survive into the command (e.g. `\n` for `echo -e`, `\t`) must be double-escaped as `\\n` in JSON so it decodes to the two literal characters `\` and `n`; a single `\n` decodes to an actual `0x0A` newline and gets rejected. Small/local models frequently under-escape this and retry the same broken pattern until they exhaust their consecutive-failure budget instead of recovering.

## Product Invariants

- The application is agent-only, with terminal and opt-in headless API interfaces, plus an opt-in master mode (`-master`) that is a client of the API with its own small orchestrator loop (it does not reuse the agent worker, its command allowlist or its file tools) rather than a second agent engine; recon is never a master by default.
- Preserve the worker-owned loop, planning, critic, retries, context compaction, evidence, jobs, attachments, clarification, revision, approval, cancellation, and limits.
- Keep agent actions strict and machine-readable.
- Keep bundled prompts embedded so the binary remains standalone.
- Keep skills external and optional; preserve active skill instructions across compaction and continuation without expanding run permissions.
- Keep run snapshots compatible when practical.
- Do not add a Web UI without an explicit product change.

</application_context>
