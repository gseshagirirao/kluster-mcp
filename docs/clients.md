# Connecting MCP clients

- [Claude Code](#claude-code)
- [Claude Desktop](#claude-desktop)
- [MCP Inspector](#mcp-inspector-interactive-testing)
- [Raw JSON-RPC smoke test](#raw-json-rpc-smoke-test)

## Claude Code

Pick the scenario that matches how the server is run. Each one shows the
`claude mcp add` command and the `.mcp.json` entry it produces; use either.

| # | Scenario | Server started with | Each user needs |
|---|---|---|---|
| 1 | [Local binary (stdio)](#1-local-binary-stdio) | Claude Code starts it | the binary and a kubeconfig |
| 2 | [Local HTTP server](#2-local-http-server-no-auth) | `--transport http` on `127.0.0.1` | nothing |
| 3 | [Shared token](#3-shared-token) | `$KLUSTER_MCP_AUTH_TOKEN` | the token, in an environment variable |
| 4 | [OIDC, browser login, IdP with dynamic client registration](#4-oidc-browser-login-dynamic-client-registration) | `--oidc-*` + `--public-url` | a browser |
| 5 | [OIDC, browser login, pre-registered client (Entra ID, Okta, …)](#5-oidc-browser-login-pre-registered-client-entra-id) | `--oidc-*` + `--public-url` + `--oauth-scopes` | a browser |
| 6 | [OIDC, token from a command](#6-oidc-token-from-a-command) | `--oidc-*` | a command that prints a JWT |

### Where the configuration goes

`claude mcp add` takes `-s` / `--scope`:

| Scope | Stored in | Use it for |
|---|---|---|
| `local` (default) | `~/.claude.json`, for this project only | your own setup |
| `project` | `.mcp.json` at the repository root | sharing with the team through git |
| `user` | `~/.claude.json`, for all projects | your own setup, everywhere |

Never commit a token to `.mcp.json`. Claude Code expands `${VAR}` and
`${VAR:-default}` in it, so each person keeps secrets in their own
environment. Claude Code asks each user to approve project servers the first
time. `claude mcp list` shows whether each server is connected, and `/mcp`
inside a session shows status and runs logins.

### 1. Local binary (stdio)

Claude Code starts the server itself. It acts with your kubeconfig
credentials. Use an **absolute path**.

```sh
claude mcp add k8s -- /absolute/path/to/bin/kluster-mcp --readonly

# pin a cluster context
claude mcp add k8s-prod -- /absolute/path/to/bin/kluster-mcp --readonly --context prod
```

```json
{
  "mcpServers": {
    "k8s-prod": {
      "type": "stdio",
      "command": "/absolute/path/to/bin/kluster-mcp",
      "args": ["--readonly", "--context", "prod"],
      "env": { "KUBECONFIG": "${HOME}/.kube/config" }
    }
  }
}
```

`env` is optional; it's needed when the kubeconfig isn't at the default path.

### 2. Local HTTP server (no auth)

For trying out the HTTP transport on your own machine. Without a token, the
server only listens on loopback.

```sh
./bin/kluster-mcp --transport http --readonly          # in one terminal
claude mcp add --transport http k8s http://127.0.0.1:8080/mcp
```

```json
{
  "mcpServers": {
    "k8s": {
      "type": "http",
      "url": "http://127.0.0.1:8080/mcp"
    }
  }
}
```

### 3. Shared token

Every user has the same identity (`static-token`), so no per-user policy or
impersonation. Each user sets the token in their environment:

```sh
export KLUSTER_MCP_AUTH_TOKEN=...   # e.g. in ~/.zshrc, or from a secrets manager

claude mcp add --transport http k8s https://k8s-mcp.example.com/mcp \
  --header 'Authorization: Bearer ${KLUSTER_MCP_AUTH_TOKEN}'
```

```json
{
  "mcpServers": {
    "k8s": {
      "type": "http",
      "url": "https://k8s-mcp.example.com/mcp",
      "headers": { "Authorization": "Bearer ${KLUSTER_MCP_AUTH_TOKEN}" }
    }
  }
}
```

The single quotes in the command keep the shell from expanding the variable,
so the reference (not the secret) is stored and expanded at connect time.

### 4. OIDC, browser login (dynamic client registration)

For identity providers that let MCP clients register themselves (dynamic
client registration), such as Keycloak or Auth0 when enabled. The server must
run with `--public-url`. There is nothing secret in the configuration:

```sh
claude mcp add --transport http k8s https://k8s-mcp.example.com/mcp
```

```json
{
  "mcpServers": {
    "k8s": {
      "type": "http",
      "url": "https://k8s-mcp.example.com/mcp"
    }
  }
}
```

The first time, run `/mcp`, select `k8s` and choose **Authenticate**. A
browser opens for the login; Claude Code stores and refreshes the token.

### 5. OIDC, browser login (pre-registered client, Entra ID)

For identity providers without dynamic client registration, such as
Microsoft Entra ID and most Okta setups. Register an OAuth client for Claude
Code in the IdP and give its client ID here.

Server flags (Entra ID example):

```sh
kluster-mcp --transport http --addr :8080 --stateless \
  --oidc-issuer-url "https://login.microsoftonline.com/<tenant-id>/v2.0" \
  --oidc-audience   "<client-id>" \
  --oidc-username-claim preferred_username \
  --public-url   https://k8s-mcp.internal.example.com/mcp \
  --oauth-scopes "api://<client-id>/mcp.access,offline_access" \
  --policy /etc/kluster-mcp/policy.yaml --impersonate
```

Client:

```sh
claude mcp add -s project --transport http \
  --client-id <client-id> --callback-port 33418 \
  k8s https://k8s-mcp.internal.example.com/mcp
```

```json
{
  "mcpServers": {
    "k8s": {
      "type": "http",
      "url": "https://k8s-mcp.internal.example.com/mcp",
      "oauth": {
        "clientId": "<client-id>",
        "callbackPort": 33418
      }
    }
  }
}
```

Log in with `/mcp` → `k8s` → **Authenticate**, as in scenario 4.

In the Entra app registration:

- **Authentication → Add a platform → Mobile and desktop applications**, with
  redirect URI `http://localhost:33418/callback`. The port must match
  `callbackPort`. If Entra reports `AADSTS50011`, its message shows the
  redirect URI that was sent; register that one.
- **Allow public client flows: Yes.** Claude Code can't keep a client secret.
- **Expose an API**: add the scope `mcp.access`, matching `--oauth-scopes`.
- **Manifest**: `"requestedAccessTokenVersion": 2`, so tokens carry the v2
  issuer and `aud` = the client ID. See
  [Authentication](authentication.md#setting-up-your-identity-provider).

`offline_access` in `--oauth-scopes` makes Entra return a refresh token, so
users aren't sent back to the browser every hour.

If the server uses a certificate from a private CA, each user also needs
`export NODE_EXTRA_CA_CERTS=/path/to/corp-ca.pem` before starting Claude Code.

### 6. OIDC, token from a command

When a browser login isn't possible, `headersHelper` runs a command on each
connection and uses the JSON object it prints as request headers, so the
token stays fresh. The command can be any tool that prints a JWT for the
server's audience:

```sh
claude mcp add-json -s project k8s '{
  "type": "http",
  "url": "https://k8s-mcp.example.com/mcp",
  "headersHelper": "printf '"'"'{\"Authorization\":\"Bearer %s\"}'"'"' \"$(kubectl oidc-login get-token --oidc-issuer-url=https://login.example.com --oidc-client-id=kluster-mcp | jq -r .status.token)\""
}'
```

That quoting is awkward on the command line; it's easier to put the command
in a script and reference it:

```sh
#!/bin/sh
# /usr/local/bin/k8s-mcp-headers: print MCP request headers with a fresh JWT
token=$(kubectl oidc-login get-token \
  --oidc-issuer-url=https://login.example.com \
  --oidc-client-id=kluster-mcp | jq -r .status.token)
printf '{"Authorization":"Bearer %s"}' "$token"
```

```json
{
  "mcpServers": {
    "k8s": {
      "type": "http",
      "url": "https://k8s-mcp.example.com/mcp",
      "headersHelper": "/usr/local/bin/k8s-mcp-headers"
    }
  }
}
```

With Entra ID and the Azure CLI, the token command is
`az account get-access-token --scope api://<client-id>/mcp.access --query accessToken -o tsv`.
For it to work, add the Azure CLI's client ID
`04b07795-8ddb-461a-bbee-02f9e1bf7b46` under **Expose an API → Authorized
client applications**.

### All scenarios in one file

A team `.mcp.json` can list several servers side by side, for example a
local read-only server and the shared one:

```json
{
  "mcpServers": {
    "k8s-local": {
      "type": "stdio",
      "command": "/absolute/path/to/bin/kluster-mcp",
      "args": ["--readonly"]
    },
    "k8s-prod": {
      "type": "http",
      "url": "https://k8s-mcp.internal.example.com/mcp",
      "oauth": { "clientId": "<client-id>", "callbackPort": 33418 }
    }
  }
}
```

## Claude Desktop

### stdio

Edit `~/Library/Application Support/Claude/claude_desktop_config.json` (macOS):

```json
{
  "mcpServers": {
    "k8s": {
      "command": "/absolute/path/to/bin/kluster-mcp",
      "args": ["--readonly", "--context", "staging"],
      "env": { "KUBECONFIG": "/Users/you/.kube/config" }
    }
  }
}
```

Restart Claude Desktop after editing. GUI apps don't inherit your shell
environment, so set `KUBECONFIG` (and `PATH`, if your kubeconfig uses an exec
credential plugin such as `aws`, `gke-gcloud-auth-plugin` or `kubelogin`) in `env`.

### Streamable HTTP

`claude_desktop_config.json` only launches local commands. To reach an HTTP
server from it, use the [`mcp-remote`](https://www.npmjs.com/package/mcp-remote)
bridge (needs Node.js):

```json
{
  "mcpServers": {
    "k8s": {
      "command": "npx",
      "args": [
        "-y", "mcp-remote", "http://127.0.0.1:8080/mcp",
        "--header", "Authorization:${AUTH_HEADER}"
      ],
      "env": { "AUTH_HEADER": "Bearer paste-token-here" }
    }
  }
}
```

`mcp-remote` substitutes `${AUTH_HEADER}` from `env` itself. Writing it as
`Authorization:${AUTH_HEADER}`, with no space after the colon, avoids an
argument-quoting bug in some clients. Drop both `--header` lines if the server
has no token. Add `--allow-http` after the URL if the server isn't on
`localhost`/`127.0.0.1` and has no TLS.

Claude Desktop's **Settings → Connectors → Add custom connector** connects to
remote servers through Anthropic's cloud. It needs a server reachable from the
public internet over HTTPS, and authenticates with OAuth. A server running with
OIDC and `--public-url` can work with it, provided your IdP accepts that client.
The shared-token mode can't.

## MCP Inspector (interactive testing)

```sh
# stdio
npx @modelcontextprotocol/inspector ./bin/kluster-mcp --readonly

# Streamable HTTP: start the server, then
npx @modelcontextprotocol/inspector
```

For HTTP, set **Transport Type** to *Streamable HTTP* and **URL** to
`http://127.0.0.1:8080/mcp` in the web UI. If the server needs a token, add an
`Authorization` header with the value `Bearer <token>` under
**Authentication**. Then **Connect**, and list and call tools by hand.

## Raw JSON-RPC smoke test

**stdio:**

```sh
{
  echo '{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"cli","version":"0"}}}'
  sleep 0.3
  echo '{"jsonrpc":"2.0","method":"notifications/initialized"}'
  echo '{"jsonrpc":"2.0","id":2,"method":"tools/list"}'
  sleep 0.5
} | ./bin/kluster-mcp --readonly 2>/dev/null
```

**Streamable HTTP.** With the server running, put the token or JWT in
`$TOKEN` (or drop the `Authorization` header if there's no auth):

```sh
URL=http://127.0.0.1:8080/mcp
H=(-H "Authorization: Bearer $TOKEN"
   -H 'Content-Type: application/json'
   -H 'Accept: application/json, text/event-stream')

curl -s http://127.0.0.1:8080/healthz   # -> ok

# 1. initialize, and capture the session id from the response headers
SID=$(curl -s -D - -o /dev/null "${H[@]}" $URL \
  -d '{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"curl","version":"0"}}}' \
  | awk -F': ' 'tolower($1)=="mcp-session-id"{print $2}' | tr -d '\r')

# 2. finish the handshake, then call a tool in the same session
S=(-H "Mcp-Session-Id: $SID" -H 'MCP-Protocol-Version: 2025-06-18')
curl -s "${H[@]}" "${S[@]}" $URL -d '{"jsonrpc":"2.0","method":"notifications/initialized"}'
curl -s "${H[@]}" "${S[@]}" $URL \
  -d '{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"list_pods","arguments":{"namespace":"default"}}}'
```

The response arrives as a server-sent event (`event: message` / `data: {...}`).
With a policy in place, `tools/list` only shows the tools your token's
identity may use.
