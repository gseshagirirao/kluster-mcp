# Authentication

Authentication answers **who is calling**. It only applies to the HTTP
transport. With stdio, the person who launched the binary is the only user.

| Mode | Enable with | Identity of each caller | Use it for |
|---|---|---|---|
| none | default | none | Loopback only (`127.0.0.1`), single user |
| shared token | `KLUSTER_MCP_AUTH_TOKEN` | everyone is `static-token` | Small teams, no per-user control |
| OIDC | `--oidc-issuer-url` + `--oidc-audience` | user name and groups from the JWT | Per-user policy, impersonation, audit |

Only OIDC gives each caller their own identity, so only OIDC works with
`--impersonate`. A policy works with a shared token, but can only grant roles to
the single user `static-token`.

## Shared token

```sh
export KLUSTER_MCP_AUTH_TOKEN="$(openssl rand -hex 32)"
kluster-mcp --transport http --addr :8080 --readonly
```

Clients send `Authorization: Bearer <token>`. The comparison is constant-time.
Anyone with the token has everything the server's Kubernetes credentials allow,
so pair it with `--readonly` and read-only RBAC.

## OIDC

The server accepts JWTs signed by your identity provider (IdP): Okta, Microsoft
Entra ID, Google, Keycloak, Dex, Auth0, Ping and so on. For each request it:

1. reads the issuer's discovery document
   (`<issuer>/.well-known/openid-configuration`) at startup and fetches its
   signing keys (JWKS). It refreshes them automatically when the IdP rotates keys;
2. verifies the JWT's **signature**, **issuer** (`iss`), **audience** (`aud`
   must contain `--oidc-audience`) and **expiry** (`exp`);
3. takes the user name from `--oidc-username-claim` (default `email`). With
   `email`, a token carrying `email_verified: false` is rejected, as the
   Kubernetes API server does;
4. takes groups from `--oidc-groups-claim` (default `groups`).

Invalid tokens get HTTP 401. The reason is logged on the server at
`--log-level debug` and isn't sent to the client.

```sh
kluster-mcp --transport http --addr :8080 \
  --oidc-issuer-url https://login.example.com \
  --oidc-audience kluster-mcp \
  --oidc-username-claim email \
  --oidc-groups-claim groups
```

Startup fails if the issuer can't be reached or its discovery document is
invalid. That catches a wrong URL immediately.

### Setting up your identity provider

You need an OAuth/OIDC application whose tokens carry:

| Claim | Must contain | Flag |
|---|---|---|
| `iss` | exactly the issuer URL you configure | `--oidc-issuer-url` |
| `aud` | the audience you configure | `--oidc-audience` |
| a user claim | a stable, unique user name (`email`, `preferred_username`, `upn`, `sub`) | `--oidc-username-claim` |
| a groups claim | the user's groups, as names you will use in the policy and RBAC | `--oidc-groups-claim` |

Provider notes:

- **Reuse your kubectl OIDC client** if you have one. Use the same client ID as
  `--oidc-audience` and the same claims as the API server's `--oidc-*` flags.
  The same token then works for kubectl and MCP, and user names line up exactly.
- **Groups claim.** Most IdPs only include groups when asked: add a groups claim
  mapper (Keycloak), configure "groups claim" (Okta, Entra ID), or request the
  `groups` scope (Dex). Entra ID puts group **object IDs** in `groups` by
  default; either use those IDs in your policy and RBAC, or configure the app
  to emit names.
- **`email` vs other claims.** If emails can change or be reused in your
  organisation, prefer an immutable claim such as `sub` or `oid`, at the cost of
  less readable policies and audit logs.
- **Access tokens vs ID tokens.** Either works if it is a JWT with the claims
  above. Some IdPs issue opaque (non-JWT) access tokens. Those can't be
  verified here; use ID tokens, or configure the IdP to issue JWT access tokens
  for an API whose identifier you set as `--oidc-audience`.

### Getting a token to the client

**Option 1: OAuth discovery (best).** Set `--public-url` to the external URL of
the MCP endpoint. The server then:

- serves [OAuth 2.0 Protected Resource Metadata (RFC 9728)](https://datatracker.ietf.org/doc/html/rfc9728)
  at `/.well-known/oauth-protected-resource` and
  `/.well-known/oauth-protected-resource/<path>`, naming your issuer as the
  authorization server;
- adds `WWW-Authenticate: Bearer resource_metadata="…"` to every 401 response.

MCP clients that implement MCP authorization use this to find your IdP and run
the browser login for the user. Your IdP must allow that client: either it
supports dynamic client registration, or you pre-register an OAuth client for
it following the client's documentation. Make sure the tokens it issues carry
the audience you configured.

```sh
curl -s https://k8s-mcp.example.com/.well-known/oauth-protected-resource/mcp
# {"resource":"https://k8s-mcp.example.com/mcp","authorization_servers":["https://login.example.com"],
#  "bearer_methods_supported":["header"],"resource_name":"kluster-mcp (Kubernetes troubleshooting)"}
```

**Option 2: Pass a token in a header.** Get a token with any OIDC tool and send
it as `Authorization: Bearer <jwt>`. For example, with
[kubelogin](https://github.com/int128/kubelogin), if the audience is your kubectl
client ID:

```sh
export KLUSTER_MCP_JWT=$(kubectl oidc-login get-token \
  --oidc-issuer-url=https://login.example.com \
  --oidc-client-id=kluster-mcp | jq -r .status.token)

claude mcp add --transport http k8s https://k8s-mcp.example.com/mcp \
  --header "Authorization: Bearer $KLUSTER_MCP_JWT"
```

ID tokens usually expire within an hour, so a static header needs refreshing.
If your MCP client can run a command to produce headers on each connection,
use that to call the token command. See [Connecting MCP clients](clients.md).

### Sessions and token expiry

Every HTTP request carries the token and is verified again, so an expired or
revoked-by-rotation token stops working on the next request. With sessions
(the default), the SDK binds each session to the user who created it. A
different user's token can't continue someone else's session.

## Behind an authenticating proxy

If an ingress or service mesh already authenticates users, you can run without
server-side authentication (`--insecure-allow-unauthenticated`). The server
then has no per-user identity, so `--policy` and `--impersonate` are not
available. To use them, have the proxy forward the user's JWT in the
`Authorization` header and configure OIDC here as well.
