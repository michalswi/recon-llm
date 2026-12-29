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

In terminal, API node, and master mode, each Ollama chat request logs its generation speed (`tokens/s`, or `n/a` if unavailable). This measures output generation, not prompt processing or network time. Agent run snapshots and API responses include measured rates in `modelCalls`, in call order.

Check Ollama without starting a session:

```sh
./recon -check-ollama         # Reachability and model count
./recon -check-ollama-ps      # Currently loaded models
./recon -check-ollama-models  # Available models
./recon --version             # Print the version and exit
./recon --help                # List all flags
```

`-check-ollama` prints the reachable URL and model count and exits `0`, or prints the connection error and exits `1`.

## Terminal Line Editing

On macOS and Linux, interactive prompts support left/right arrows, backspace, and up/down history navigation. History is saved to `~/.recon/history` (up to 500 entries) and shared across runs. Piped or non-interactive input uses plain line reading.

At `[goal]:`, type `Please analyze this: `, paste the block, then press Enter once to send it. In terminals that support bracketed paste (including the VS Code terminal), pasted line breaks appear as `↵` while editing and are sent as newlines in one goal. Pasted control characters other than newline and tab are dropped, and a paste is capped at 256 KiB (a notice is shown when it is truncated). If your terminal does not support bracketed paste, use `/attach PATH` instead.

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

The critic that verifies every candidate answer uses a built-in prompt (`prompts/_critic_agent.txt` for agents, `prompts/_critic_master.txt` for the master - ochestrator). You can add your own acceptance criteria without replacing it:

```sh
RECON_CRITIC_PROMPT=./my_critic.txt ./recon -api-address 127.0.0.1:8080
```

```text
# my_critic.txt
Approve network findings only if each host, port and service is quoted from command output.
Reject any CVE that was not confirmed by an observation.
```

- The text is appended to the built-in prompt as `ADDITIONAL ACCEPTANCE CRITERIA`. It adds to the built-in rules and can't change the required JSON output, so a mistake in it can't break the protocol.
- Set it per node with `critic_prompt` in the YAML (relative paths resolve next to the config file) or with `RECON_CRITIC_PROMPT`, which wins over YAML. `RECON_MASTER_CRITIC_PROMPT` does the same for `-master`.
- The value is a built-in prompt name or a file path, at most 16 KiB. A missing, empty or oversized file stops startup (exit code 2).
- It is read once at startup. Code checks (command validation, evidence references, heuristic gates) still apply, and a stricter critic prompt is only as good as the critic model.

## Terminal Workflow

On an interactive terminal, a live status line shows elapsed wall time, the current segment's iteration budget, reported tokens, active jobs, plan progress and model. The checklist refreshes when the plan changes: `[x]` completed, `[>]` first pending step, `[ ]` other pending steps. The worker can complete steps out of order. A summary card shows the final status, duration, lifetime iterations, tool calls, failures, revisions and generation speed.

Use `/usage` at the goal prompt or while answering a clarification, continuation, approval or revision prompt. It shows the current or last run's successful model calls, input and output tokens, and generation speed by worker, critic and context compaction. `+` means a partial count; `n/a` means no measurement. Context shows the latest prompt count, relative to `OLLAMA_NUM_CTX` when configured, not cumulative token usage. Metrics stay in memory. Automatic dashboards are disabled for piped input, redirected output and `TERM=dumb`.

Enter an objective to start a run. An existing absolute `.jpg`, `.jpeg`, `.png`, or `.webp` path in the objective is automatically attached for analysis by a vision-capable model.

- `/agent [GOAL]` opens a guided task form (examples below).
- `/attach PATH` attaches a file or a directory's regular files to subsequent runs in the current terminal process.
- `/attached` lists attachments.
- `/detach PATH` removes one attachment; `/detach` clears all. `/deattach` is an alias.

Type `Explain DNS` to start immediately, or `/agent Explain DNS` to add details first. `/agent` on its own also asks for the goal. `[GOAL]` means optional text; do not type the brackets.

The form asks for expected output, constraints, completion criteria, an attachment, a folder where recon may write files, and comma-separated skill names. Press Enter to skip any optional field. Both ways start the same agent.

Up to 30 files can be attached. Images and document extraction are capped at 20 MiB per file. Extracted text shares a 64 KiB budget per run; directory files initially include at most 1 KiB each, with paths retained for further inspection.

