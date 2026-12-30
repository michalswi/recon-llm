<div align="center">

# recon

[![stars](https://img.shields.io/github/stars/michalswi/recon-llm?style=for-the-badge&color=353535)](https://github.com/michalswi/recon-llm)
[![forks](https://img.shields.io/github/forks/michalswi/recon-llm?style=for-the-badge&color=353535)](https://github.com/michalswi/recon-llm/fork)
[![releases](https://img.shields.io/github/v/release/michalswi/recon-llm?style=for-the-badge&color=353535)](https://github.com/michalswi/recon-llm/releases)

`recon` is an autonomous terminal agent with an optional HTTP API, powered by an Ollama-compatible chat endpoint. It uses strict JSON actions to plan tasks, run allowlisted commands, manage background jobs, track evidence, compact context, and independently verify answers.
</div>

## Requirements

- Go 1.25.5 or a prebuilt `recon` binary
- A running [Ollama](https://ollama.com/) server
- A local model; larger models generally follow the agent protocol more reliably

```sh
ollama serve
ollama pull qwen3.5:0.8b
make build
./recon
```

Bundled prompts are embedded, so the binary runs from any directory. Use `SYSTEM_PROMPT` for an external base prompt.

**Command-line flags** for standalone and master mode are listed in [FLAGS.md](FLAGS.md). For example, `./recon -check-ollama` checks that Ollama is reachable and exits (`0` on success, `1` on failure).

Each Ollama chat request logs its output generation speed (`tokens/s` or `n/a`); run snapshots and API responses record it in `modelCalls`.

## Terminal Line Editing

On macOS and Linux, interactive prompts support arrow keys, backspace and history (`~/.recon/history`, up to 500 entries). Piped input uses plain line reading.

With bracketed paste (including the VS Code terminal), a pasted block stays in one goal until you press Enter; line breaks show as `↵`. Other control characters are dropped and a paste is capped at 256 KiB. Without bracketed paste, use `/attach PATH`.

## Configuration

| Variable | Default | Purpose |
|---|---|---|
| `OLLAMA_URL` | `http://localhost:11434/api/chat` | Ollama-compatible chat endpoint |
| `OLLAMA_MODEL` | `qwen3.5:0.8b` | Model used by the worker, critic, and compactor |
| `OLLAMA_CA_CERT` | unset | PEM CA certificate to trust, e.g. for a self-signed Ollama reverse proxy; HTTPS only |
| `OLLAMA_INSECURE_SKIP_VERIFY` | `false` | Disable TLS certificate validation and ignore `OLLAMA_CA_CERT`. Testing only: attackers can impersonate the endpoint |
| `OLLAMA_NUM_PREDICT` | `-1` (no limit) | Set `options.num_predict` on every request, overriding the model's default output limit |
| `OLLAMA_NUM_CTX` | unset | Set `options.num_ctx` to a positive integer; otherwise use the model/server default |
| `RECON_MODEL_TIMEOUT` | `5m` | Per-request timeout, e.g. `90s` or `10m`; local timeouts are not retried |
| `RECON_MAX_ITERATIONS` | `30` | Iterations per execution segment; invalid or nonpositive values use 30 |
| `SYSTEM_PROMPT` | built-in prompt | Optional path to the agent base prompt |
| `RECON_API_ADDRESS` | unset | Run the HTTP API at this address instead of the terminal |
| `RECON_API_RUN_RETENTION_MINUTES` | `30` | Minutes to retain finished API runs in memory; `0` disables eviction |
| `RECON_API_TOKEN` | unset | API: require `Authorization: Bearer <token>` on every request. Master mode (`-master`): token sent to every node |
| `RECON_CRITIC_PROMPT` | unset | Extra acceptance criteria appended to the agent critic prompt: a built-in prompt name or a file path (max 16 KiB). See [Critic prompts](#critic-prompts) |
| `RECON_MASTER_CRITIC_PROMPT` | unset | Same, for the master critic in `-master` mode |

Plain HTTP to a non-loopback host triggers a startup warning: prompts and responses travel unencrypted. Use HTTPS (with `OLLAMA_CA_CERT` for a private CA) or an encrypted tunnel.

### YAML config file (`-config`)

Instead of (or in addition to) environment variables, a node can load its settings from a YAML file:

```yaml
# ~/.recon/nodes/recon-net.yaml
name: recon-net
description: local network recon
config:
  api_address: 127.0.0.1:8080
  model: gemma4:e2b
  prompt: prompts/local_network_recon.txt
```

```sh
./recon -config ~/.recon/nodes/recon-net.yaml
```

- `name` and `description` identify the node; recon only prints the name at startup.
- Every key under `config` is optional: `api_address` (same as `-api-address`), `ollama_url` (`OLLAMA_URL`), `model` (`OLLAMA_MODEL`), `prompt` (`SYSTEM_PROMPT`) and `critic_prompt` (`RECON_CRITIC_PROMPT`, see [Critic prompts](#critic-prompts)).
- `prompt` is a built-in prompt name (`pentester` or `prompts/pentester.txt`) or a file path. A relative path is looked up next to the config file, then in the current directory. A prompt that cannot be found stops startup.
- Precedence: command-line flag, then environment variable, then YAML, then default. Without `-config`, behavior is unchanged.
- Unknown keys, a missing file, or more than one YAML document are errors (exit code 2). The file is limited to 64 KiB.
- `-config` is for nodes and terminal mode; it cannot be combined with `-master`.

### Critic prompts

The critic that verifies every candidate answer uses a built-in prompt (`prompts/_critic_agent.txt` for agents, `prompts/_critic_master.txt` for the master orchestrator). You can add your own acceptance criteria without replacing it:

```sh
RECON_CRITIC_PROMPT=./my_critic.txt ./recon -api-address 127.0.0.1:8080
```

```text
# my_critic.txt
Approve network findings only if each host, port and service is quoted from command output.
Reject any CVE that was not confirmed by an observation.
```

- The text is appended as `ADDITIONAL ACCEPTANCE CRITERIA`; it can't replace the built-in rules or the required JSON output.
- Set it with `critic_prompt` in the YAML (relative paths resolve next to the config file) or `RECON_CRITIC_PROMPT`, which wins. `RECON_MASTER_CRITIC_PROMPT` does the same for `-master`.
- The value is a built-in prompt name or a file path, at most 16 KiB, read once at startup. A missing, empty or oversized file stops startup (exit code 2).
- Code checks still apply, and a stricter critic prompt is only as good as the critic model.

## Terminal Workflow

Type an objective such as `Explain DNS` to start immediately. `/agent [GOAL]` first asks for expected output, constraints, completion criteria, an attachment, a folder where recon may write files, and skill names; press Enter to skip any field.

The agent shows plans, commands, observations and critic feedback, then pauses for clarification or a verified answer that you accept, revise or stop. Ctrl+C cancels the run and its background jobs.

| Command | What it does |
|---|---|
| `/attach PATH`, `/attached`, `/detach [PATH]` | Manage files sent with subsequent runs (`/deattach` is an alias) |
| `/usage` | Model calls, tokens, speed and latest context size of the current or last run (`+` partial, `n/a` unavailable) |
| `/think-on`, `/think-off` | Enable or disable reasoning for subsequent runs |
| `/think-show [N\|all]` | Expand reasoning steps of the current run (latest by default) |
| `/think-history [RUN [N\|all]]` | Browse the last 10 runs with reasoning, newest first |
| `/ollama`, `/ollama-ps`, `/ollama-ls` | Check reachability, loaded models, available models |
| `/h`, `/help` | Help screen: arrows or `j`/`k` scroll, Space/`b` page, `q` closes |

- **Attachments:** up to 30 files; images and documents up to 20 MiB each; 64 KiB of extracted text per run (1 KiB per file from a directory). An existing absolute `.jpg`, `.jpeg`, `.png` or `.webp` path in the objective is attached automatically for vision models.
- **Limits:** at the iteration limit, choose continue [c] or stop [s]. Continuing, clarifying or revising renews the iteration budget and the 30-minute deadline; deadline expiry ends the run.
- **Background jobs:** waiting on a job costs no extra iterations. Jobs keep running while you decide, time out after 1 hour and are cleaned up when the run ends.
- **Display:** interactive terminals show a live status line, plan checklist (`[x]` done, `[>]` next) and run summary. `/think-show`, `/think-history` and `/usage` also work at decision prompts; their data stays in memory, while snapshots and API events keep the `thinking` field.

## External Skills

A skill is a **saved checklist for the agent**, kept in `~/.recon/skills/<name>/SKILL.md`. **Prompts set the role** ("you are a network engineer", one per run); **skills explain a task** (up to 8 per run).

The repository's [skills/](skills) folder is only a staging area; recon never reads it. Install a skill by copying it into a folder named after the skill's `name`:

```sh
mkdir -p ~/.recon/skills/ping-report
cp skills/ping/SKILL.md ~/.recon/skills/ping-report/SKILL.md
```

The file is a header plus instructions (full example: [skills/ping/SKILL.md](skills/ping/SKILL.md)):

```markdown
---
name: ping-report
description: Use when the user asks to run ping and report on connectivity.
---
# Prepare a ping report

1. Run ping with the host and packet count requested by the user.
2. Report only what the command output shows.
```

For receive-only SDR analysis, pair the [SDR prompt](prompts/sdr_airspace_space.txt) with the [ADS-B](skills/adsb-aircraft-report/SKILL.md), [drone Remote ID](skills/drone-remote-id-report/SKILL.md) or [satellite orbit](skills/satellite-tle-report/SKILL.md) skill. A packet summary is not a Remote ID decode, and orbital elements do not establish whether a satellite is transmitting.

### Use it in recon

**Skills are off by default for typed goals.** These settings last for the terminal session and affect new runs only:

| Command | Effect |
|---|---|
| `/skill auto` | The agent may pick a skill by its description (not guaranteed); clears attached names |
| `/skill attach NAME` | Always use this skill; automatic selection is disabled |
| `/skill detach [NAME]` | Remove one or all; detaching the last turns skills off |
| `/skill off` | Disable skills and clear attached names |
| `/skills`, `/skill list` | Show available skills, attached names and mode |

```text
/skill attach ping-report
analyze output from pinging google.com five times and make report
```

The `/agent` form and the API ignore these settings: name skills in the form's **Skills** field or in `"skills":["ping-report"]`, or leave it empty to let the agent choose. A skill is not a script; the agent follows it with its usual tools. Edits apply to new runs without a rebuild.

**Internal prompts:** files in [prompts/](prompts) starting with `_` are embedded protocol prompts and are not selectable: `_agent.txt` (agent actions, added to every run), `_master.txt` (orchestrator), `_default.txt` (default base prompt, the only one `SYSTEM_PROMPT` replaces) and the two critic prompts. The other files are role prompts, selectable with `/editsysprompt`.

**File rules and limits:** the header accepts only `name` and `description`. Names use lowercase letters, digits and single hyphens (up to 64 characters); descriptions up to 512 bytes; instructions must not be empty. Up to 64 installed skills, 16 KiB per file, and 8 active totaling 64 KiB. Invalid files are skipped with a warning; selecting one explicitly fails with the reason. If `OLLAMA_NUM_CTX` is set, recon warns when active skills reach 25% of it.

**Trust:** use only reviewed skills, without secrets: their text goes to Ollama and run snapshots. Skills grant no extra permissions, and recon does not run their scripts, load supporting files or download skills. See [APP.md](APP.md#external-skills).

## Agent API

Start the headless API on loopback (or set `RECON_API_ADDRESS`):

```sh
./recon -api-address 127.0.0.1:8080

curl -sS -X POST http://127.0.0.1:8080/api/agent/runs \
  -H 'Content-Type: application/json' \
  -d '{"goal":"Ping google.com five times and report the result.","skills":["ping-report"]}'

curl -sS http://127.0.0.1:8080/api/agent/runs/<run-id>    # poll until waiting_approval
curl -sS -X POST http://127.0.0.1:8080/api/agent/runs/<run-id>/approve
```

The API follows the same worker and critic lifecycle as the terminal:

| Method | Path | Purpose |
|---|---|---|
| `GET` | `/api/health` | Check server availability |
| `POST` | `/api/agent/runs` | Create and start a run |
| `GET` | `/api/agent/runs/{id}` | Read status, events and candidate output (`finalAnswer`) |
| `POST` | `/api/agent/runs/{id}/feedback` | Submit `{"feedback":"..."}` for clarification or revision |
| `POST` | `/api/agent/runs/{id}/approve` | Accept a verified candidate |
| `POST` | `/api/agent/runs/{id}/continue` | Resume `waiting_continue` with fresh budgets; no body |
| `POST` | `/api/agent/runs/{id}/cancel` | Cancel a live or waiting run |

**Request fields** besides `goal`, `expectedOutput`, `constraints` and `completionCriteria`:

- `skills`: skills to activate; an unknown or invalid name returns `400`. Responses list `activeSkills` and `availableSkills`.
- `writableRoots`: existing directories where `write_file` is allowed (256 KiB per file, 50 files and 1 MiB per run; symlink escapes rejected, overwrite needs explicit permission). **Creating files does not authorize building, testing or running them.**
- `fileContents`: text of files the caller read itself, e.g. `[{"name":"a.txt","size":123,"content":"...","truncated":false,"note":""}]`. Treated like attachments, never as part of the goal: at most 30 files, 64 KiB per file and in total, plain names, UTF-8. Saved in the run snapshot.

**Responses** include `sessionId` (snapshot at `~/.recon/agent_runs/<sessionId>.json`), `iteration`, `segmentIteration` and `maxIterations`. At `waiting_continue` only `/continue` or `/cancel` applies; `limit_reached` runs cannot resume. Finished runs leave memory after the retention period; snapshots remain.

**Access:** the API can execute commands. Without `RECON_API_TOKEN` it has no authentication, so keep it on loopback or behind an authenticated proxy (other addresses print a warning). With a token, every request, including `/api/health`, needs `Authorization: Bearer <token>`; use HTTPS or an encrypted tunnel.

## Master Mode

By default recon is a standalone agent. Start it with `-master` and a comma-separated list of recon API URLs to make it a **master** that drives many instances at once:

```sh
# on each worker host (they run the agent and talk to their own Ollama)
RECON_API_TOKEN=<token> ./recon -api-address 0.0.0.0:8080

# on the master (OLLAMA_* configures the orchestrator's own model, not the nodes')
OLLAMA_URL=http://localhost:11434/api/chat OLLAMA_MODEL=<capable-model> \
RECON_API_TOKEN=<token> ./recon -master http://10.0.0.5:8080,https://recon.example.com/node2
```

Without a token (trusted network only, e.g. a lab, or loopback with SSH tunnels), omit `RECON_API_TOKEN` on both sides:

```sh
# on each worker host: bind to loopback and reach it through an SSH tunnel
./recon -api-address 127.0.0.1:8080

# on the master, with tunnels such as: ssh -N -L 8081:127.0.0.1:8080 user@host1
OLLAMA_MODEL=<capable-model> ./recon -master http://127.0.0.1:8081,http://127.0.0.1:8082
```

A node bound beyond loopback without a token (e.g. `0.0.0.0:8080`) prints a warning: anyone who can reach the port can make it run commands.

**Two ways to use the master**

| | Plain objective (orchestrator) | `/broadcast GOAL` |
|---|---|---|
| **What happens** | The master's LLM splits the objective, picks nodes, reviews results and merges one answer | The same goal goes to every node, unchanged |
| **Master needs Ollama** | Yes (`OLLAMA_URL`, `OLLAMA_MODEL` on the master) | No |
| **Who decides the work** | The orchestrator model, with your approval of each dispatch | You |
| **Result** | One merged, critic-checked answer | Each node's own answer, plus a summary table |
| **Use it for** | Different tasks per node, or combining results | The same check from several hosts, or comparing nodes |

> **Important:** only `/broadcast GOAL` guarantees that nodes do the work. If you type just `GOAL`, the master's LLM decides: it may dispatch to one or more nodes (asking you first, unless `-unattended`), or **answer by itself without contacting any node**, for example for a general-knowledge question such as "who is god?". To make sure every node is asked, use `/broadcast`, or say so explicitly in the objective ("ask every node: ...").

The master's `OLLAMA_*` settings configure the **orchestrator** model; each node uses its own. The master needs a running Ollama for objectives, not for `/broadcast`. `-master` cannot be combined with `-api-address`. Nodes are numbered `n1`, `n2`, ... in the order given.

**Orchestrator (default).** A typed objective is handled by an LLM orchestrator that works through strict JSON actions: `list_nodes`, `create_tasks`, `run_tasks`, `dispatch_run`, `check_run`, `respond_run`, `read_artifact`, `search_memory`, `request_clarification` and `answer`.

- **Work:** it splits the objective into self-contained subtasks, each a normal API run using the node's own model, critic, skills and limits. A node sees only the goal it is sent. The orchestrator relays node activity, then accepts a result, sends feedback, continues or cancels.
- **Merge:** an independent master critic checks that the single answer is supported by node results and reports failed runs; you then accept, revise or stop.
- **Your approval:** every dispatch needs `y`/`n`, or `a` to allow all for the objective.
- **Cleanup:** unaccepted runs are cancelled when the orchestration is accepted or stopped, and on Ctrl+C or SIGTERM. After an error (model outage, closed input) or a crashed master they keep running, so `/resume` can reattach.
- **Limits:** `RECON_MAX_ITERATIONS` (or `-max-steps`) model steps per segment, then continue [c] or stop [s]. Three consecutive invalid model responses interrupt the orchestration.

**Broadcast.** `/broadcast GOAL` (or `/b GOAL`) skips the orchestrator and sends the same goal to every node, with approval, clarification and continuation asked per node, then a summary table and every accepted answer.

| Command | What it does |
|---|---|
| `/attach`, `/attached`, `/detach` | Manage attached files (see below) |
| `/runs`, `/status [ID]`, `/resume [ID]` | Manage saved orchestrations |
| `/nodes` | Check reachability and that the token is accepted |
| `/verbose` | Toggle full node activity |
| `/m`, `/h`, `/q` | Show the orchestrator model, help, exit |

Ctrl+C cancels the active runs on all nodes. An unreachable node or one that rejects a run never stops the others.

### Long-running tasks

These apply to orchestrator objectives only. Terminal mode, plain API runs and `/broadcast` behave as before. Workers must run the same version as the master.

```sh
# workers need an existing folder for -output-dir; recon does not create it
./recon -master http://127.0.0.1:8081,http://127.0.0.1:8082 \
  -unattended -output-dir /srv/recon-out -run-timeout 8h
```

The flags are listed in [FLAGS.md](FLAGS.md#orchestrator-mode-master). **Set them on the master only; workers have no orchestrator flags** and start with `-api-address` or `-config`. Points to know:

- **Unattended:** `-unattended` approves only dispatches. The final answer, clarifications and the step budget (`-max-steps`) still wait for you.
- **Limits and retries:** when `-run-timeout` expires, a run pauses as a checkpoint and can be continued. `-node-wait` retries use exponential backoff. Keep `-context-tokens` within the workers' `OLLAMA_NUM_CTX`.
- **File output:** only files written with `write_file` under `-output-dir` are copied back to the master.
- **Task graph:** `create_tasks` defines tasks with `dependsOn`; `run_tasks` starts the ready ones and returns when a run needs a decision. Accepted results of dependencies, and their files, are attached to dependent runs, sharing the 64 KiB text budget (up to half is reserved for them). A failed task blocks its dependents. Unpinned tasks avoid a worker that just failed to answer and can retry elsewhere.
- **Shared memory:** full results and collected files are kept as artifacts, which the orchestrator reads with `read_artifact` and `search_memory`.
- **Recovery:** the master saves after every step. `/resume` reattaches to existing runs without dispatching them again; start the master with the same worker URLs. It refuses an orchestration that another running master holds. A restarted worker reloads its orchestrated runs, provided it uses the same listen address and home directory. Its background jobs are lost, and a command that was in progress may be repeated.
- **Visibility:** `/status` prints the task and run tables. Each orchestration is stored in `~/.recon/orchestrations/<id>/` (`state.json`, `progress.md`, `events.log`, `artifacts/`). It contains attached file text and results, so protect it accordingly; delete old directories yourself.

### Watching what nodes do

The master prints each node's commands, failed commands, warnings and errors; `/verbose` adds command output, plans, clarifications, critic feedback and rejected candidates. Interactive terminals also show a progress table (status, iterations, plan, result, latency). Accepted results get a usage line (input and output tokens, output speed, elapsed time including waits; `+` partial, `n/a` unavailable):

```text
127.0.0.1:8088 | 2 iterations | 1240 tokens | 42.30 tok/s | 8.2s
```

For the complete history, including model errors, read the node's run (`GET /api/agent/runs/<run-id>`, IDs are printed when runs start) or its snapshot in `~/.recon/agent_runs/` on the node host.

### Attaching files in master mode

Nodes cannot read the master's disk, so the master sends the **text** of attached files in `fileContents` (see [Agent API](#agent-api)), kept separate from the goal:

```text
[goal]: /attach /home/me/notes.txt
[goal]: /broadcast summarize the attached file
```

- `/attach PATH`, `/attached` and `/detach [PATH|NAME]` work as in the terminal, for the whole master session. Files are read when attached; re-attach to refresh.
- **Limits:** up to 20 MiB per file is read (PDF, DOCX, PPTX, DOC, PCAP and plain text). A directly attached file sends up to 64 KiB of text, a file from a directory 1 KiB, and one goal at most 64 KiB and 30 files. Nodes cannot read the rest; split large files or put them on the node and name the path. Images are not supported.
- `/broadcast` sends all attached files to every node. In orchestrator mode the model sees names and short excerpts, and **each dispatch includes all files** unless it selects some with `"files"` (`[]` sends none). The approval prompt lists them.
- **Privacy:** contents reach the nodes and their models, so do not attach secrets. File content is marked as data but can still influence a model.

### Prompts and skills in master mode

The master does not push prompts or skills. `SYSTEM_PROMPT` has no effect on the orchestrator; each node uses the prompt it started with and its own `~/.recon/skills/`, and may pick a skill automatically.

- To give a node a role, start it with that prompt: `SYSTEM_PROMPT=/path/pentester.txt ./recon -api-address 127.0.0.1:8080`.
- Automatic selection is unreliable with small models (a node may return a skill name instead of an action and burn iterations). Prefer explicit goals, a capable model, or no skills on the node.
- To run a specific skill, call the node's API with `"skills":["name"]`.

**Security:** the master can make every node execute commands, and the orchestrator's goals are written by a model. Always set the same `RECON_API_TOKEN` on all nodes and use `https://` or an encrypted tunnel beyond loopback (the master warns about plain HTTP). Redirects are never followed, and node output is treated as untrusted data with control characters stripped. Dispatched runs get no explicit skills, no writable roots without `-output-dir`, and attached files only as text. Nodes must run a version that supports the master's request fields (older ones return `400`). The master does not deduplicate work: coordinate shared targets yourself.

## Limits and Checks

- **Limits:** 30 iterations per segment (`RECON_MAX_ITERATIONS`), then an explicit continue; a 30-minute segment deadline (terminal, except for orchestrated runs, which pause); model requests 5 minutes (`RECON_MODEL_TIMEOUT`); foreground commands 2 minutes; observations truncated to 32 KiB; a 4096-token recent-event budget, older events summarized.
- **Native tools:** `list_directory` and `search_files` need no shell; `write_file` is restricted to authorized roots, writes atomically and records only metadata.

**Agent mode** (each model response passes these in order):

1. **Strict parsing:** exactly one JSON action; unknown fields and trailing content are rejected. A response cut off mid-JSON asks for a shorter answer and does not count as a failure.
2. **State and field scope:** the action must be valid in the run's current state and may carry only the fields that action allows.
3. **Command validation:** a single physical line, a name on the allowlist, and `sh`/`xargs` invocations inspected. The allowlist is not a security boundary (see [Security](#security)).
4. **Write validation:** `write_file` needs an authorized writable root, size limits, no overwrite by default, and no symlink or non-regular destination.
5. **Heuristic gates:** code goals need a fenced code block and command goals need a matching command observation, otherwise the candidate is blocked (`[agent-heuristic]` log lines).
6. **Evidence:** completed plan steps must cite valid event references.
7. **Failure and time limits:** three consecutive failures, the iteration budget, the 30-minute segment deadline, and model-request and command timeouts.
8. **Critic:** a separate model call must approve the candidate; a rejection returns to the worker as revision feedback.
9. **User approval:** accept, revise or stop.

**Master (orchestrator) mode:** strict parsing of the master's own actions; your approval of each dispatch (unless `-unattended`); node requests with a bearer token and no redirects; node output treated as untrusted and truncated; each node's own checks above; a master critic that rejects unsupported claims and hidden failures; and your approval of the final answer.

Run snapshots are saved under `~/.recon/agent_runs/`. Attachments stay at their original paths; recon never copies or deletes them.

## Docker [feature is temporary disabled]

The image runs as an unprivileged user and lacks some commands listed in [comm.go](comm.go).

```sh
docker run --rm -it -e OLLAMA_URL="http://<ollama-host>:11434/api/chat" michalsw/recon:latest
```

## Security

**Command execution is not sandboxed.** Commands inherit recon's filesystem and network permissions. Use only in trusted environments against authorized systems. Runs and instances do not coordinate; externally coordinate access to shared targets or attachment paths.

Licensed under the [Apache License 2.0](LICENSE).
