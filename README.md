# kluster-mcp

A [Model Context Protocol](https://modelcontextprotocol.io) server for troubleshooting
Kubernetes clusters, built with the official
[Go SDK](https://github.com/modelcontextprotocol/go-sdk).

It lets an MCP client (Claude Code, Claude Desktop, MCP Inspector, ...) inspect pods,
logs, events, nodes and deployments, and, unless started with `--readonly`, take a few
remediation actions. It runs over **stdio** (launched by the client) or **Streamable
HTTP** (a long-running server shared by many users).

For shared deployments it adds enterprise access control:

- **OIDC authentication.** Each caller is identified by a JWT from your identity
  provider (Okta, Entra ID, Keycloak, Dex, ...). OAuth discovery lets MCP clients log
  users in.
- **Authorization policy.** A YAML file decides which tools each user or group
  may call, with guardrails on namespaces and replica counts. It is default-deny,
  hot-reloaded, and validated in CI.
- **Kubernetes impersonation.** Every API call is made *as the calling user*, so
  Kubernetes RBAC has the final say and the audit log shows the real person.

```
Client ──JWT──▶ OIDC verifier ──▶ MCP policy (policy.yaml) ──▶ Kubernetes RBAC (as the user)
                 who are you?      may you use this tool?       may you touch this resource?
```

## Documentation

| | |
|---|---|
| [Architecture](docs/architecture.md) | Components, request pipeline, trust boundaries |
| [Configuration reference](docs/configuration.md) | Every flag and environment variable |
| [Connecting MCP clients](docs/clients.md) | Claude Code, Claude Desktop, MCP Inspector, curl |
| [Authentication](docs/authentication.md) | None, shared token or OIDC; identity provider setup |
| [Authorization policy](docs/authorization-policy.md) | Policy file reference, decision rules, examples |
| [Kubernetes impersonation](docs/kubernetes-impersonation.md) | Per-user RBAC and audit, ServiceAccount setup |
| [Deployment](docs/deployment.md) | Step-by-step in-cluster deployment |
| [Security model](docs/security.md) | Threat model and hardening checklist |
| [Development](docs/development.md) | Project layout, adding a tool, tests |
| [Troubleshooting](docs/troubleshooting.md) | Error messages and fixes |

## Quick start

Requires Go 1.27+ and access to a cluster through a kubeconfig.

```sh
make build                                   # -> bin/kluster-mcp

# use it from Claude Code over stdio, read-only
claude mcp add k8s -- "$PWD/bin/kluster-mcp" --readonly
```

Then ask: *"Which pods in `payments` are unhealthy, and why?"*

Other ways to run it:

```sh
# Streamable HTTP on localhost (no token needed on loopback)
./bin/kluster-mcp --transport http --readonly

# shared server with a bearer token
export KLUSTER_MCP_AUTH_TOKEN="$(openssl rand -hex 32)"
./bin/kluster-mcp --transport http --addr :8080 --readonly

# enterprise: OIDC + policy + impersonation
./bin/kluster-mcp --transport http --addr :8080 --stateless \
  --oidc-issuer-url https://login.example.com --oidc-audience kluster-mcp \
  --public-url https://k8s-mcp.example.com/mcp \
  --policy examples/policy.yaml --impersonate

# check a policy file (no cluster needed)
./bin/kluster-mcp --validate-policy --policy examples/policy.yaml
```

See [Deployment](docs/deployment.md) to run it in a cluster with the manifests in
[`deploy/kubernetes/`](deploy/kubernetes/).

## Tools

### Read-only (always available)

| Tool               | What it's for |
|--------------------|---------------|
| `list_namespaces`  | Namespaces with phase and age. |
| `list_nodes`       | Node readiness, `SchedulingDisabled`, active pressure conditions, kubelet version, allocatable CPU/memory. |
| `list_pods`        | kubectl-style status (`CrashLoopBackOff`, `ImagePullBackOff`, `Init:Error`, `Evicted`...), ready count, restarts, node. Label/field selectors and `allNamespaces`. |
| `describe_pod`     | Container state and last termination (exit code, `OOMKilled`...), restarts, requests/limits, conditions, owner, events. |
| `get_pod_logs`     | Container logs. `previous: true` for crash loops; `tailLines` (default 200, max 5000), `sinceSeconds`. Capped at 1 MiB. |
| `list_events`      | Events oldest to newest; filter by `warningsOnly`, `objectKind`, `objectName`, or all namespaces. |
| `list_deployments` | Ready/updated/available replicas and unhealthy conditions (`ProgressDeadlineExceeded`, `ReplicaFailure`). |

### Mutating (only without `--readonly`)

| Tool                 | Effect |
|----------------------|--------|
| `delete_pod`         | Deletes a pod. Controller-managed pods are recreated. |
| `scale_deployment`   | Sets a deployment's replica count through the `scale` subresource. |
| `restart_deployment` | Rolling restart, same as `kubectl rollout restart`. |

Every tool sends MCP [tool annotations](https://modelcontextprotocol.io/specification/server/tools)
(`readOnlyHint`, `destructiveHint`, ...), so clients can ask for confirmation before
running a mutating tool.

**Who can use which tool** is decided by three things, all of which must agree:
`--readonly` (are mutating tools registered at all?), the
[policy](docs/authorization-policy.md) (does a role grant the tool with these
arguments?), and Kubernetes RBAC (with [impersonation](docs/kubernetes-impersonation.md),
as the calling user).

## Development

```sh
make test          # all tests, including an end-to-end OIDC → policy → impersonation test
make fmt vet lint
make policy-check  # validate examples/policy.yaml
```

See [Development](docs/development.md) for the project layout and how to add a tool.
