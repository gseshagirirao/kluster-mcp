# Architecture

kluster-mcp is a single Go binary that exposes Kubernetes troubleshooting
tools over the [Model Context Protocol](https://modelcontextprotocol.io). It is
built on the official MCP Go SDK and client-go.

## Components

```
cmd/kluster-mcp/
  main.go        flag parsing, wiring (newApp), stdio transport, --validate-policy
  http.go        Streamable HTTP: authenticator, bearer auth, /healthz,
                 OAuth protected resource metadata, graceful shutdown

internal/config  command-line flags → Config, with all validation
internal/authz   identity, policy engine, policy hot reload, MCP middleware,
                 Kubernetes impersonation transport, OIDC token verifier
internal/obs     request logging: one line per MCP request, one per Kubernetes call
internal/kube    client-go clientset from kubeconfig or in-cluster credentials
internal/tools   the MCP tools (list_pods, get_pod_logs, delete_pod, …)
internal/version build version, set with -ldflags
```

Dependencies point one way: `cmd` wires everything together; `authz`, `obs`,
`kube` and `tools` don't import each other. `tools` only knows
`kubernetes.Interface`, so it is unaware of authentication, policy and
impersonation, and can be tested with client-go's fake clientset.

## Request pipeline (HTTP transport)

One `tools/call` passes through these stages, outermost first:

```
HTTP request
 │
 ├─ 1. net/http mux             /healthz and /.well-known/* are served here, unauthenticated
 ├─ 2. RequireBearerToken       verify the JWT (OIDC) or shared token → 401 on failure
 │                              puts auth.TokenInfo{UserID, Extra[groups]} on the request
 ├─ 3. CrossOriginProtection    rejects browser cross-site requests
 ├─ 4. Streamable HTTP handler  MCP sessions, JSON-RPC framing, SSE
 │
 │   MCP receiving middleware (mcp.Server.AddReceivingMiddleware)
 ├─ 5. obs.Middleware           log method, tool, args, user, duration, result
 ├─ 6. authz.Middleware         Identity → context;
 │                              tools/call: policy.Authorize → tool error if denied
 │                              tools/list: hide tools the user may not use
 │
 ├─ 7. tool handler             internal/tools, calls client-go with the request context
 │
 │   client-go transport (rest.Config.Wrap)
 ├─ 8. ImpersonatingTransport   reads Identity from context; adds Impersonate-User /
 │                              Impersonate-Group; refuses calls with no identity
 ├─ 9. obs.WrapTransport        log verb, path, status, "as" user, MCP request id
 └─10. client-go auth           the pod's ServiceAccount token → Kubernetes API server
                                Kubernetes RBAC evaluates the impersonated user → 403 on failure
```

The **request context** is the thread that ties it together. Stage 6 stores
the caller's identity in it, the tool handler passes it to client-go
unchanged, and stage 8 reads it back. Tool handlers don't change at all to
support per-user access.

In **stdio** mode there is no HTTP layer and no caller identity: stages 1–4
and 8 don't exist, and the server acts with the kubeconfig credentials of the
person who launched it. `--policy` and `--impersonate` are rejected with stdio.

## Where each decision is made

| Question | Decided by | Configured in | Failure looks like |
|---|---|---|---|
| Who is calling? | OIDC verifier or shared token | `--oidc-*` flags or `$KLUSTER_MCP_AUTH_TOKEN` | HTTP 401 |
| May they use this tool, with these arguments? | `authz.Policy` | policy file | tool result with `isError: true`, "permission denied by MCP server policy" |
| May this user act on this Kubernetes resource? | Kubernetes RBAC | Roles and RoleBindings | tool result with `isError: true`, "… is forbidden: User "oidc:…" cannot …" |

## Trust boundaries

- **Client → server.** The MCP client is untrusted. Everything it sends,
  including tool arguments chosen by an AI model, is checked: the token by the
  verifier, the tool and arguments by the policy, the resource access by
  Kubernetes.
- **Identity provider → server.** The server trusts JWTs signed by the
  configured issuer's keys (fetched over HTTPS from its JWKS endpoint), for the
  configured audience. It trusts the username and groups claims in them.
- **Server → Kubernetes.** The API server trusts the server's ServiceAccount to
  impersonate. That makes the ServiceAccount token sensitive. See
  [Security model](security.md#protecting-the-impersonation-credential).

## Design choices

- **Two layers, not one.** The MCP policy handles what Kubernetes RBAC can't:
  per-tool permissions, argument guardrails like replica caps, and rules
  specific to AI use. Kubernetes RBAC stays the final authority on resources, so
  a bug or gap in the policy can't give anyone more than their own RBAC allows.
- **Default deny, fail closed.** No matching role means no access. Arguments
  that can't be read unambiguously are rejected. A Kubernetes call without an
  identity is refused instead of falling back to the ServiceAccount. A bad
  policy edit keeps the previous policy.
- **Hidden, not just rejected.** `tools/list` only shows tools the user may
  call, so the model doesn't plan around tools it can't use.
- **Denials are tool errors.** A denied call returns a normal tool result with
  `isError: true` and the reason, so the model can explain it to the user.
- **No new state.** The policy is a file and identity comes from the token.
  Replicas are interchangeable, so `--stateless` scales horizontally.
