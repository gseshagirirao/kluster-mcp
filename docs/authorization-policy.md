# Authorization policy

The policy file decides **which MCP tools each caller may use, and with which
arguments**. It is enforced inside the MCP server, before a tool runs.

It complements Kubernetes RBAC and doesn't replace it:

| | MCP policy (this file) | Kubernetes RBAC (with `--impersonate`) |
|---|---|---|
| Grants by | MCP tool (`delete_pod`, `list_*`) | API resource and verb (`pods`, `delete`) |
| Can express | "may restart but not delete", "max 20 replicas", "never in kube-system", "hide tools from the model" | "may delete pods in payments" |
| Sees | tool name and arguments | the actual API request |
| Has the final say | no | **yes** |

A call must pass **both**. A gap in the policy can't give anyone more than
their own RBAC allows; a gap in RBAC can be narrowed by the policy.

- [Enabling it](#enabling-it)
- [File format](#file-format)
- [How a decision is made](#how-a-decision-is-made)
- [Guardrails](#guardrails)
- [Worked example](#worked-example)
- [What the user and the model see](#what-the-user-and-the-model-see)
- [Validating, deploying and reloading](#validating-deploying-and-reloading)
- [Audit log](#audit-log)
- [Recipes](#recipes)
- [Limitations](#limitations)

## Enabling it

```sh
kluster-mcp --transport http \
  --oidc-issuer-url https://login.example.com --oidc-audience kluster-mcp \
  --policy /etc/kluster-mcp/policy.yaml
```

The policy needs to know who is calling, so it requires the HTTP transport
with authentication: OIDC, or a shared token (whose identity is always the
user `static-token`). Without `--policy`, every authenticated caller can use
every registered tool.

## File format

```yaml
version: 1                      # required; must be 1

roles:                          # named sets of tools + guardrails
  <role-name>:
    description: <text>         # optional, for humans
    tools: [<pattern>, ...]     # required, non-empty
    guardrails:                 # optional
      allowNamespaces: [<pattern>, ...]
      denyNamespaces:  [<pattern>, ...]
      denyAllNamespaces: <bool>
      maxReplicas: <int>

bindings:                       # who gets which role
  - role: <role-name>
    groups: [<group>, ...]      # IdP group names, WITHOUT the impersonation prefix
    users:  [<user>, ...]       # user names as in the username claim
```

### Fields

| Field | Type | Meaning |
|---|---|---|
| `version` | int | Must be `1`. |
| `roles.<name>.tools` | list of patterns | Tools this role may call. Glob syntax: `*` matches any run of characters, `?` one character, `[abc]` a class. `list_*` matches every list tool; `*` matches all tools. |
| `roles.<name>.guardrails.allowNamespaces` | list of patterns | If set, namespaced tools may only target matching namespaces. Also forbids `allNamespaces: true`. |
| `roles.<name>.guardrails.denyNamespaces` | list of patterns | Namespaced tools may not target matching namespaces. Also forbids `allNamespaces: true`, since that would include denied namespaces. |
| `roles.<name>.guardrails.denyAllNamespaces` | bool | Forbid `allNamespaces: true` even without namespace lists. |
| `roles.<name>.guardrails.maxReplicas` | int ≥ 0 | Upper limit for the `replicas` argument of `scale_deployment`. |
| `bindings[].role` | string | Must name a role defined above. |
| `bindings[].groups` | list | Grant the role to anyone in any of these groups. |
| `bindings[].users` | list | Grant the role to these users. At least one of `groups` or `users` is required. |

Parsing is **strict**: an unknown field (for example `denyNamespace` missing
its `s`) is an error, not something silently ignored.

### Tool names

| Tool | Scope | Arguments the guardrails look at |
|---|---|---|
| `list_namespaces` | cluster | — |
| `list_nodes` | cluster | — |
| `list_pods` | namespaced | `namespace`, `allNamespaces` |
| `list_events` | namespaced | `namespace`, `allNamespaces` |
| `list_deployments` | namespaced | `namespace`, `allNamespaces` |
| `describe_pod` | namespaced | `namespace` |
| `get_pod_logs` | namespaced | `namespace` |
| `delete_pod` | namespaced | `namespace` |
| `restart_deployment` | namespaced | `namespace` |
| `scale_deployment` | namespaced | `namespace`, `replicas` |

The mutating tools (`delete_pod`, `restart_deployment`, `scale_deployment`)
don't exist at all when the server runs with `--readonly`, whatever the policy says.

## How a decision is made

For every `tools/call`:

1. **Find the caller's roles**: every binding that lists the user or any of
   their groups. No roles → **deny** ("no role is bound to this user or their groups").
2. **For each of those roles**, in binding order:
   - skip it if none of its `tools` patterns match the tool;
   - otherwise check **that role's** guardrails against the arguments. If they
     pass → **allow**, and record the role name.
3. Nothing allowed it → **deny**, with the reason from the last role that
   matched the tool, or "no role grants tool …".

Points to note:

- **Default deny.** There is no "allow everything" fallback.
- **Any one role is enough.** Roles add permissions; nothing in the policy
  takes permissions away from another role.
- **Guardrails belong to their role.** They are never mixed across roles. A
  user who is both `viewer` (no guardrails, read tools) and `payments-oncall`
  (only payments) can still read logs in `checkout`, through `viewer`, but can
  only delete pods in payments.
- **The namespace checked is the one actually used.** If the call omits
  `namespace`, the server's default namespace (from its kubeconfig context) is
  checked, because that's what the tool will use.
- **Cluster-scoped tools** (`list_nodes`, `list_namespaces`) ignore namespace
  guardrails. Use the `tools` list to control them.

`tools/list` is filtered with step 1 and the `tools` patterns only. A user sees
a tool if any of their roles lists it, even if guardrails will later restrict
how they can call it. The filtered list is marked `cacheScope: private` with no
TTL, so clients don't share or keep it.

## Guardrails

Guardrails stop calls the model could plausibly make by mistake, or be talked
into making, before they reach the cluster.

```yaml
guardrails:
  allowNamespaces: ["payments", "payments-*"]  # only these
  denyNamespaces: ["kube-*"]                   # never these (checked first)
  denyAllNamespaces: true                      # no cluster-wide lists
  maxReplicas: 20                              # no accidental scale to 2000
```

### Argument safety

Guardrails read the tool's arguments from the raw JSON the client sent. To
make sure the policy and the tool read the **same** values, the server
rejects (fails closed on) arguments that could be read two ways:

| Input | Result |
|---|---|
| `{"namespace":"a","namespace":"b"}` | denied: duplicate key |
| `{"Namespace":"kube-system"}` | denied: ambiguous key (Go's JSON decoding matches field names case-insensitively) |
| `{"replicas":"99"}` | denied: wrong type |
| anything that isn't one JSON object | denied |

## Worked example

[`examples/policy.yaml`](../examples/policy.yaml):

```yaml
version: 1
roles:
  viewer:
    tools: ["list_*", "describe_pod", "get_pod_logs"]
  responder:
    tools: ["list_*", "describe_pod", "get_pod_logs", "delete_pod", "restart_deployment"]
    guardrails:
      denyNamespaces: ["kube-*", "kluster-mcp"]
  payments-oncall:
    tools: ["*"]
    guardrails:
      allowNamespaces: ["payments", "payments-*"]
      maxReplicas: 20
  break-glass:
    tools: ["*"]
    guardrails:
      maxReplicas: 50
bindings:
  - { role: viewer,          groups: ["engineering", "support"] }
  - { role: responder,       groups: ["sre-oncall"] }
  - { role: payments-oncall, groups: ["payments-oncall"] }
  - { role: break-glass,     users:  ["platform-lead@example.com"] }
```

| Caller (groups) | Call | Decision | Reason |
|---|---|---|---|
| alice (engineering) | `get_pod_logs` ns=payments | ✅ viewer | |
| alice (engineering) | `delete_pod` | ❌ | no role grants tool "delete_pod" |
| alice (engineering) | `list_events` allNamespaces=true | ✅ viewer | viewer has no guardrails |
| bob (sre-oncall) | `delete_pod` ns=payments | ✅ responder | |
| bob (sre-oncall) | `delete_pod` ns=kube-system | ❌ | role "responder": namespace "kube-system" is denied |
| bob (sre-oncall) | `list_pods` allNamespaces=true | ❌ | allNamespaces=true is not permitted; specify a namespace |
| bob (sre-oncall) | `list_nodes` | ✅ responder | cluster-scoped: namespace rules don't apply |
| bob (sre-oncall) | `scale_deployment` | ❌ | no role grants tool "scale_deployment" |
| carol (payments-oncall) | `scale_deployment` ns=payments-eu replicas=20 | ✅ payments-oncall | |
| carol (payments-oncall) | `scale_deployment` ns=payments replicas=21 | ❌ | replicas 21 exceeds the limit of 20 |
| carol (payments-oncall) | `delete_pod` ns=checkout | ❌ | namespace "checkout" is not in the allowed namespaces |
| dave (engineering, payments-oncall) | `get_pod_logs` ns=checkout | ✅ viewer | the second role isn't needed |
| platform-lead@example.com | `scale_deployment` ns=kube-system replicas=3 | ✅ break-glass | still subject to Kubernetes RBAC |
| eve (marketing) | anything | ❌ | no role is bound to this user or their groups |

Every ✅ still goes to Kubernetes as that user when `--impersonate` is on, and
Kubernetes RBAC can still refuse it.

These cases are unit tests in `internal/authz/policy_test.go`. The end-to-end
flow (OIDC → policy → impersonation → RBAC) is tested in
`cmd/kluster-mcp/authz_e2e_test.go`.

## What the user and the model see

A denied call never reaches the tool. The client gets a normal tool result
with `isError: true`:

```json
{
  "isError": true,
  "content": [{
    "type": "text",
    "text": "permission denied by MCP server policy: cannot call delete_pod: role \"responder\": namespace \"kube-system\" is denied"
  }]
}
```

The model can then tell the user what happened and what to do instead. Tools
the user can't use at all don't appear in `tools/list`.

## Validating, deploying and reloading

**Validate** before deploying. Do it in CI for every change to the policy:

```sh
$ kluster-mcp --validate-policy --policy examples/policy.yaml
examples/policy.yaml: OK (4 roles, 4 bindings, 0 warnings)

$ kluster-mcp --validate-policy --policy broken.yaml
kluster-mcp: policy broken.yaml: binding 0: unknown role "x"
$ echo $?
1
```

Validation checks: the version, unknown fields, empty tool lists, invalid glob
patterns, bindings to undefined roles, bindings with no subjects, and negative
`maxReplicas`. It also **warns** when a tool pattern matches no tool (usually a
typo such as `delete_pods`). That is a warning, not an error, because a policy
may list tools that `--readonly` hides. The running server logs the same
warnings at startup (`policy lint`).

**Deploy** as a ConfigMap mounted into the pod:

```sh
kubectl -n kluster-mcp create configmap kluster-mcp-policy \
  --from-file=policy.yaml=examples/policy.yaml \
  --dry-run=client -o yaml | kubectl apply -f -
```

**Hot reload.** The server re-reads the file every `--policy-reload-interval`
(default 30s) and swaps in the new policy atomically if the content changed.
Each request sees either the old or the new policy, never a mix. Kubernetes
updates mounted ConfigMaps within about a minute, so a policy change takes
effect in roughly 1–2 minutes with no restart.

If the new file is invalid, the server **keeps the previous policy** and logs
`policy reload failed; keeping previous policy` at error level. A typo can't
lock everyone out or open access. A file that is invalid **at startup** stops
the server from starting.

## Audit log

Every `tools/call` decision is logged on stderr:

```
level=INFO msg="authz decision" user=bob@example.com groups=[sre-oncall] tool=delete_pod allowed=true role=responder
level=WARN msg="authz decision" user=bob@example.com groups=[sre-oncall] tool=delete_pod allowed=false reason="role \"responder\": namespace \"kube-system\" is denied"
```

The request log line (`msg="mcp request"`) carries the same `user` plus the
JSON-RPC `id`. The Kubernetes API log line (`msg="kube api"`) carries the same
`id` and the impersonated user (`as=oidc:bob@example.com`). Together they link
the person, the tool call, and each Kubernetes request it made. Ship stderr to
your log platform and alert on `allowed=false` spikes.

With impersonation, the Kubernetes audit log independently records the real
user for every request. See [Kubernetes impersonation](kubernetes-impersonation.md#audit-trail).

## Recipes

**Read-only for everyone in the company, writes for on-call only:**

```yaml
roles:
  read:  { tools: ["list_*", "describe_pod", "get_pod_logs"] }
  write: { tools: ["*"], guardrails: { denyNamespaces: ["kube-*"] } }
bindings:
  - { role: read,  groups: ["all-staff"] }
  - { role: write, groups: ["sre-oncall"] }
```

**Team-scoped access** (each team only in its namespaces):

```yaml
roles:
  team-a: { tools: ["*"], guardrails: { allowNamespaces: ["team-a-*"], maxReplicas: 10 } }
  team-b: { tools: ["*"], guardrails: { allowNamespaces: ["team-b-*"], maxReplicas: 10 } }
bindings:
  - { role: team-a, groups: ["team-a"] }
  - { role: team-b, groups: ["team-b"] }
```

**No logs for support** (logs can contain customer data):

```yaml
roles:
  support: { tools: ["list_*", "describe_pod"] }
```

**Shared-token deployments** (no OIDC; one identity for everyone):

```yaml
roles:
  readonly: { tools: ["list_*", "describe_pod", "get_pod_logs"] }
bindings:
  - { role: readonly, users: ["static-token"] }
```

## Limitations

- **Tool-level, not resource-level.** The policy can limit namespaces and
  replica counts, but not individual objects ("only pods labelled `team=a`").
  Use Kubernetes RBAC for that.
- **No deny rules across roles.** Roles only add. To take a tool away from
  someone, remove the binding or move them to a narrower role.
- **Group names must match the token exactly.** They're case-sensitive and
  have no prefix in the policy. The impersonation prefix is added only when
  calling Kubernetes.
- **Pattern matching is glob, not regex.** Use several patterns rather than
  alternation.
- **One policy per server.** To use different policies for different
  clusters, run one server per cluster.
