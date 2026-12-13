# Service lifecycle hooks

Set optional shell commands in `[services.<name>.hooks]` in `rundevrun.toml`.

| Hook | When it runs | Example use |
| --- | --- | --- |
| `before_start` | After build and before launching the service process. | Apply database migrations. |
| `after_start` | After the process passes its startup check. | Register the service with another tool. |
| `before_stop` | Before rundevrun stops the service process. | Drain work or run `docker compose down`. |
| `after_stop` | After rundevrun stops the service process. | Remove temporary files. |

`restart` and `switch` can run stop hooks for the old run and start hooks for
the replacement. Each hook runs through `/bin/sh -c` in the service's `cwd`.
Set `hook_timeout` on the service to change the default timeout of 60 seconds per
hook. Hooks use the service [environment and placeholders](TECH_SPEC.md#commands-and-environment).
rundevrun saves the stop commands, working directory, and environment at startup.
Changes to a stop hook take effect with the next run.

Hooks also receive these environment variables:

| Variable | Value |
| --- | --- |
| `RDR_REASON` | Lifecycle reason, such as `up`, `down`, `restart`, or `switch`. |
| `RDR_INSTANCE_ID` | Service instance ID. |
| `RDR_OLD_WORKTREE`, `RDR_NEW_WORKTREE` | Old and new worktree paths when applicable. |
| `RDR_OPERATION_ID` | ID shared by hooks in the same operation. |

## Docker Compose

Run Compose in the foreground and use `before_stop` to tear down the stack.

```toml
version = 1

[project]
name = "example"

[services.stack]
command = "docker compose up"

[services.stack.hooks]
before_stop = "docker compose down"
```

`rundevrun up stack` starts the stack. `rundevrun down stack` runs
`docker compose down` in the same working directory and environment.
If you pass Compose options such as `--project-name` or `--file`, use the same
options for both commands.

## Hook failures

A failed `before_start` blocks the launch. A failed `after_start` reports an
error and leaves the process running. A failed `before_stop` blocks rundevrun's
process shutdown. A failed `after_stop` reports an error after shutdown.

Run `rundevrun status --json` to see the latest hook's phase and `log_path` for the
service. The log contains the hook's stdout and stderr.

Failed or interrupted stop hooks require an explicit retry. Before retrying,
check the log and account for any changes the hook already made. To retry a
failed stop hook for `stack`, run `rundevrun down stack --retry-hooks`. The retry
uses the command saved at startup.
