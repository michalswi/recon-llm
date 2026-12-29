| Area | Now | Build for long-running tasks | Status |
|---|---|---|---|
| **Recovery** | Snapshots are audit-only; master state is in memory | Persist master and agent state; resume after restart | DONE |
| **Task coordination** | Master delegates subtasks, but has no dependency graph | Persistent task graph with dependencies and scheduling | DONE |
| **Shared results** | Master relays shortened results; agents don't share memory | Shared artifact store with full results and references | DONE |
| **Duration** | Each agent segment has a 30-minute deadline; expiry ends the run | Configurable deadlines and checkpoints for lengthy work | DONE |
| **Scale** | Up to 32 nodes and 16 runs per objective | Configurable run limits, queues and concurrency controls | DONE |
| **Context** | Agent history is compacted; master history and results are truncated | Durable, searchable task memory and selective context retrieval | DONE |
| **Failures** | Basic retries and failure limits; no durable task-level recovery | Retry policies, backoff and recovery from node failures | DONE |
| **Approvals** | Interactive dispatch and final approval; iteration pauses | Configurable approval policies for unattended runs | DONE |
| **File delivery** | Master-dispatched runs receive no writable roots | Explicit, scoped output permissions and artifact collection | DONE |
| **Visibility** | Live dashboard and per-node snapshots | Persistent progress, dependency and failure monitoring | DONE |