The agent shows a working status and request timeout before its first non-streaming model call, then displays plans, commands, observations, and critic feedback. It pauses for clarification or a verified answer, which you can accept, revise, or reject by stopping. Ctrl+C cancels the active run and its background jobs.

At the iteration limit, choose continue [c] or stop [s]. Continuing, clarifying, or revising renews the iteration budget and 30-minute deadline, preserving history and the lifetime iteration count. Deadline expiry ends the run.

Background `check_job`/`get_job` actions wait without extra model calls or iterations; cancellation and the segment deadline still apply. Jobs continue during user-decision pauses, have a separate 1-hour timeout, and are cleaned up when the run ends.

Use `/h` or `/help` to open a temporary help screen in agent or master mode. Scroll with the arrow keys or `j`/`k`, page forward with Space and back with `b`, then press `q` or Enter to return to your conversation. Piped input and redirected output keep help inline.

During a session, `/ollama` checks reachability, `/ollama-ps` lists loaded models, and `/ollama-ls` lists available models. Prompt and thinking-mode changes apply to subsequent runs.

### Viewing reasoning

Run `/think-on` before entering a goal. Each goal starts a **run**, which can have several numbered reasoning **steps**. Steps appear collapsed by default.

| Command | What it shows |
|---|---|
| `/think-show` | Latest step in the current run |
| `/think-show 2` | Step 2 in the current run |
| `/think-show all` | Every step in the current run |
| `/think-history` | Last 10 runs with reasoning, newest first |
| `/think-history 2` | Latest step in the second newest run |
| `/think-history 2 1` | Step 1 in that run |
| `/think-history 2 all` | Every step in that run |

Use either command at the goal prompt or while answering a clarification, continuation, approval or revision prompt. CLI history resets on exit. Saved run snapshots and API events still include the `thinking` field.

## External Skills

Think of a skill as a **saved checklist for the agent**. Instead of typing the same instructions every time, save them in a file and reuse them.

For receive-only SDR analysis, pair the [SDR prompt](prompts/sdr_airspace_space.txt) with the [ADS-B snapshot or SBS sample](skills/adsb-aircraft-report/SKILL.md), [decoded drone Remote ID](skills/drone-remote-id-report/SKILL.md), or [satellite orbit](skills/satellite-tle-report/SKILL.md) skill. A packet summary is not a Remote ID decode, and orbital elements do not establish whether a satellite is transmitting.

For example, your goal is: "analyze output from pinging google.com five times and make report". A skill can tell recon which measurements to include and how to explain them.

### Example: ping a host and report the results

A ready-made copy of this example is in the repository at [skills/ping/SKILL.md](skills/ping/SKILL.md). The repository's `skills/` folder is only a staging area for your own skills; recon never reads it. To install a skill, copy it into recon's home directory, naming the destination folder after the skill's `name`:

```sh
mkdir -p ~/.recon/skills/ping-report
cp skills/ping/SKILL.md ~/.recon/skills/ping-report/SKILL.md
```

Or create the folder `~/.recon/skills/ping-report/` yourself and save this text as `SKILL.md` inside it:

```markdown
---
name: ping-report
description: Use when the user asks to run ping and report on connectivity.
---
# Prepare a ping report

1. Run ping with the host and packet count requested by the user.
   On macOS/Linux, five pings to google.com use: ping -c 5 google.com
2. Read the actual command output. Never invent results.
3. Report packets sent, packets received, and packet loss percentage.
4. Include minimum, average, and maximum round-trip time when available.
5. Explain what these results show in plain language. Five pings are
   only a brief sample, not proof of overall connection reliability.
6. If ping fails, report the error. Missing replies alone do not prove
   the host is offline; ICMP traffic may be blocked.
7. Do not run additional network checks unless the user asks.
```

The header between `---` lines tells recon the skill's **name** and **when to use it**. Everything below it tells the agent **what to do**. The name must match the folder name.

### Use it in recon

**Skills are off by default for ordinary typed goals.** You do not need `/agent` to enable them. Type `/skills` to check that `ping-report` is installed, then enable automatic selection:

```text
/skill auto
analyze output from pinging google.com five times and make report
```

In auto mode, the agent can choose and load `ping-report` based on its description. Automatic selection is the agent's decision; it is not guaranteed for every goal.

