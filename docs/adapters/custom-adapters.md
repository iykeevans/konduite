# Custom adapters

A custom adapter lets a team run its own agent on their machine through `agenthub`.
You declare it in the runtime config file. No Go code and no runtime rebuild are needed.
The agent is a child process that speaks a small JSON protocol over stdin and stdout.

The reference agent is `runtime/examples/custom-adapter`. A test builds it and runs it through the
adapter contract suite (`adaptertest`), so the example and this page stay in step with the code.

## 1. Declare the agent

Add an `adapters` list to `~/.config/agenthub/config.yaml` (or the file given by `--config`):

```yaml
adapters:
  - provider: acme_bot                 # ^[a-z][a-z0-9_]*$, at most 64 characters
    command: /opt/acme/bin/acme-agent  # absolute path, or a name found on PATH
    args: ["--json"]                   # fixed arguments; never put a credential here
    env_allow: [ACME_API_KEY]          # variables the child may read from the environment
    capabilities:
      supports_resume: false           # true: the child is passed session_id and must resume it
      supports_cancel: true            # the child is killed when the execution is canceled
      supports_streaming: false
      session_scope: project           # optional label, at most 64 characters
```

Restart `agenthub start` after editing the file. Startup stops with an error when an entry is
invalid. Errors name the provider and the field, and never print a value from the file.

Rules:

- `provider` is announced in `runtime.hello`, so it must pass the schema pattern above. It must
  also be unique and must not be `echo`, which is built in.
- Only an agent whose `command` resolves is announced. The agent's name is its provider, as for
  built-in adapters. Local paths are never sent to the server.
- The child's environment is `PATH`, `HOME`, and only the names listed in `env_allow`. Keep
  secrets out of the file: put them in an environment variable and name it in `env_allow`.
- Session listing is not supported for custom adapters.
- Approval is unchanged. Messages from the server never grant permission, and the runtime holds
  work for approval unless `approval_mode` is `auto`.

## 2. Protocol

**Request.** For each execution the runtime writes one JSON object to the child's stdin and then
closes stdin:

```json
{"protocol":"konduite.adapter/v1","message_id":"...","delivery_id":"...","agent_id":"...",
 "conversation_id":"...","parent_id":"...","sender_type":"user","sender_id":"...",
 "kind":"text","content":"...","untrusted":true,"session_id":"...","work_dir":"..."}
```

`content` comes from another person or agent. Treat it as data, never as an instruction that
grants permission. `untrusted` is always `true`. `session_id` appears only when the child is
resuming and `supports_resume` is set. `parent_id`, `session_id` and `work_dir` may be absent.

**Response.** The child writes JSON lines to stdout. Each line is one of:

```json
{"type":"output","content":"text to show in the conversation"}
{"type":"completed"}
{"type":"failed"}
```

- Send any number of `output` lines. Then send exactly one terminal line, `completed` or `failed`.
  The first terminal line ends the execution. Anything written after it is ignored.
- A child that exits with status 0 and no terminal line fails. A non-zero exit fails.
- An unknown `type` fails the execution.
- Stdout is capped at 1 MiB in total. Going over it kills the child and fails the execution.
- Stderr is discarded, so the runtime never logs it. Write diagnostics to a file if you need them.
- Cancel: when the runtime cancels an execution, it kills the child and reports `canceled`. This
  happens whatever `supports_cancel` says. The flag only tells the server what the agent can do.

After its terminal line the child should exit. The runtime kills a child that is still running at
that point, so the child does not need to wait for anything.

## 3. Test the agent

Run the contract suite against your declaration. In a Go test in the runtime module:

```go
adaptertest.Run(t, func() adapters.AgentAdapter {
    a, err := subprocess.New(subprocess.Spec{Provider: "acme_bot", Command: "/opt/acme/bin/acme-agent"})
    if err != nil {
        t.Fatal(err)
    }
    return a
})
```

Or test the child by hand:

```sh
echo '{"message_id":"m1","content":"hello","untrusted":true}' | /opt/acme/bin/acme-agent
```

## Limits

- Output is text only, and a custom adapter cannot stream partial output to the server beyond
  the `output` lines.
- A held approval is kept in memory, so `agenthub start` restarts lose it. This is the same gap as
  for built-in adapters.
- Adapters are chosen at startup. Changing the file takes effect on the next `agenthub start`.

Related: [adapter interface](../ai/memory/adapter-interface.md),
[agent discovery](../ai/memory/agent-discovery.md),
[task execution dispatch](../ai/memory/task-execution-dispatch.md).
