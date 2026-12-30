# recon flags

## Standalone mode (no master, no workers)

| Flag | Short description |
|---|---|
| `-api-address ADDR` | Run the HTTP API at this address instead of the terminal |
| `-config FILE` | Load node settings from a YAML file |
| `-check-ollama` | Check that Ollama is reachable, then exit |
| `-check-ollama-ps` | Show models loaded in Ollama, then exit |
| `-check-ollama-models` | Show models available in Ollama, then exit |
| `-version` | Print the version, then exit |
| `-help` | List all flags |

Workers are started the same way, with `-api-address` (or `-config` containing `api_address`). **Workers have no orchestrator flags:** the flags below are set on the master only.

## Orchestrator mode (master)

| Flag | Default | Short description |
|---|---|---|
| `-master URLS` | none | Run as master of these comma-separated worker URLs |
| `-unattended` | off | Auto-approve dispatches; the final answer still needs you |
| `-output-dir PATH` | none | Existing folder on every worker for written files, which are copied to the master |
| `-run-timeout DURATION` | `2h` | Time limit of one worker run segment (`1m` to `24h`) |
| `-node-wait DURATION` | `5m` | How long to retry an unreachable worker or orchestrator model |
| `-max-runs N` | `64` | Maximum runs and tasks per objective |
| `-parallel N` | `8` | Maximum active runs at once |
| `-per-node N` | `2` | Maximum active runs per worker |
| `-task-retries N` | `1` | Retries of a failed task |
| `-context-tokens N` | `4096` | Recent-history budget of each worker run |
| `-max-steps N` | `30` | Master steps before it asks to continue (default follows `RECON_MAX_ITERATIONS`) |
| `-version` | | Print the version, then exit |
| `-help` | | List all flags |

`-master` cannot be combined with `-api-address` or `-config`. The other flags in this table, except `-version` and `-help`, work only with `-master`.