**To choose the skill yourself without a form:**

```text
/skill attach ping-report
analyze output from pinging google.com five times and make report
```

- `/skill attach NAME` adds a skill for subsequent typed goals. While any skills are attached, only those skills are used and automatic selection is disabled.
- `/skill detach NAME` removes one; `/skill detach` removes all. Detaching the last skill turns skills off.
- `/skill off` disables skills and clears attached names.
- `/skill auto` enables automatic selection and clears attached names.
- `/skill list` (or `/skills`) shows available skills, attached names, and selection status.

Modes and attachments last for the current terminal session and affect new runs only. A new terminal session starts with skills off. These settings do not change `/agent` or API requests.

**Alternatively**, select a skill for one run using the optional `/agent` form:

1. Type `/agent analyze output from pinging google.com five times and make report`.
2. Press Enter to skip the optional fields until **Skills**. No attachment or writable folder is needed.
3. At **Skills**, enter `ping-report`.

Recon will use the checklist to run five pings and prepare a report from the actual output. The skill is not a script: the agent follows its instructions using recon's existing tools. The report appears in the terminal for you to accept or revise.

Leaving the form's Skills field empty also allows automatic selection. API users can explicitly select it with `"skills":["ping-report"]`.

No rebuild is needed. Edit the file to change the checklist; changes apply to new runs, not a run already in progress.

### Prompts vs. Skills

| Prompts | Skills |
|---|---|
| Set a role: "You are a network engineer" | Give a checklist: "Run ping and report these measurements" |
| Built-in defaults, with external/custom overrides | External files; no rebuild needed |
| One base prompt per run | Multiple skills per run |

**Internal vs. base prompts:** files in [prompts/](prompts) starting with `_` are internal protocol prompts embedded in the binary: `_agent.txt` (the strict JSON action protocol, always added to the base prompt of every agent run), `_master.txt` (the master orchestrator protocol), and `_default.txt` (the built-in default base prompt, used when `SYSTEM_PROMPT` is unset). They are not offered as base prompts. `SYSTEM_PROMPT` replaces only `_default.txt`, never the protocol prompts. The other `prompts/*.txt` files are selectable role prompts (via `/editsysprompt`, or `SYSTEM_PROMPT` for an external file).

**File rules:** the header accepts only `name` and `description`. Names use lowercase letters, digits, and single separating hyphens (up to 64 characters). Descriptions can be up to 512 bytes; instructions must not be empty.

**Limits:** 64 installed skills, 16 KiB per file, and 8 active skills totaling at most 64 KiB of instructions. Invalid skill files are skipped with a warning; explicitly selecting one fails with the reason. If `OLLAMA_NUM_CTX` is set, recon warns when estimated active-skill tokens reach 25% of it (advisory; the rest of the prompt is not counted).

