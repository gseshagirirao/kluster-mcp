# Configuration reference

All configuration is through command-line flags and one environment variable.
Flags accept `-flag` or `--flag`, and `--flag=value` or `--flag value`. Run
`kluster-mcp --help` for the built-in list.

## General

| Flag | Default | Description |
|---|---|---|
| `--readonly` | `false` | Only register read-only tools. Mutating tools aren't registered at all, so they can't be listed or called. |
| `--kubeconfig` | `$KUBECONFIG`, then `~/.kube/config`, then in-cluster | Path to a kubeconfig file. |
| `--context` | kubeconfig `current-context` | Kubeconfig context to use. Its namespace becomes the default for tool calls. |
| `--transport` | `stdio` | `stdio` (launched by the client) or `http` (Streamable HTTP server). |
| `--log-level` | `info` | `debug`, `info`, `warn` or `error`. Logs always go to stderr. |
| `--version` | | Print the version and exit. |

## HTTP transport

Only valid with `--transport http`.

| Flag | Default | Description |
|---|---|---|
| `--addr` | `127.0.0.1:8080` | Listen address. `:8080` or `0.0.0.0:8080` for all interfaces (needs authentication). |
| `--path` | `/mcp` | URL path of the MCP endpoint. Must not be `/healthz`. |
| `--stateless` | `false` | No MCP sessions; each request stands alone. Use with more than one replica behind a load balancer. |
| `--session-timeout` | `30m` | Close sessions idle this long (`0` = never). Ignored with `--stateless`. |
| `--insecure-allow-unauthenticated` | `false` | Allow a non-loopback `--addr` without authentication. Only behind a proxy that authenticates clients. |

## Authentication

See [Authentication](authentication.md). Choose **one** of the shared token or OIDC.

| Flag / variable | Default | Description |
|---|---|---|
| `KLUSTER_MCP_AUTH_TOKEN` (env) | | Shared bearer token. Read from the environment so it doesn't show in `ps`. All callers get the identity `static-token`. |
| `--oidc-issuer-url` | | OpenID Connect issuer. Enables OIDC. Must be `https://` (or `http://` to localhost for development). |
| `--oidc-audience` | | Required with OIDC. The token's `aud` claim must contain it: your OAuth client ID or API identifier. |
| `--oidc-username-claim` | `email` | Claim used as the user name. With `email`, tokens with `email_verified: false` are rejected. |
| `--oidc-groups-claim` | `groups` | Claim holding the user's groups (array or single string). Missing means no groups. |
| `--public-url` | | Requires OIDC. External URL of the MCP endpoint, e.g. `https://k8s-mcp.example.com/mcp`. Enables OAuth protected resource metadata so MCP clients can discover your identity provider. |
| `--oauth-scopes` | | Requires `--public-url`. Scopes MCP clients should request at login, comma- or space-separated; repeatable. Advertised as `scopes_supported`, not enforced. Needed for Entra ID, e.g. `api://<client-id>/mcp.access,offline_access`. |

## Authorization policy

See [Authorization policy](authorization-policy.md).

| Flag | Default | Description |
|---|---|---|
| `--policy` | | Policy file (YAML). Requires `--transport http` with authentication, because the policy needs to know who is calling. |
| `--policy-reload-interval` | `30s` | How often to check the file for changes. `0` disables hot reload. |
| `--validate-policy` | `false` | Validate the `--policy` file, print warnings and a summary, and exit (status 1 if invalid). Doesn't need a cluster. |

## Kubernetes impersonation

See [Kubernetes impersonation](kubernetes-impersonation.md).

| Flag | Default | Description |
|---|---|---|
| `--impersonate` | `false` | Make every Kubernetes API call as the authenticated user. Requires OIDC. |
| `--impersonate-user-prefix` | `oidc:` | Prepended to user names. Match your API server's `--oidc-username-prefix`. |
| `--impersonate-group-prefix` | `oidc:` | Prepended to group names. Match your API server's `--oidc-groups-prefix`. |

## Combination rules

The server refuses to start, with an explanation, when:

| Combination | Why |
|---|---|
| non-loopback `--addr` without a token, OIDC or `--insecure-allow-unauthenticated` | An open port with cluster credentials and no authentication. |
| `KLUSTER_MCP_AUTH_TOKEN` and `--oidc-issuer-url` together | Ambiguous: choose one authentication method. |
| `--oidc-issuer-url` without `--oidc-audience` | Without an audience check, a token issued for any other app would be accepted. |
| `--oidc-*` or `--public-url` with stdio | They only apply to HTTP. |
| `--policy` with stdio, or HTTP without authentication | The policy can't tell callers apart. |
| `--impersonate` without OIDC | Every caller needs a real identity to impersonate. |
| `--validate-policy` without `--policy` | Nothing to validate. |

## Examples

```sh
# Local, read-only, stdio (what an MCP client launches)
kluster-mcp --readonly

# Shared server with a token, read-only
KLUSTER_MCP_AUTH_TOKEN=$(openssl rand -hex 32) \
  kluster-mcp --transport http --addr :8080 --readonly

# Enterprise: OIDC + policy + impersonation
kluster-mcp --transport http --addr :8080 --stateless \
  --oidc-issuer-url https://login.example.com --oidc-audience kluster-mcp \
  --public-url https://k8s-mcp.example.com/mcp \
  --policy /etc/kluster-mcp/policy.yaml --impersonate

# Check a policy file in CI
kluster-mcp --validate-policy --policy examples/policy.yaml
```
