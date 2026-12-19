# Troubleshooting

Run the server with `--log-level debug` to see every MCP request, every
Kubernetes API call and, for OIDC, why a token was rejected.

## Startup

| Message | Fix |
|---|---|
| `load kubernetes config: invalid configuration: no configuration has been provided` | No kubeconfig found. Pass `--kubeconfig`, or set `KUBECONFIG` in the client's `env`. |
| `executable aws / gke-gcloud-auth-plugin not found` | GUI clients have a minimal `PATH`. Add the plugin's directory to `PATH` in the client's `env`. |
| `refusing to listen on non-loopback address … without authentication` | Set `KLUSTER_MCP_AUTH_TOKEN` or `--oidc-issuer-url`, or bind to `127.0.0.1`. |
| `oidc discovery for https://…: …` | The issuer URL is wrong or unreachable from the server, or its discovery document's `issuer` doesn't exactly match the URL (watch for a trailing slash). Try `curl <issuer>/.well-known/openid-configuration` from the pod. |
| `--oidc-audience is required with --oidc-issuer-url` | Set it to your OAuth client ID or API identifier. |
| `choose one authentication method` | Unset `KLUSTER_MCP_AUTH_TOKEN` when using OIDC. |
| `--policy needs to know who is calling` | Policies require `--transport http` with OIDC or a token. |
| `--impersonate requires --transport http and --oidc-issuer-url` | Impersonation needs a per-user identity, which only OIDC provides. |
| `policy …: parse: error unmarshaling JSON: … unknown field "…"` | Typo in the policy file. Fields are case-sensitive. See the [file format](authorization-policy.md#file-format). |
| `policy …: binding N: unknown role "…"` | The binding names a role that isn't defined under `roles`. |
| `address already in use` | Pick another port with `--addr 127.0.0.1:8081`. |

## Authentication (HTTP 401)

| Symptom | Fix |
|---|---|
| 401 with a shared token | Missing or wrong `Authorization: Bearer <token>`. Check that `${KLUSTER_MCP_AUTH_TOKEN}` is set in the client's environment. |
| 401 with OIDC; debug log `verification failed … expected audience` | The token's `aud` doesn't contain `--oidc-audience`. Decode the token (`cut -d. -f2 <<<"$JWT" \| base64 -d`) and compare. |
| … `id token issued by a different provider` | The token's `iss` differs from `--oidc-issuer-url`. |
| … `token is expired` | Get a fresh token. ID tokens usually last about an hour. |
| … `missing username claim` | The token lacks `--oidc-username-claim`. Add a claim mapper in the IdP, or pick another claim. |
| … `email not verified` | The IdP marked the email unverified. Verify it, or use a different username claim. |
| … `bad groups claim` | The groups claim isn't a string or a list of strings. |
| Client never prompts for login | Set `--public-url` and check that `/.well-known/oauth-protected-resource/<path>` is routed to the server by your Ingress. |

## Authorization (tool errors)

| Tool result | Fix |
|---|---|
| `permission denied by MCP server policy: … no role is bound to this user or their groups` | Add a binding for the user or one of their groups. Check the exact user and groups in the `authz decision` log line; group names are case-sensitive. |
| `… no role grants tool "…"` | The user's roles don't list the tool. Add it, or bind a role that has it. |
| `… namespace "…" is denied` / `is not in the allowed namespaces` | A guardrail on the role. Working as intended, or adjust the role. |
| `… allNamespaces=true is not permitted` | The role has namespace guardrails. Ask for a specific namespace. |
| `… replicas N exceeds the limit of M` | `maxReplicas` guardrail. |
| `… ambiguous key` / `duplicate key` | The client sent malformed arguments. This is a client bug or a bypass attempt. |
| A tool is missing from the list | The policy hides tools the user can't use, and `--readonly` removes mutating tools. |
| Policy change has no effect | ConfigMap updates take up to about a minute to reach the pod, plus `--policy-reload-interval`. Look for `policy reloaded` or `policy reload failed` in the logs. |

## Kubernetes (tool errors)

| Tool result | Fix |
|---|---|
| `… is forbidden: User "oidc:alice@…" cannot …` | Kubernetes RBAC denied the **user**. Add a RoleBinding, or this is intended. Check with `kubectl auth can-i … --as=oidc:alice@… --as-group=oidc:…`. |
| `… is forbidden: User "system:serviceaccount:…" cannot impersonate resource "users"` | The ServiceAccount lacks impersonation rights. Apply `deploy/kubernetes/rbac-server.yaml`. |
| `groups "oidc:…" is forbidden: … cannot impersonate resource "groups"` | The user belongs to a group missing from the impersonator ClusterRole's `resourceNames`. Add it. |
| `… is forbidden: User "system:serviceaccount:…" cannot list …` without `--impersonate` | The ServiceAccount's own RBAC is too narrow. See [Deployment](deployment.md#simple-shared-token-setup). |
| `refusing Kubernetes API call: no authenticated user to impersonate` | A Kubernetes call happened without a caller identity. Report it as a bug, with the logs. |

## Transport

| Symptom | Fix |
|---|---|
| Server shows as failed in the client | Run the binary by hand with `--log-level debug`; stderr shows the cause. |
| HTTP `403 Forbidden` from a local server | DNS-rebinding protection: you reached `127.0.0.1` with a non-localhost `Host` header. Use `localhost` / `127.0.0.1` in the URL. |
| HTTP `404 session not found` | The server restarted, the session idled out (`--session-timeout`), or a load balancer sent the request to another replica. Reconnect. With several replicas, use `--stateless`. |
| HTTP `406 Not Acceptable` from curl | Send `Accept: application/json, text/event-stream`. |
| Streams drop after 60s behind an Ingress | Raise the proxy read timeout and turn off buffering. See [Deployment](deployment.md#6-expose-it-with-tls). |