**Trust:** use only reviewed skills, without secrets: active instructions go to Ollama and local run snapshots. Skills do not grant extra permissions or override the agent protocol. This version does not automatically run scripts, load supporting files, or download skills. See [APP.md](APP.md#external-skills) for lifecycle details.

## Agent API

Start the headless API on loopback:

```sh
./recon -api-address 127.0.0.1:8080
```

`RECON_API_ADDRESS=127.0.0.1:8080 ./recon` is equivalent. Create a run and inspect its status with:

```sh
curl http://127.0.0.1:8080/api/health
# {"status":"ok"}

curl -sS -X POST http://127.0.0.1:8080/api/agent/runs \
-H 'Content-Type: application/json' \
-d '{"goal":"Explain DNS"}'

curl -sS http://127.0.0.1:8080/api/agent/runs/<run-id>

curl -sS http://127.0.0.1:8080/api/agent/runs/<run-id> | jq '.finalAnswer'
```

The API follows the same worker and critic lifecycle as the terminal:

| Method | Path | Purpose |
|---|---|---|
| `GET` | `/api/health` | Check server availability |
| `POST` | `/api/agent/runs` | Create and start a run |
| `GET` | `/api/agent/runs/{id}` | Read run status, events, and candidate output |
| `POST` | `/api/agent/runs/{id}/feedback` | Submit `{"feedback":"..."}` for clarification or revision |
| `POST` | `/api/agent/runs/{id}/approve` | Accept a verified candidate |
| `POST` | `/api/agent/runs/{id}/continue` | Explicitly resume `waiting_continue` with fresh iteration/time budgets; no request body |
| `POST` | `/api/agent/runs/{id}/cancel` | Cancel a live or waiting run |

Run responses include `sessionId`, identifying the snapshot at `~/.recon/agent_runs/<sessionId>.json`.

Optional `fileContents` is a list of `{"name":"a.txt","size":123,"content":"...","truncated":false,"note":""}` for files the caller read itself, such as a master instance whose files the node cannot access. The node stores them like local attachments (shown to the agent and critic under `ATTACHMENTS`, never part of the objective) with the same limits as local attachments: at most 30 files in total with attachments, 64 KiB of text per file and in total, names must be plain file names, content UTF-8 text. They are saved in the node's run snapshot. Invalid values return `400`.

Optional `writableRoots` entries must be existing directories. They authorize native `write_file` actions beneath those roots, limited to 256 KiB per file, 50 files and 1 MiB per run. Files may contain multiline text; symlink escapes are rejected, and overwriting requires explicit permission. **File creation does not authorize building, testing, or running generated code.**

Responses expose `iteration` (lifetime total), `segmentIteration` (current segment), and `maxIterations` (segment limit). At `waiting_continue`, only `/continue` or `/cancel` applies; `/feedback` is for clarification and revision. Terminal `limit_reached` runs cannot resume.

Finished runs (`completed`/`failed`/`cancelled`/`limit_reached`) leave the in-memory registry after the configured retention period. Active and waiting runs, and on-disk snapshots, are retained.

The API is disabled by default and can execute commands through the agent. Without `RECON_API_TOKEN` it has no authentication: keep it on loopback or behind a trusted authenticated proxy (binding beyond loopback without a token prints a warning). With `RECON_API_TOKEN` set, every request, including `/api/health`, must send `Authorization: Bearer <token>`; use HTTPS or an encrypted tunnel so the token and results are not exposed on the network.

### Example: use a skill over the API

This reuses the `ping-report` skill from [External Skills](#external-skills). Unlike terminal typed goals, API runs have no `/skill` mode: list the skill names in `skills` to activate them for that run. Omit `skills` and the agent may still pick one itself from the catalog, but that is the agent's decision and less reliable with small models.

```sh
# 1. Create a run with the skill already active
curl -sS -X POST http://127.0.0.1:8080/api/agent/runs \
  -H 'Content-Type: application/json' \
  -d '{
    "goal": "Ping google.com five times and write a connectivity report from the actual output.",
    "skills": ["ping-report"],
    "expectedOutput": "Packets sent/received, loss %, min/avg/max RTT, plain-language interpretation.",
    "constraints": "Run only the ping needed. No additional network checks."
  }'

# 2. Poll until status is waiting_approval (the verified report is in the response)
curl -sS http://127.0.0.1:8080/api/agent/runs/<run-id>

# 3. Accept the report
curl -sS -X POST http://127.0.0.1:8080/api/agent/runs/<run-id>/approve
```

The creation response lists `activeSkills` (explicitly selected) and `availableSkills` (the loadable catalog), as names and descriptions only. The run's events show the agent running `ping -c 5 google.com`, followed by a candidate report based on that real output.

An unknown or invalid skill name returns `400` with the reason, and runs are created even if other installed skills are invalid; skipped skills appear as `warning` events. If `OLLAMA_NUM_CTX` is set, a `warning` event also appears when active skills use at least 25% of it.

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

> **Important:** only `/broadcast GOAL` guarantees that nodes do the work. If you type just `GOAL`, the master's LLM decides: it may dispatch to one or more nodes (asking you first), or **answer by itself without contacting any node**, for example for a general-knowledge question such as "who is god?". To make sure every node is asked, use `/broadcast`, or say so explicitly in the objective ("ask every node: ...").


The master uses its own Ollama model (`OLLAMA_URL`, `OLLAMA_MODEL`, ... read from the master's environment, default `localhost:11434`) as the **orchestrator**; each node uses the Ollama configured in its own environment. A running Ollama is required on the master for objectives, but not for `/broadcast`; if it is unreachable, the master says so immediately instead of retrying. `-master` cannot be combined with `-api-address`. Nodes are numbered `n1`, `n2`, ... in the order given.

**Orchestrator (default).** A typed objective is handled by an LLM orchestrator that works through strict JSON actions: `list_nodes`, `create_tasks`, `run_tasks`, `dispatch_run`, `check_run`, `respond_run`, `read_artifact`, `search_memory`, `request_clarification` and `answer`.

- **Splitting:** it breaks the objective into self-contained subtasks and dispatches each to a chosen node as a normal API run (`POST /api/agent/runs`). Each node uses its own model, worker, critic, skills, allowlist and limits. A node sees only the goal it is sent, not the objective or other nodes' results.
- **Waiting:** `check_run` waits for a run to leave `running` without extra model calls and relays the node's commands, warnings and errors live.
- **Review:** it accepts a node's verified candidate, sends specific feedback (also used to answer a node's clarification), continues a paused run, or cancels it.
- **Merge:** it returns one answer. An independent master critic checks that every claim is supported by the node results shown and that failed or unreachable runs are reported; you then accept, revise or stop, as in the terminal.
- **Your approval:** every dispatch is shown and needs your `y`/`n`, or `a` to allow all dispatches for the current objective (`-unattended` approves them automatically). Declined dispatches are never sent. The orchestrator may also ask you clarifying questions. The final answer always needs you.
- **Cleanup:** runs that are not accepted are cancelled when the orchestration is accepted or stopped, and on Ctrl+C or SIGTERM. After an error (model outage, closed input) or a crashed master they keep running, so `/resume` can reattach.
- **Limits:** see [Long-running tasks](#long-running-tasks). `RECON_MAX_ITERATIONS` (or `-max-steps`) model steps per segment (then continue [c] or stop [s]), and three consecutive invalid model responses interrupt the orchestration.

**Broadcast.** `/broadcast GOAL` (or `/b GOAL`) skips the orchestrator and sends the same goal to every node. Candidate approval, clarification and continuation are asked per node, and a summary table plus every accepted answer is printed. It works even if the master's Ollama is unreachable.

Other commands: `/attach`, `/attached` and `/detach` manage attached files (see below), `/runs`, `/status [ID]` and `/resume [ID]` manage saved orchestrations, `/nodes` checks reachability and that the token is accepted, `/verbose` toggles full node activity (see below), `/m` shows the orchestrator model, `/h` shows help and `/q` exits. Ctrl+C cancels the active runs on all nodes. An unreachable node or one that rejects a run never stops the others.

### Long-running tasks

These apply to orchestrator objectives only. Terminal mode, plain API runs and `/broadcast` behave as before. Workers must run the same version as the master.

```sh
# workers need an existing folder for -output-dir; recon does not create it
./recon -master http://127.0.0.1:8081,http://127.0.0.1:8082 \
  -unattended -output-dir /srv/recon-out -run-timeout 8h
```

| Flag | Default | Meaning |
|---|---|---|
| `-unattended` | off | Approve dispatches automatically. You still approve the final answer, answer clarifications and continue the step budget |
| `-output-dir` | none | Existing absolute folder **on every worker** that dispatched runs may write to with `write_file`. Written files are copied back to the master |
| `-run-timeout` | `2h` | Time limit of one worker run segment (max `24h`). On expiry the run pauses as a checkpoint and can be continued |
| `-node-wait` | `5m` | How long an unreachable worker or orchestrator model is retried, with exponential backoff |
| `-max-runs` | `64` | Runs and tasks per objective |
| `-parallel` | `8` | Active runs at once |
| `-per-node` | `2` | Active runs per worker |
| `-task-retries` | `1` | Retries of a failed task; tasks without a pinned node move to another worker |
| `-context-tokens` | `4096` | Recent-event context budget of worker runs. Keep it within the model's `OLLAMA_NUM_CTX` |
| `-max-steps` | `RECON_MAX_ITERATIONS` | Orchestrator steps before asking to continue |

- **Task graph:** `create_tasks` defines tasks with `dependsOn`; `run_tasks` starts the ready ones and returns when a run needs a decision. The accepted results of dependencies, and the files they wrote, are attached to dependent runs. They share the 64 KiB per-run text budget with attached files, with up to half reserved for them. A failed task blocks its dependents. A worker that just failed to answer is avoided for unpinned tasks.
- **Shared memory:** full results and collected files are kept as artifacts, which the orchestrator reads with `read_artifact` and `search_memory`.
- **Recovery:** the master saves after every step. `/resume` reattaches to existing runs without dispatching them again; start the master with the same worker URLs. It refuses an orchestration that another running master holds. A restarted worker reloads its orchestrated runs, provided it uses the same listen address and home directory. Its background jobs are lost, and a command that was in progress may be repeated.
- **Visibility:** `/status` prints the task and run tables. Each orchestration is stored in `~/.recon/orchestrations/<id>/` (`state.json`, `progress.md`, `events.log`, `artifacts/`). It contains attached file text and results, so protect it accordingly; delete old directories yourself.

### Watching what nodes do

In `/broadcast` mode, usage appears directly below each accepted answer in the final summary, not between approval prompts. In orchestrator mode, it appears when the orchestrator accepts each node's answer:

```text
127.0.0.1:8088 | 2 iterations | 1240 tokens | 42.30 tok/s | 8.2s
```

Tokens include input and output across all worker, critic and compaction calls. Speed measures output generation only. Elapsed time includes waits for feedback and approval. `+` marks partial counts; `n/a` means the metric is unavailable, including on older nodes.

In an interactive terminal, both orchestrated runs and `/broadcast` show a dimmed progress table. After the first table, only changed rows appear, without repeating the header. Each row shows status, segment iterations, completed plan steps, result indicator and last API request latency. The display uses existing requests only; it does not poll idle nodes or print answer contents in the table.

By default the master prints each node's commands, failed commands (with the first line of the error), warnings and errors, so a stuck node shows its failing command instead of silence. `/verbose` toggles the full view: command output, plans, clarifications, critic feedback and rejected candidates. The toggle lasts for the master session and applies to both orchestrator runs and `/broadcast`.

For the complete history, including model errors, read the node's own run: `curl -s http://<node>/api/agent/runs/<run-id>` (add the bearer token if set) or the snapshot `~/.recon/agent_runs/<run-id>.json` on the node host. Run IDs are printed when a run starts.

### Attaching files in master mode

Nodes cannot read the master's disk, so the master reads attached files itself and sends their **text** to the nodes in the run request's `fileContents` field (see [Agent API](#agent-api)). The text is stored on the node like a local attachment, not mixed into the goal, so words inside a file cannot change how the node interprets your goal.

```
[goal]: /attach /home/me/notes.txt
[goal]: /broadcast summarize the attached file
```

- **Commands:** `/attach PATH` (a file, or a directory's regular files), `/attached` and `/detach [PATH|NAME]`, as in the terminal. Attachments last for the master session and apply to both `/broadcast` and orchestrator objectives. The file is read when attached; re-attach to refresh it.
- **Same limits as recon:** up to 20 MiB per file is read (PDF, DOCX, PPTX, DOC, PCAP/PCAPNG/CAP and plain text are extracted). A file attached directly sends up to **64 KiB** of its text, a file from an attached directory only **1 KiB**, and one goal carries at most **64 KiB** in total, at most 30 files. `/attach` and `/attached` show how much of each file is sent. A file with no extractable text stays listed with a note.
- **One difference from recon:** recon keeps the path so its agent can read the rest of a file with tools. A node cannot do that with the master's file, so anything beyond the limits is simply unavailable to it. Split large files, or put the file on the node and name its path in the goal.
- **Images** are not supported in master mode, because nodes only receive text from the master.
- **`/broadcast`** sends the contents of all attached files to every node and prints which files go out.
- **Plain objective (orchestrator):** the orchestrator sees only the file names, sizes and short excerpts, but **every dispatch automatically includes all attached files** in `fileContents`, so the model cannot forget to send them. It can list names in `dispatch_run`'s `files` field to send only some, or `"files":[]` to send none. Your approval prompt for each dispatch lists the files being sent. Whether and where a task is dispatched is still the model's decision, so use `/broadcast` when every node must do the work.
- **Privacy:** contents leave the master for the nodes and their models. Do not attach secrets. File content is marked as data, not instructions, but nodes' models can still be influenced by it.

### Prompts and skills in master mode

The master does not push prompts or skills to nodes; each node uses what is configured on its own host.

| | Master | Nodes |
|---|---|---|
| **Base prompt** | `SYSTEM_PROMPT` has no effect on the orchestrator, which always uses the embedded `prompts/_master.txt` protocol | Chosen when the node process starts (`SYSTEM_PROMPT`, otherwise the built-in default). The API has no per-run prompt field, so the master cannot change it |
| **Skills** | Not used by the master itself, and it cannot list or attach a node's skills | Read from the node's own `~/.recon/skills/`. Runs started by the master do not select skills explicitly, so each node's agent may pick one automatically |

Consequences:
- To give a node a role, start it with its prompt, e.g. `SYSTEM_PROMPT=/path/pentester.txt ./recon -api-address 127.0.0.1:8080`, and install any skills on that host.
- Automatic selection is the agent's decision and is unreliable with small models. A node may answer with a skill name instead of a valid action (e.g. `{"action":"ping-report"}`) and burn its iterations. Prefer explicit goals ("run `ping -c 5 google.com` and report ...") and a capable model on the nodes, or remove skills from nodes that should not use them.
- To run a skill explicitly, call that node's API directly with `"skills":["name"]` (see [Example: use a skill over the API](#example-use-a-skill-over-the-api)) instead of going through the master.

Explicit per-run skills and prompts from the master would need new request fields and are not implemented.

**Security:** the master can make every node execute commands, and the orchestrator's goals are written by a model. Always set `RECON_API_TOKEN` (the same value on all nodes; it is sent as a bearer token) and use `https://` through a trusted reverse proxy or an encrypted tunnel for non-loopback nodes; the master warns about plain HTTP. Redirects are never followed, node output is treated as untrusted data in the orchestrator prompt, and control characters in it are stripped before display. Dispatched runs have no explicit skills (nodes may pick skills automatically), no writable roots unless you start the master with `-output-dir`, and no native attachments: attached files travel only as text in `fileContents`, and nodes must run a version that supports the master's request fields (older nodes reject unknown fields with `400`). The master does not deduplicate work: do not point several nodes at the same target or attachment path without external coordination. Small models struggle with this protocol, so use a capable model for the orchestrator.

## Agent Guarantees

- Strict single-object JSON actions with unknown fields rejected
- Default 30 iterations per segment, configurable with `RECON_MAX_ITERATIONS`; exhaustion pauses for explicit continuation
- A 30-minute active-segment deadline; expiry is terminal
- Configurable model-request timeout (default 5 minutes) and a two-minute foreground-command deadline
- A 4096-token recent-event budget with semantic compaction
- Command observations truncated to 32 KiB before model reuse
- Run ends after three consecutive model or protocol failures
- Independent critic verification before user approval
- Evidence required for completed plan steps and explicit command goals; pending steps alone do not block critic approval
- Revision and clarification feedback retained in context
- Background jobs scoped to their owning run and cancelled during cleanup
- Native `list_directory` and `search_files` actions, without shell syntax
- Native `write_file`, restricted to authorized roots, with atomic per-file writes and metadata-only evidence

### Automatic Checks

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

**Master (orchestrator) mode:**

1. **Strict parsing:** one JSON action from the master's own action set.
2. **Dispatch approval:** the user approves every dispatch to nodes, unless the master runs with `-unattended`.
3. **Node requests:** bearer token, no redirects followed, warning for plain HTTP.
4. **Node responses:** treated as untrusted data; control characters are stripped and text is truncated before the orchestrator sees it.
5. **Node-side checks:** each node already ran the agent checks above, including its critic, before returning a candidate.
6. **Master critic:** checks the merged answer against the node results and rejects unsupported claims and glossed-over failed or unreachable runs.
7. **User approval:** the user approves the final answer.

Run snapshots are saved under `~/.recon/agent_runs/`. Attachments stay at their original paths; recon never copies or deletes them.

## Docker [feature is temporary disabled]

The image runs as an unprivileged user. Use an interactive terminal and an Ollama URL reachable from the container.

```sh
docker run --rm -it \
  -e OLLAMA_URL="http://<ollama-host>:11434/api/chat" \
  michalsw/recon:latest
```

Not every command listed in [comm.go](comm.go) is installed in the image.

## Security

**Command execution is not sandboxed.** Commands inherit recon's filesystem and network permissions. Use only in trusted environments against authorized systems. Runs and instances do not coordinate; externally coordinate access to shared targets or attachment paths.

Licensed under the [Apache License 2.0](LICENSE).
