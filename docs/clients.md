# Connecting MCP clients

- [Claude Code](#claude-code)
- [Claude Desktop](#claude-desktop)
- [MCP Inspector](#mcp-inspector-interactive-testing)
- [Raw JSON-RPC smoke test](#raw-json-rpc-smoke-test)

## Claude Code

### stdio

Claude Code starts the binary. Use the **absolute path**:

```sh
# read-only (recommended to start with)
claude mcp add k8s -- /absolute/path/to/bin/kluster-mcp --readonly

# pin a specific cluster context
claude mcp add k8s-prod -- /absolute/path/to/bin/kluster-mcp --readonly --context prod
```

### Streamable HTTP

Start the server yourself (or deploy it), then point Claude Code at its URL:

```sh
# local server, no token
claude mcp add --transport http k8s http://127.0.0.1:8080/mcp

# shared token
claude mcp add --transport http k8s https://k8s-mcp.example.com/mcp \
  --header "Authorization: Bearer $KLUSTER_MCP_AUTH_TOKEN"

# OIDC with --public-url set on the server: no header; log in when prompted
claude mcp add --transport http k8s https://k8s-mcp.example.com/mcp
```

With OIDC, Claude Code finds your identity provider through the server's
protected resource metadata and walks you through the login. Inside a session,
`/mcp` shows the server's status and lets you authenticate. Your IdP must
accept Claude Code as an OAuth client. See
[Authentication](authentication.md#getting-a-token-to-the-client), which also
covers passing a JWT in a header instead.

Check the connection:

```sh
claude mcp list            # should show k8s as connected
```

To share the configuration with a team, commit a project-scoped `.mcp.json`.
Claude Code expands `${VAR}` there, so each person keeps their token in their
own environment and it never goes into git:

```json
{
  "mcpServers": {
    "k8s-local": {
      "command": "/absolute/path/to/bin/kluster-mcp",
      "args": ["--readonly"]
    },
    "k8s-shared": {
      "type": "http",
      "url": "https://k8s-mcp.example.com/mcp",
      "headers": { "Authorization": "Bearer ${KLUSTER_MCP_AUTH_TOKEN}" }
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
