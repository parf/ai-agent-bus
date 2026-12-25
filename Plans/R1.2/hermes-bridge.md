# Hermes ↔ AI-Agent-Bus Bridge

**Architecture proposal · v0.1 · 2026-12-25**

## 1. Objective

Connect Hermes Agent and AI-Agent-Bus (AB) as peer runtimes. Agents attached to either system should discover and invoke capabilities exported by the other, delegate work to remote sessions, and exchange progress and lifecycle events.

Hermes is not merely another LLM endpoint. It is a runtime with a rich plugin registry, tool execution, memory, messaging, skills and agent management. AB should make selected capabilities reusable by its other runtimes (Claude Code, Codex, OpenCode, custom services) while retaining Hermes' own execution policies.

**Principles:** no Hermes fork, no mandatory LLM call for deterministic tools, no duplication of plugin implementations, explicit exports, native approval enforcement, and a runtime-neutral AB contract.

## 2. Architecture

```mermaid
flowchart TB
    C[Claude Code] <--> AB[AI-Agent-Bus daemon]
    X[Codex CLI] <--> AB
    O[Other runtimes] <--> AB
    AB <--> G[AB Hermes adapter / Go]
    G <--> P[Agent Bus Bridge / Hermes Python plugin]
    P <--> H[Hermes gateway and tool registry]
    H <--> T[Native plugin tools]
    H <--> M[MCP tools]
    H <--> S[Agent sessions]
    H <--> W[Messaging and other services]
    H -->|Imported AB tools| A[AB MCP server]
    A --> AB
```

Two independently deployable pieces:
- **AB Hermes adapter (Go):** gateway client, discovery cache, session mapping, event synchronization, reconnect, authorization and routing.
- **Hermes AB plugin (Python):** native RPC endpoints, controlled tool dispatch, lifecycle hooks, and optional AB-specific commands. Hermes imports AB tools using its MCP client initially.

AB is the routing layer; Hermes remains the authority for its own profiles, approved tools and sessions. AB does not read Hermes' internal plug-in files or call raw tool handlers directly.

## 3. Integration surfaces

| Mode | Purpose | LLM required |
| --- | --- | --- |
| Tool RPC | Call an existing exported tool by name and JSON arguments | Only if the tool itself needs a model |
| Agent RPC | Submit a prompt or task to a remote session | Yes |
| Events | Forward state, lifecycle, progress, and approval notifications | No |
| Capability discovery | Publish tool names, argument schemas and constraints | No |

Not every plugin is remotely callable. A plugin may expose tools, hooks, slash commands, provider backends, and/or UI components. **Phase 1 exports only deliberately allowlisted registered tools.** Memory engines, UI components, and runtime hooks require dedicated adapters if exposed at all.

## 4. Direction A: AB calling Hermes

1. AB establishes an authenticated connection to the Hermes gateway.
2. AB calls the bridge discovery method.
3. The bridge returns the allowed tools with their schemas; AB registers them under a Hermes namespace.
4. An AB client invokes an exported tool with structured arguments.
5. The bridge resolves the session and profile, rechecks the allowlist and invokes the native Hermes dispatcher.
6. Hermes enforces native permissions and approvals. The bridge returns the result or a structured failure.

Candidate user-facing AB CLI syntax (proposal, not existing commands):

```bash
ab tools list hermes
ab tools call hermes.default.web_search '{"query":"PHP releases"}'
ab tools call hermes.default.ha_get_state '{"entity_id":"sensor.temperature"}'
```

Tool names in examples depend on the installed plugins and toolsets.

### Hermes gateway RPC contract

Use the existing gateway JSON-RPC WebSocket interface where supported by the installed release. Register methods under the bridge's plugin namespace.

| Method suffix | Purpose |
| --- | --- |
| bridge.status | Protocol version, runtime identity, health and supported capabilities |
| tools.list | List allowed tools and their schemas |
| tools.call | Execute a tool or return an asynchronous operation ID |
| operations.get | Retrieve operation state/result |
| operations.cancel | Request cancellation, when supported |
| sessions.list | List bridge-authorized sessions |
| sessions.create | Open a new authorized session |
| sessions.submit | Submit an agent task |
| sessions.cancel | Request task interruption |

Example wire request (proposed bridge methods):

```json
{
  "jsonrpc": "2.0",
  "id": "rpc-42",
  "method": "plugin.agentbus.tools.call",
  "params": {
    "session_id": "local-123",
    "name": "web_search",
    "arguments": {"query": "PHP releases"},
    "request_id": "ab-01",
    "timeout_ms": 30000
  }
}
```

Example synchronous result:

```json
{
  "jsonrpc": "2.0",
  "id": "rpc-42",
  "result": {
    "operation_id": "op-01",
    "status": "succeeded",
    "output": {"items": []}
  }
}
```

Output is illustrative, not the schema of a particular Hermes tool. Preserve structured data, text and media references where supported; avoid silently flattening all responses into strings.

