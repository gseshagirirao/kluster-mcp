# Development

## Project layout

```
cmd/kluster-mcp/
  main.go               flag parsing → newApp (Kubernetes client, MCP server, middleware,
                        tools, policy watcher) → stdio or HTTP; --validate-policy
  http.go               Streamable HTTP: authenticator (none/token/OIDC), bearer auth,
                        /healthz, OAuth protected resource metadata, graceful shutdown
  http_test.go          HTTP transport and shared-token auth tests
  authz_e2e_test.go     end to end: fake IdP → OIDC → policy → impersonation → fake API server RBAC
internal/authz/         access control (see docs/architecture.md)
  identity.go           Identity, context helpers, TokenInfo → Identity
  policy.go             policy file types, parsing/validation, Authorize, guardrails, lint
  store.go              atomic policy holder with polling hot reload
  middleware.go         MCP middleware: identity → context, tools/call checks, tools/list filtering
  impersonate.go        client-go transport wrapper adding Impersonate-* headers
  oidc.go               OIDC JWT → auth.TokenInfo verifier
internal/config/        command-line flags → Config; all validation lives here
internal/kube/          client-go clientset from kubeconfig or in-cluster config
internal/obs/           request logging (MCP requests and Kubernetes API calls)
internal/tools/         MCP tool definitions and handlers
  register.go           which tools exist, plus their annotations (read vs write)
  pods.go               list_pods, describe_pod, get_pod_logs
  cluster.go            list_namespaces, list_nodes, list_events
  workloads.go          list_deployments + mutating tools
  tools.go              Register(), IsClusterScoped(), shared helpers
internal/version/       version string, set with -ldflags
examples/policy.yaml    example policy (also used by tests)
deploy/kubernetes/      example manifests
docs/                   this documentation
```

## Building and testing

```sh
make build           # -> bin/kluster-mcp (VERSION=v0.2.0 to stamp a version)
make test            # go test ./...
make fmt vet         # gofmt + go vet
make lint            # golangci-lint (if installed)
make policy-check    # validate examples/policy.yaml
go test -race ./...  # race detector
```

The tests need no cluster and no network:

| Test | Covers |
|---|---|
| `internal/authz/policy_test.go` | every row of the decision table in [Authorization policy](authorization-policy.md#worked-example), argument smuggling, validation errors, lint |
| `internal/authz/oidc_test.go` | valid tokens; wrong audience, issuer, key; expired; unverified email; claim shapes |
| `internal/authz/impersonate_test.go` | headers through a real client-go clientset, fail-closed, header stripping |
| `internal/authz/store_test.go` | hot reload, keeping the last good policy |
| `internal/config/config_test.go` | flag combinations and validation |
| `cmd/kluster-mcp/authz_e2e_test.go` | the full chain over HTTP with a fake IdP and a fake API server that enforces its own RBAC |

## How to add a new tool

1. **Define an input struct** next to related handlers. JSON tags set argument
   names. Fields without `omitempty` are required. The `jsonschema` tag becomes
   the argument description the model sees:

   ```go
   type ListServicesInput struct {
       Namespace     string `json:"namespace,omitempty" jsonschema:"namespace; defaults to the context namespace"`
       AllNamespaces bool   `json:"allNamespaces,omitempty" jsonschema:"list across all namespaces"`
   }
   ```

2. **Write the handler** as a method on `*toolset`. Always pass `ctx` through
   to client-go: impersonation depends on it.

   ```go
   func (t *toolset) listServices(ctx context.Context, _ *mcp.CallToolRequest, in ListServicesInput) (*mcp.CallToolResult, any, error) {
       ns := t.namespace(in.Namespace)
       if in.AllNamespaces {
           ns = metav1.NamespaceAll
       }
       list, err := t.client.CoreV1().Services(ns).List(ctx, metav1.ListOptions{})
       if err != nil {
           return nil, nil, fmt.Errorf("list services: %w", err) // returned to the client as an isError result
       }
       tbl := newTable("NAMESPACE", "NAME", "TYPE", "CLUSTER-IP", "AGE")
       for _, s := range list.Items {
           tbl.row(s.Namespace, s.Name, string(s.Spec.Type), s.Spec.ClusterIP, t.age(s.CreationTimestamp))
       }
       return textResult(tbl.String()), nil, nil
   }
   ```

3. **Register it** in `register.go`, in `registerReadTools` with
   `readOnlyAnnotations`, or in `registerWriteTools` with a `DestructiveHint`,
   so `--readonly` keeps working:

   ```go
   addTool(r, &mcp.Tool{
       Name:        "list_services",
       Description: "List services with type and cluster IP.",
       Annotations: readOnlyAnnotations,
   }, t.listServices)
   ```

4. **Access control.**
   - Use the argument names `namespace`, `allNamespaces` and `replicas` for
     those meanings. The policy's guardrails read exactly these names.
   - If the tool is cluster-scoped (takes no namespace), add it to
     `clusterScoped` in `tools.go`. Otherwise namespace guardrails are checked
     against the default namespace.
   - Add a case to `policy_test.go` if it needs new guardrail behaviour.
   - Existing policies pick the tool up through patterns like `list_*` or `*`.
     Check that this is what you want.

5. **Documentation.** Update the tools tables in the [README](../README.md) and
   [Authorization policy](authorization-policy.md#tool-names), and the RBAC
   table in [Kubernetes impersonation](kubernetes-impersonation.md#2-your-users-ordinary-rbac).

## Conventions

- **Never write to stdout.** In stdio mode it carries the protocol. Logs go to
  stderr through `slog`.
- **Wrap errors** with context (`fmt.Errorf("...: %w", err)`). Don't panic in
  handlers: a panic kills the process and, in HTTP mode, drops every client.
- **Bound output.** Use `clampLimit` for lists and byte/line caps for logs.
- **Use `t.now()`** instead of `time.Now()`, and `t.namespace()` for defaulting.
- **Fail closed** in anything security-related. When in doubt, deny and say why.
