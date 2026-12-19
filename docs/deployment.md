# Deployment

Running the server inside the cluster gives it its own ServiceAccount, so
nobody's personal kubeconfig is involved. It picks up in-cluster credentials
automatically.

This guide deploys the **enterprise setup**: OIDC authentication, an MCP
policy and Kubernetes impersonation. A [simpler shared-token setup](#simple-shared-token-setup)
is at the end.

## Prerequisites

- A container image of the server. Build it from this repository with your
  usual pipeline, e.g. a multi-stage Dockerfile that runs `make build` and copies
  `bin/kluster-mcp` into a distroless, non-root image.
- An OIDC application in your identity provider. See
  [Authentication](authentication.md#setting-up-your-identity-provider).
- An Ingress (or Gateway) with TLS to expose the server. The server itself
  speaks plain HTTP.

## Files

| File | Contents |
|---|---|
| [`deploy/kubernetes/rbac-server.yaml`](../deploy/kubernetes/rbac-server.yaml) | Namespace, ServiceAccount, impersonate-only ClusterRole and binding |
| [`deploy/kubernetes/rbac-users-example.yaml`](../deploy/kubernetes/rbac-users-example.yaml) | Example RBAC for users and groups (edit before use) |
| [`deploy/kubernetes/deployment.yaml`](../deploy/kubernetes/deployment.yaml) | Deployment, Service, PodDisruptionBudget, NetworkPolicy |
| [`examples/policy.yaml`](../examples/policy.yaml) | Example MCP policy (edit before use) |

## Steps

### 1. Decide groups and names

Write down the IdP groups you will use and what each should be able to do.
The same group names appear in three places:

| Place | Format | Example |
|---|---|---|
| `examples/policy.yaml` bindings | as in the token | `sre-oncall` |
| `rbac-server.yaml` impersonator `resourceNames` | prefixed | `oidc:sre-oncall` |
| `rbac-users-example.yaml` subjects | prefixed | `oidc:sre-oncall` |

### 2. Edit and validate the policy

```sh
$EDITOR examples/policy.yaml
make build
./bin/kluster-mcp --validate-policy --policy examples/policy.yaml
```

### 3. Apply RBAC

```sh
$EDITOR deploy/kubernetes/rbac-server.yaml          # group list in resourceNames
$EDITOR deploy/kubernetes/rbac-users-example.yaml   # your namespaces and groups
kubectl apply -f deploy/kubernetes/rbac-server.yaml
kubectl apply -f deploy/kubernetes/rbac-users-example.yaml
```

Check it with `kubectl auth can-i … --as=oidc:<user> --as-group=oidc:<group>`.
See [Testing RBAC without the server](kubernetes-impersonation.md#testing-rbac-without-the-server).

### 4. Create the policy ConfigMap

```sh
kubectl -n kluster-mcp create configmap kluster-mcp-policy \
  --from-file=policy.yaml=examples/policy.yaml \
  --dry-run=client -o yaml | kubectl apply -f -
```

Use the same command to update it later. The server picks up changes within
about a minute, with no restart.

### 5. Deploy the server

Edit `deploy/kubernetes/deployment.yaml`: the image, `--oidc-issuer-url`,
`--oidc-audience`, `--public-url`, and the ingress namespace in the
NetworkPolicy. Then:

```sh
kubectl apply -f deploy/kubernetes/deployment.yaml
kubectl -n kluster-mcp rollout status deploy/kluster-mcp
kubectl -n kluster-mcp logs deploy/kluster-mcp | head
```

Expected startup logs:

```
level=INFO msg="policy loaded" file=/etc/kluster-mcp/policy.yaml roles=4 bindings=4 reloadInterval=30s
level=INFO msg="starting MCP server" version=v0.2.0 transport=http readonly=false defaultNamespace=default policy=/etc/kluster-mcp/policy.yaml impersonate=true
level=INFO msg="serving MCP over Streamable HTTP" url=http://[::]:8080/mcp auth=oidc stateless=true
```

### 6. Expose it with TLS

Create an Ingress (or Gateway HTTPRoute) for `k8s-mcp.example.com` that
routes `/mcp` **and** `/.well-known/oauth-protected-resource` (and its
sub-paths) to the `kluster-mcp` Service on port 80. Streamable HTTP uses
long-lived server-sent event (SSE) streams, so:

- raise the proxy read timeout (e.g. `nginx.ingress.kubernetes.io/proxy-read-timeout: "3600"`);
- turn off response buffering (`nginx.ingress.kubernetes.io/proxy-buffering: "off"`).

### 7. Connect

```sh
claude mcp add --transport http k8s https://k8s-mcp.example.com/mcp
```

See [Connecting MCP clients](clients.md) and
[Getting a token to the client](authentication.md#getting-a-token-to-the-client).

## Operations

- **Scaling.** `--stateless` makes replicas interchangeable, so you can scale
  the Deployment freely. Without it, use session affinity at the load balancer.
- **Policy changes.** Validate in CI, update the ConfigMap, then watch for
  `policy reloaded` (or `policy reload failed`) in the logs.
- **Adding a group.** Add it to the policy, to `rbac-server.yaml`
  `resourceNames`, and to the user RBAC. Until all three are done, its members
  get either "no role is bound" or an impersonation error.
- **Key rotation at the IdP.** Handled automatically: unknown signing keys
  trigger a JWKS refresh.
- **Upgrades.** A rolling update is safe. Clients of a stateless server simply
  continue; with sessions, clients reconnect after a 404 "session not found".

## Simple shared-token setup

For a small team without OIDC: no impersonation, read-only, one shared token.

```yaml
apiVersion: v1
kind: ServiceAccount
metadata: { name: kluster-mcp, namespace: kluster-mcp }
---
apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRole
metadata: { name: kluster-mcp-readonly }
rules:
  - apiGroups: [""]
    resources: [namespaces, nodes, pods, pods/log, events]
    verbs: [get, list]
  - apiGroups: ["apps"]
    resources: [deployments]
    verbs: [get, list]
---
apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRoleBinding
metadata: { name: kluster-mcp-readonly }
roleRef: { apiGroup: rbac.authorization.k8s.io, kind: ClusterRole, name: kluster-mcp-readonly }
subjects: [{ kind: ServiceAccount, name: kluster-mcp, namespace: kluster-mcp }]
---
apiVersion: apps/v1
kind: Deployment
metadata: { name: kluster-mcp, namespace: kluster-mcp }
spec:
  replicas: 1
  selector: { matchLabels: { app: kluster-mcp } }
  template:
    metadata: { labels: { app: kluster-mcp } }
    spec:
      serviceAccountName: kluster-mcp
      containers:
        - name: server
          image: registry.example.com/kluster-mcp:v0.2.0
          args: ["--transport", "http", "--addr", ":8080", "--readonly"]
          env:
            - name: KLUSTER_MCP_AUTH_TOKEN
              valueFrom: { secretKeyRef: { name: kluster-mcp-token, key: token } }
          ports: [{ containerPort: 8080 }]
          readinessProbe: { httpGet: { path: /healthz, port: 8080 } }
          livenessProbe:  { httpGet: { path: /healthz, port: 8080 } }
          securityContext: { runAsNonRoot: true, readOnlyRootFilesystem: true, allowPrivilegeEscalation: false }
---
apiVersion: v1
kind: Service
metadata: { name: kluster-mcp, namespace: kluster-mcp }
spec:
  selector: { app: kluster-mcp }
  ports: [{ port: 80, targetPort: 8080 }]
```

```sh
kubectl create namespace kluster-mcp
kubectl -n kluster-mcp create secret generic kluster-mcp-token --from-literal=token="$(openssl rand -hex 32)"
kubectl apply -f kluster-mcp.yaml

export KLUSTER_MCP_AUTH_TOKEN=$(kubectl -n kluster-mcp get secret kluster-mcp-token -o jsonpath='{.data.token}' | base64 -d)
kubectl -n kluster-mcp port-forward svc/kluster-mcp 8080:80 &
claude mcp add --transport http k8s-incluster http://127.0.0.1:8080/mcp \
  --header "Authorization: Bearer $KLUSTER_MCP_AUTH_TOKEN"
```

Without `--readonly`, the ServiceAccount also needs `delete` on `pods`,
`get`/`update` on `deployments/scale`, and `patch` on `deployments`.