For long operations, return status `accepted` and an operation ID immediately; poll or subscribe to completion. Do not block the gateway client's request lane during long-running work. Cancellation is best-effort; it does not undo side effects.

### Hermes implementation seam

The documented traditional plugin API exposes `ctx.register_rpc(name, handler)` and `ctx.dispatch_tool(name, args)`. The latter is a stable dispatch interface documented for hooks and slash commands. **RPC-to-dispatch behavior is the first integration test**, especially session binding and approval enforcement. No fallback may bypass the native dispatcher if it cannot safely authorize a call.

Minimal RPC smoke test:

```python
def register(ctx):
    def ping(params, *, session_id=None, **kwargs):
        return {"ok": True, "session_id": session_id}

    ctx.register_rpc("bridge.ping", ping)
```

Suggested manifest:

```yaml
name: agentbus
version: "0.1.0"
description: Controlled bidirectional AI-Agent-Bus bridge
```

The ping endpoint is a discovery/transport smoke test, not a production tool dispatcher. Use the installed Hermes version's supported public discovery APIs to obtain tool schemas. If no suitable listing API is available, start with explicitly configured schemas and individually vetted exports instead of depending on private registries.

## 5. Direction B: Hermes calling AB

Start with a standard MCP server implemented by or backed by AB. Hermes already supports local stdio and remote HTTP MCP servers.

Example Hermes config (placeholder binary):

```yaml
mcp_servers:
  agentbus:
    command: /usr/local/bin/agentbus-mcp
```

Recommended minimal AB tools:

| MCP tool | Input | Output |
| --- | --- | --- |
| sessions_list | filters | Authorized sessions |
| session_create | runtime, project, options | Session ID |
| session_send | session ID, prompt, request ID | Operation ID |
| session_status | session ID | Status |
| session_cancel | session ID, operation ID | Cancellation acknowledgement |
| operation_get | operation ID | State and result |
| tools_list | namespace | Exported tool schemas |
| tool_call | name, arguments | Validated result or operation ID |

Hermes may prefix imported MCP names internally (for example `mcp_agentbus_sessions_list`). MCP enables model-driven discovery without writing a native Python wrapper for each AB service. Add a native AB plugin tool or slash command only when deeper session context or event coupling is necessary.

MCP calls should use dedicated scoped credentials and must not automatically inherit access to every AB session or connected service.

## 6. Runtime-neutral capability contract

Suggested Go interface; merge it into AB's existing contracts rather than creating a parallel registry:

```go
type RuntimeBridge interface {
    Discover(ctx context.Context) ([]ToolDescriptor, error)
    Call(ctx context.Context, req ToolRequest) (Operation, error)
    Submit(ctx context.Context, req TaskRequest) (Operation, error)
    GetOperation(ctx context.Context, id string) (Operation, error)
    Cancel(ctx context.Context, id string) error
    Subscribe(ctx context.Context, cursor string) (<-chan Event, error)
}
```

Assume types and authenticated identity are defined by AB's existing framework. Suggested descriptor fields:

- Stable namespace, runtime instance ID, profile ID, native tool name.
- Description, JSON Schema input, optional output schema.
- Read/write classification, required grants, timeout, streaming support, availability.
- Schema revision and origin runtime.

Canonical names: `hermes.<profile>.<tool>` and `agentbus.<runtime>.<tool>`. Include the runtime instance in IDs if multiple instances use the same namespace. Keep transport-local aliases separate from durable identifiers.

## 7. Events and reliability

```json
{
  "version": 1,
  "event_id": "evt-01",
  "type": "tool.completed",
  "source": "hermes:node-a",
  "origin": "agentbus:node-b",
  "session_id": "local-123",
  "correlation_id": "ab-01",
  "operation_id": "op-01",
  "sequence": 17,
  "timestamp": "2026-12-25T12:00:00Z",
  "hop_count": 1,
  "payload": {"name": "web_search", "status": "succeeded"}
}
```

| Event family | Examples |
| --- | --- |
| Session | started, updated, completed, failed |
| Task | accepted, progress, completed, cancelled |
| Tool | started, completed, failed |
| Capability | added, updated, removed |
| Approval | required, resolved, expired |
| Runtime | connected, disconnected, degraded |

Exact Hermes hook names and event payloads are version-dependent; map supported hooks onto this AB-owned normalized event vocabulary. Forward metadata by default, not prompts, tool arguments, secrets or raw results.

- At-least-once delivery for durable events; deduplicate by event ID.
- Persist a cursor per source and subscription where replay is supported; report gaps explicitly.
- Match completions by operation ID; use sequence numbers per session/source, not as a global ordering.
- Never blindly retry a timed-out side-effecting call. Request IDs, operation lookup and deduplication are necessary; they are not a universal exactly-once guarantee.
- Preserve original event origin and refuse echo forwarding or excessive hops.
- Bound worker queues and in-flight requests; propagate deadlines and surface backpressure.
- Avoid holding locks across remote calls. Detect recursive tool routing (A→B→A) using invocation ancestry and a depth limit.
- On reconnect, rediscover tool schemas, invalidate stale descriptors and reconcile outstanding operations.

