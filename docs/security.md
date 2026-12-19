# Security model

## What the server protects

The server holds Kubernetes credentials and lets an AI model, driven by a
user, use them. The risks are:

| Threat | Example | Mitigation |
|---|---|---|
| Unauthenticated access | Someone on the network calls `delete_pod` | Loopback by default; refuses a non-loopback address without auth; OIDC or shared token; constant-time token check |
| A user doing more than they should | An engineer scales production | MCP policy (tools and guardrails) **and** Kubernetes RBAC as that user |
| The model being steered | Prompt injection in a log line asks the model to delete pods | Destructive-tool annotations so clients ask for confirmation; `--readonly`; policy hides and denies tools; guardrails such as `denyNamespaces` and `maxReplicas` |
| Argument smuggling | `{"Namespace":"kube-system"}` to slip past a guardrail | Duplicate, case-variant, mistyped or malformed arguments are denied |
| Identity spoofing | A token from another app, or forged | Signature, issuer, audience and expiry checked; `email_verified=false` rejected |
| Group escalation | An IdP group named `system:masters` | Group prefix (`oidc:`) and pinned impersonatable groups |
| Losing track of who did what | Everything shows as one ServiceAccount | Impersonation puts the real user in the Kubernetes audit log; server logs record user, tool, decision and each API call |
| Bad policy edit | A typo opens or closes access | Strict parsing; `--validate-policy` in CI; invalid reloads keep the last good policy |
| Browser attacks on a local server | A web page posts to `127.0.0.1:8080` | DNS-rebinding protection (SDK) and Go's cross-origin protection |
| Session hijacking | Reusing someone's session id | Sessions are bound to the authenticated user |

## Protecting the impersonation credential

With `--impersonate`, the server's ServiceAccount has almost no permissions of
its own, but it **can impersonate users**. Anyone holding its token could make
requests as any user name, plus the groups listed in the ClusterRole. Treat
that token as highly privileged:

- Run the server in its **own namespace** with nothing else in it, and restrict
  who can `exec`, create pods or read secrets there. Anyone who can run a pod
  with that ServiceAccount has its token.
- Keep the default **projected, short-lived ServiceAccount tokens**. Don't
  create long-lived token Secrets for it.
- **Pin groups** in `resourceNames` and never include `system:*` groups.
- **Pin users** in `resourceNames` too, if you can generate the list.
- Restrict network access to the pod with the NetworkPolicy in
  `deploy/kubernetes/deployment.yaml`.
- Alert on Kubernetes audit events where the ServiceAccount impersonates a
  user **not** starting with your prefix (`oidc:`). The server never does
  that, so such an event means the token is being misused.

## Hardening checklist

Before exposing the server to users:

- [ ] TLS in front (Ingress or mesh). The server speaks plain HTTP.
- [ ] OIDC authentication with a specific `--oidc-audience`.
- [ ] `--policy` with default-deny roles. Validated in CI with `--validate-policy`.
- [ ] `--impersonate`, with an impersonate-only ServiceAccount and pinned groups.
- [ ] User RBAC reviewed with `kubectl auth can-i --as … --as-group …`.
- [ ] `--readonly` anywhere writes aren't needed (separate read-only and
      read-write deployments are a good pattern).
- [ ] Guardrails: `denyNamespaces: ["kube-*"]` on any role that can write;
      `maxReplicas` on any role that can scale.
- [ ] Pod security: non-root, read-only root filesystem, all capabilities
      dropped, seccomp `RuntimeDefault` (all in the example Deployment).
- [ ] Server logs (stderr) shipped to your log platform; alerts on
      `authz decision allowed=false` spikes and on `policy reload failed`.
- [ ] Kubernetes audit logging enabled at `Metadata` level or above for the
      resources the tools touch.

## Data exposure

- `get_pod_logs` returns container logs to the client and so to the AI
  model's provider. Logs can contain personal data or secrets. Leave
  `get_pod_logs` out of roles that shouldn't see them, or don't use the
  server on clusters where logs are sensitive.
- The request log records tool arguments (truncated to 1 KiB). Tool arguments
  are names and selectors, not secrets, but the log is still access-controlled
  data.
- Tokens are never logged.

## Reporting a vulnerability

Report security issues privately to the maintainers, not in a public issue.
