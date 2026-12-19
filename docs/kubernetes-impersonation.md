# Kubernetes impersonation

With `--impersonate`, every Kubernetes API request the server makes for a tool
call is made **as the user who called the tool**. Kubernetes RBAC then decides
what that user may do, exactly as it would for their own `kubectl`, and the
Kubernetes audit log records the real person.

Without it, every request uses the server's own credentials (its
ServiceAccount or kubeconfig user), so Kubernetes can't tell users apart.

## How it works

Kubernetes supports [user impersonation](https://kubernetes.io/docs/reference/access-authn-authz/authentication/#user-impersonation):
a client that holds the `impersonate` permission can send

```
Impersonate-User:  oidc:bob@example.com
Impersonate-Group: oidc:sre-oncall
```

and the API server then authorizes the request as that user and those groups,
not as the client.

```
MCP request (JWT: bob@example.com, groups [sre-oncall])
  └─ authz.Middleware stores Identity{bob@example.com, [sre-oncall]} in the request context
      └─ tool handler: clientset.CoreV1().Pods("payments").Delete(ctx, …)
          └─ ImpersonatingTransport reads the identity from ctx and adds:
                Impersonate-User:  oidc:bob@example.com
                Impersonate-Group: oidc:sre-oncall
              └─ API server: authenticates the ServiceAccount,
                             checks it may impersonate,
                             authorizes "oidc:bob@example.com" in groups
                             [oidc:sre-oncall, system:authenticated] → delete pods in payments?
```

Implementation details (`internal/authz/impersonate.go`):

- **Fail closed.** A Kubernetes request with no identity in its context is
  refused with `ErrNoIdentity`. It is never sent with the ServiceAccount's own
  permissions.
- **Header hygiene.** Any `Impersonate-*` headers already on the request are
  removed before the user's are set, so nothing can add groups or extras.
- **No per-user clients.** One shared clientset and connection pool serve all
  users; only the headers differ per request.
- **The tools don't know.** Tool handlers already pass the request context to
  client-go, so impersonation needed no tool changes.

## Prefixes

The server adds `--impersonate-user-prefix` and `--impersonate-group-prefix`
(both default `oidc:`) to the names it sends. Prefixes do two jobs:

1. **Match kubectl.** If your API server authenticates the same users through
   OIDC, it adds its own prefixes, `--oidc-username-prefix` and
   `--oidc-groups-prefix` (or `claimMappings.username.prefix` /
   `claimMappings.groups.prefix` in a structured `AuthenticationConfiguration`).
   Use the **same** prefixes here and one set of RoleBindings covers both kubectl
   and MCP access.
2. **Prevent escalation.** An IdP group that happens to be called
   `system:masters` becomes `oidc:system:masters`, which means nothing to
   Kubernetes, and the ServiceAccount isn't allowed to impersonate it anyway.

If your users don't use kubectl through OIDC, keep the defaults and write your
RoleBindings for `oidc:<user>` and `oidc:<group>`.

> On managed clusters, check how your users appear to RBAC today. EKS, GKE and
> AKS map cloud IAM identities to user names in their own formats. If you
> want MCP permissions to mirror existing bindings, set the prefixes and
> `--oidc-username-claim` so the impersonated names match exactly. Check with
> `kubectl auth can-i --as=… --as-group=…` (below).

## Setting up RBAC

### 1. The server's ServiceAccount: impersonate only

[`deploy/kubernetes/rbac-server.yaml`](../deploy/kubernetes/rbac-server.yaml):

```yaml
apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRole
metadata:
  name: kluster-mcp-impersonator
rules:
  - apiGroups: [""]
    resources: ["users"]
    verbs: ["impersonate"]
  - apiGroups: [""]
    resources: ["groups"]
    verbs: ["impersonate"]
    resourceNames: ["oidc:engineering", "oidc:support", "oidc:sre-oncall", "oidc:payments-oncall"]
```

The ServiceAccount has **no** access to pods, deployments or anything else.
On its own it can do nothing except become someone else.

- **Groups are pinned** with `resourceNames`. List exactly the groups your
  RBAC bindings use. Never list `system:*` groups. A user in a group that isn't
  listed gets an error for every call. Add the group here when you start using
  it in RBAC.
- **Users can't be pinned by pattern.** RBAC has no wildcards for
  `resourceNames`. The server always sends `oidc:<name>`, but the ServiceAccount
  token itself could impersonate any user name. To restrict that too, list
  exact user names in `resourceNames` (for example generated from your IdP).
  Otherwise, protect the token as described in
  [Security model](security.md#protecting-the-impersonation-credential).
- `system:authenticated` is added by the API server automatically and needs no
  permission.

### 2. Your users: ordinary RBAC

[`deploy/kubernetes/rbac-users-example.yaml`](../deploy/kubernetes/rbac-users-example.yaml)
binds the built-in `view` and `edit` ClusterRoles to OIDC groups:

```yaml
kind: ClusterRoleBinding           # engineers: read everywhere
metadata: { name: oidc-engineering-view }
roleRef: { kind: ClusterRole, name: view, apiGroup: rbac.authorization.k8s.io }
subjects: [{ kind: Group, name: "oidc:engineering", apiGroup: rbac.authorization.k8s.io }]
---
kind: RoleBinding                  # on-call: edit in payments only
metadata: { name: oidc-sre-oncall-edit, namespace: payments }
roleRef: { kind: ClusterRole, name: edit, apiGroup: rbac.authorization.k8s.io }
subjects: [{ kind: Group, name: "oidc:sre-oncall", apiGroup: rbac.authorization.k8s.io }]
```

What each tool needs:

| Tool | Kubernetes permission |
|---|---|
| `list_namespaces` | `list namespaces` (cluster-scoped; not in `view`) |
| `list_nodes` | `list nodes` (cluster-scoped; not in `view`) |
| `list_pods`, `describe_pod` | `get`/`list pods`, `list events` |
| `get_pod_logs` | `get pods/log` |
| `list_events` | `list events` |
| `list_deployments` | `list deployments` (apps) |
| `delete_pod` | `delete pods` |
| `scale_deployment` | `get`/`update deployments/scale` |
| `restart_deployment` | `patch deployments` |

`allNamespaces: true` on a list tool needs the permission **cluster-wide**
(a ClusterRoleBinding), not just in some namespaces.

## Testing RBAC without the server

`kubectl` can impersonate too, which lets you check the exact identities the
server will use before deploying. You need impersonation rights yourself;
cluster admins have them.

```sh
# what alice (engineering) can do
kubectl auth can-i list pods -n payments  --as=oidc:alice@example.com --as-group=oidc:engineering   # yes
kubectl auth can-i delete pods -n payments --as=oidc:alice@example.com --as-group=oidc:engineering  # no

# bob (sre-oncall)
kubectl auth can-i delete pods -n payments    --as=oidc:bob@example.com --as-group=oidc:sre-oncall  # yes
kubectl auth can-i delete pods -n kube-system --as=oidc:bob@example.com --as-group=oidc:sre-oncall  # no

# everything bob may do in payments
kubectl auth can-i --list -n payments --as=oidc:bob@example.com --as-group=oidc:sre-oncall

# can the server's ServiceAccount impersonate that group?
kubectl auth can-i impersonate groups/oidc:sre-oncall \
  --as=system:serviceaccount:kluster-mcp:kluster-mcp       # yes
kubectl auth can-i impersonate groups/system:masters \
  --as=system:serviceaccount:kluster-mcp:kluster-mcp       # no
```

## Audit trail

Kubernetes audit events for impersonated requests record both identities:

```json
{
  "verb": "delete",
  "objectRef": { "resource": "pods", "namespace": "payments", "name": "web-1" },
  "user": { "username": "system:serviceaccount:kluster-mcp:kluster-mcp" },
  "impersonatedUser": {
    "username": "oidc:bob@example.com",
    "groups": ["oidc:sre-oncall", "system:authenticated"]
  },
  "userAgent": "kluster-mcp/v0.2.0",
  "responseStatus": { "code": 200 }
}
```

The server's own logs give the same request from the MCP side:

```
level=INFO msg="mcp request" method=tools/call id=7 user=bob@example.com tool=delete_pod args="{\"name\":\"web-1\",\"namespace\":\"payments\"}" duration=41ms
level=INFO msg="authz decision" user=bob@example.com groups=[sre-oncall] tool=delete_pod allowed=true role=responder
level=INFO msg="kube api" verb=DELETE path=/api/v1/namespaces/payments/pods/web-1 as=oidc:bob@example.com id=7 tool=delete_pod status=200 duration=38ms
```

## Errors you may see

| Message in the tool result | Meaning |
|---|---|
| `pods is forbidden: User "oidc:bob@example.com" cannot delete resource "pods" … in namespace "kube-system"` | Kubernetes RBAC denied the **user**. Working as intended, or add a RoleBinding. |
| `users "oidc:bob@example.com" is forbidden: User "system:serviceaccount:kluster-mcp:kluster-mcp" cannot impersonate resource "users"` | The **ServiceAccount** lacks impersonation rights. Apply `rbac-server.yaml`. |
| `groups "oidc:new-team" is forbidden: … cannot impersonate resource "groups"` | The user is in a group not listed in the impersonator ClusterRole's `resourceNames`. Add it. |
| `refusing Kubernetes API call: no authenticated user to impersonate` | A request reached Kubernetes code without an identity. This indicates a bug or misconfiguration; nothing was sent. |
