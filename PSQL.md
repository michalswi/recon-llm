# PostgreSQL run history (design, not implemented)

Status: **proposal**. Nothing in this document exists in the code yet. It records the agreed design and what was checked against the current code, so it can be implemented later.

## Goal

Keep every run and every model interaction in a queryable database, in addition to the JSON snapshots recon writes today. Useful for audit, search across runs and nodes, cost/speed analysis (tokens/s), and later review of what a model did.

## Decisions

| Topic | Decision |
|---|---|
| Database | PostgreSQL, run in Docker with a persistent volume |
| Opt-in | `RECON_DB_URL`; unset means no change in behavior and no new connection |
| JSON snapshots | Unchanged. `~/.recon/agent_runs/<run-id>.json` is still written and stays the source of truth |
| Database failure | Log a warning and continue. A database error never fails, blocks or slows a run |
| Driver | `github.com/jackc/pgx/v5` (new dependency; `go.mod` currently has `gopacket`, `color`, `pdf-reader` and `yaml.v3`) |
| Writes | Idempotent upserts, because `persist()` runs many times per run |
| Scope | Terminal mode and API nodes. Master mode (`-master`) is a client of the nodes' APIs and has no agent runs of its own, so it does not write |

## Authentication

Authentication is carried by the connection string in `RECON_DB_URL` (standard libpq/pgx URL):

```text
postgres://recon:<password>@db:5432/recon?sslmode=verify-full&sslrootcert=/path/ca.pem
```

- **Password:** keep it out of shell history and process listings with `PGPASSWORD` or a `~/.pgpass` file (pgx supports both) instead of embedding it in the URL.
- **Client certificates:** `sslcert=...&sslkey=...` for mutual TLS, no password.
- Use `sslmode=verify-full` for any non-loopback host. `disable` is acceptable only for loopback.
- Never print the URL. Redact the password in any startup or error message.
- Use a dedicated role that can only touch recon's tables (see [Roles](#roles)).

## Schema

Three tables. `runs` and `events` are the structured, queryable view. `messages` holds the exact chat that was sent to and received from the model. `runs.snapshot` keeps the complete run JSON so nothing is lost if the columns change.

```sql
CREATE TABLE runs (
  id           text PRIMARY KEY,        -- run_1797414077337875000
  session_id   text NOT NULL,
  node         text,                    -- -config "name", else the hostname
  model        text,                    -- OLLAMA_MODEL at the time of the run
  prompt_name  text,                    -- base prompt name
  goal         text NOT NULL,
  status       text NOT NULL,           -- see "Statuses"
  iteration    int  NOT NULL DEFAULT 0,
  final_answer text,
  error        text,
  started_at   timestamptz NOT NULL,
  updated_at   timestamptz NOT NULL,
  completed_at timestamptz,
  snapshot     jsonb NOT NULL           -- full AgentRun (events included)
);

CREATE TABLE events (
  run_id     text NOT NULL REFERENCES runs(id) ON DELETE CASCADE,
  seq        int  NOT NULL,             -- AgentEvent.Sequence, 1-based
  kind       text NOT NULL,             -- status/action/observation/plan/candidate/verification/clarification/warning/error/invalid_action
  action     text,
  command    text,
  path       text,
  success    boolean,
  text       text,
  output     text,
  thinking   text,
  created_at timestamptz NOT NULL,
  PRIMARY KEY (run_id, seq)
);

CREATE TABLE messages (
  run_id   text NOT NULL REFERENCES runs(id) ON DELETE CASCADE,
  idx      int  NOT NULL,               -- position in the conversation
  role     text NOT NULL,               -- system/user/assistant
  content  text NOT NULL,
  thinking text,
  PRIMARY KEY (run_id, idx)
);

CREATE INDEX runs_started_at_idx ON runs (started_at DESC);
CREATE INDEX runs_node_status_idx ON runs (node, status);
CREATE INDEX events_kind_idx ON events (run_id, kind);
-- optional full-text search over what the agent did and said
CREATE INDEX events_fts_idx ON events USING gin (to_tsvector('simple', coalesce(text,'') || ' ' || coalesce(output,'')));
```

### Statuses

`running`, `waiting_approval`, `waiting_input`, `waiting_continue`, `completed`, `failed`, `cancelled`, `limit_reached` (`AgentRunStatus` in `agent_worker.go`).

### Example rows

`runs`

| id | node | model | goal | status |
|---|---|---|---|---|
| run_1797414077337875000 | recon-net | gemma4:e4b | scan my LAN and list hosts | completed |

`events`

| run_id | seq | kind | action | command | output |
|---|---|---|---|---|---|
| ...875000 | 1 | action | run_command | `arp -a` | |
| ...875000 | 2 | observation | | | `? (192.168.1.1) at ...` |
| ...875000 | 3 | verification | | | critic: approved |

Example queries:

```sql
-- every command a run executed
SELECT seq, command FROM events WHERE run_id = $1 AND kind = 'action' AND command <> '' ORDER BY seq;

-- failed or limit-reached runs per node in the last week
SELECT node, status, count(*) FROM runs
WHERE started_at > now() - interval '7 days' AND status IN ('failed','limit_reached')
GROUP BY node, status;
```

## Roles

Idempotent writes use `INSERT ... ON CONFLICT DO UPDATE` on `runs` and `messages`, so the writer needs `UPDATE` too, not only `INSERT`:

```sql
CREATE ROLE recon LOGIN PASSWORD '<password>';
GRANT INSERT, UPDATE, SELECT ON runs, messages TO recon;
GRANT INSERT, SELECT ON events TO recon;   -- events are append-only: ON CONFLICT DO NOTHING
```

Do not give the writer `DELETE` or schema rights. Create the schema with a separate admin role (or a migration step), not from recon at runtime.

## Docker

```yaml
# docker-compose.yml
services:
  db:
    image: postgres:17
    restart: unless-stopped
    environment:
      POSTGRES_DB: recon
      POSTGRES_USER: recon
      POSTGRES_PASSWORD_FILE: /run/secrets/recon_db_password
    secrets: [recon_db_password]
    volumes:
      - recon-db:/var/lib/postgresql/data
      - ./schema.sql:/docker-entrypoint-initdb.d/schema.sql:ro
    ports:
      - "127.0.0.1:5432:5432"      # loopback only; use TLS for anything else
secrets:
  recon_db_password:
    file: ./recon_db_password.txt  # keep out of git
volumes:
  recon-db:
```

```sh
RECON_DB_URL='postgres://recon@127.0.0.1:5432/recon?sslmode=disable' PGPASSWORD="$(cat recon_db_password.txt)" ./recon
```

## Where it plugs in

`persist()` in `runtime.go` is the single choke point: every JSON snapshot write goes through it, from the worker (`agent_worker.go`), the terminal (`agent_terminal.go`) and the API (`agent_api.go`). The database write is added there, after the file is written successfully.

- **Non-blocking:** hand the state to a bounded in-process queue drained by one goroutine. If the queue is full or the database is down, drop the update, log a rate-limited warning, and rely on the JSON file. The next `persist()` carries the full state, so a dropped update is repaired by the following one.
- **Upsert:** `runs` by `id`, `events` by `(run_id, seq)`, `messages` by `(run_id, idx)`.
- **Startup:** if `RECON_DB_URL` is set, ping once with a short timeout and print one warning on failure (without the URL). Do not exit.
- **Shutdown:** flush the queue for a short bounded time on exit and on Ctrl+C.

## Validation against the current code

Checked against the repository on the date of writing:

| Check | Result |
|---|---|
| Single write point | OK. `persist()` (`runtime.go:222`) writes `persistedAgentState{SessionID, Messages, Stats, Run}` and all persist calls go through it |
| Called repeatedly | Yes (before/after steps, on pauses and on finish), so writes must be idempotent upserts. A plain `INSERT` would fail on the second call |
| Event key | `AgentEvent.Sequence` is assigned as `len(Events)+1` per run (`agent_worker.go`), so `(run_id, seq)` is a stable primary key |
| Run fields | `id`, `sessionId`, `goal`, `status`, `iteration`, `startedAt`, `updatedAt`, `completedAt`, `basePromptName`, `finalAnswer`, `error` all exist on `AgentRun` |
| `node` | **Not in the run model.** Comes from the `-config` file's `name` (`NodeConfig.Name`, `nodeconfig.go`), falling back to `os.Hostname()` |
| `model` | **Not in the run model.** `modelName` is a process-wide global, so record it when the run is first written |
| Chat content | `ChatMessage{Role, Content, Thinking, Images}` is persisted in `Messages`, so a `messages` table captures the true model conversation |
| Statuses | The eight values above match `AgentRunStatus` |
| `FileContent` | `AgentEvent.FileContent` is `json:"-"` and is never persisted (see APP.md, `write_file`). The database must not store it either |

## Data handling and risks

- **Sensitive data:** goals, command output, extracted attachment text, and model reasoning are stored verbatim. Recon is used for network and security recon, so rows can contain hostnames, IPs, credentials seen in output, and captured traffic. Treat the database with at least the sensitivity of the JSON snapshots, restrict access, and encrypt the volume/backups.
- **Images:** `ChatMessage.Images` holds base64 attachments (up to 20 MiB each). Do **not** copy them into `messages`; store a placeholder such as `[image omitted]`. They remain in the JSON snapshot only.
- **`write_file` content:** never stored (see above).
- **Size:** `snapshot jsonb` duplicates `events` and `messages`. If volume matters, drop the duplicated arrays from `snapshot` or compress old rows.
- **Retention:** add a scheduled `DELETE FROM runs WHERE started_at < now() - interval '90 days'` (cascades to children), run by an admin role, since the recon writer has no `DELETE`.
- **No restart/resume:** the database is an audit record, like the JSON files. It does not add resume support.
- **Master mode:** each node writes its own runs; the master's orchestration transcript is not persisted today and is not covered here.

## Implementation checklist

1. Add `RECON_DB_URL` to `vars.go`, the configuration tables in `README.md` and `APP.md`, and optionally `db_url` under `config:` in the node YAML (the password must still come from the environment or `.pgpass`).
2. Add `schema.sql` (the DDL above) and apply it with an admin role.
3. Add `pgx` and a `rundb.go` with the queue, the upsert transaction, and URL redaction.
4. Call it from `persist()` after the file write; fill `node` and `model`.
5. Skip `Images` and `FileContent`.
6. Tests: URL redaction, drop-on-full queue, upsert idempotency (against a disposable Postgres, or skipped when `RECON_TEST_DB_URL` is unset), and that a database error never fails `persist()`.
7. Document the feature in `README.md` and `APP.md`.