## 8. Security boundary

Treat the bridge as a privileged integration, not an unrestricted proxy.

| Risk | Mitigation |
| --- | --- |
| Arbitrary tool execution | Explicit allowlist per runtime/profile; deny by default |
| Privilege escalation | Intersection of caller grants, bridge policy and target native policy |
| Approval bypass | Route through native dispatcher; fail closed if approval cannot be presented |
| Session confusion | Verify target profile and session ownership server-side |
| Secrets exposure | Redact logs; exclude credentials/config, raw transcripts and sensitive payloads from discovery/events |
| Prompt injection | Treat remote tool results as untrusted data; never grant permissions based on output |
| Cyclic invocation | Origin tracking, ancestry and hop limits |
| Duplicate writes | Idempotency records where supported; unknown outcome is not safe to retry |

For the MVP, use a single dedicated Hermes profile, local authenticated gateway connection, read-only tool exports, and no arbitrary terminal/file access. On remote hosts, bind privately and use authenticated encrypted transport plus scoped service credentials. Do not expose a gateway bearer token to arbitrary agents.

Human approval notifications can cross the bridge, but the approval decision must be tied to the original operation, authenticated actor, requested scope and expiration. A session message is not an authorization token.

## 9. Deployment layout

```text
ai-agent-bus/
  adapters/hermes/
    client.go
    discovery.go
    operations.go
    sessions.go
    events.go
    policy.go
    adapter_test.go
  integrations/hermes-agentbus/
    plugin.yaml
    __init__.py
    rpc.py
    discovery.py
    dispatcher.py
    events.py
    tests/
  docs/integrations/hermes.md
```

Illustrative AB YAML policy, not a current AB configuration format:

```yaml
bridges:
  hermes:
    enabled: true
    endpoint: ws://127.0.0.1:PORT/api/ws
    credential_ref: hermes-bridge
    profile: default
    exports:
      - web_search
    default_policy: deny
    max_in_flight: 4
    timeout_ms: 30000
    max_hops: 2
```

Replace the endpoint/port and credential mechanism with the supported gateway attach protocol for the installed release. Use its documented authentication; do not guess ticket or header formats.

## 10. Roadmap and acceptance tests

| Phase | Deliverable | Acceptance test |
| --- | --- | --- |
| 0 | Version/capability probe | Authenticated ping; confirm public APIs and gateway behavior |
| 1 | Hermes tool RPC | Discover one allowed read-only tool; call from Go without a prompt; deny an unlisted tool |
| 2 | AB MCP | Hermes discovers AB session tools and calls a read-only endpoint |
| 3 | Agent tasks | Hermes submits a task to an authorized Codex/Claude session; AB submits a Hermes task |
| 4 | Event exchange | Show progress/completion, reconnect without duplicate events, cancellation status |
| 5 | Security and resilience | Approval fail-closed test, cross-profile access denial, timeout and duplicate-write tests |
| 6 | Generalization | Reuse the RuntimeBridge interface for a second agent ecosystem |

### MVP definition of done

- Both runtimes list and invoke at least one read-only capability of the other.
- The Hermes call executes through the native tool dispatcher, not a model prompt or private handler.
- Invalid schemas, unauthorized sessions and non-allowlisted tools are rejected.
- RPC response and MCP results are traceable by correlation ID.
- Reconnect, timeout and error states are observable.
- No source-code patch to Hermes is necessary.

## 11. Documentation and version caveats

- [Hermes programmatic integration / gateway](https://hermesagent.com/docs/developer-guide/programmatic-integration)
- [Hermes plugin development guide — RPC, hooks, dispatch](https://hermesagent.com/docs/developer-guide/plugins)
- [Hermes Python SDK reference](https://hermesagent.com/docs/developer-guide/plugins/sdk) — the documentation labels the SDK unreleased; prefer the traditional API for the initial compatibility probe.
- [Hermes MCP configuration](https://github.com/NousResearch/hermes-agent/blob/main/apps/docs/content/en/user-guide/features/mcp.md)
- [Official MCP Serve plugin](https://github.com/NousResearch/hermes-official-plugins/tree/main/mcp-serve) — useful for its documented subset of capabilities; not a general export of every native plugin.
- [Hermes Code Bridge](https://github.com/xuyang-liu16/hermes-code-bridge) — a related external coding-agent orchestration approach.

This is a proposed design, not a tested implementation. AB source code was not inspected for this artifact; CLI examples, configuration format, file layout, RPC methods, and Go interfaces should be reconciled with the existing AB daemon/API. Hermes APIs are version-sensitive; Phase 0 must verify the installed build's discovery, dispatch context, authentication, and approval semantics.

## 12. Strategic direction

**AI-Agent-Bus as an interoperability bus for agent ecosystems.**

Hermes retains its native plugin ecosystem; AB provides shared capability discovery, routing, session coordination, and events. Once this boundary is runtime-neutral, the same contract can connect other agent ecosystems without recreating their tools.
