// Package authz implements access control for the MCP server:
//
//   - Identity: who is calling, taken from the verified bearer token.
//   - Policy: which MCP tools each user or group may call, plus guardrails on
//     tool arguments (namespaces, replica counts). Loaded from a YAML file and
//     hot-reloaded.
//   - Middleware: enforces the policy on tools/call and filters tools/list.
//   - Impersonation: a client-go transport wrapper that makes every Kubernetes
//     API call as the calling user, so Kubernetes RBAC has the final say.
//   - OIDC: a bearer-token verifier for JWTs issued by an OpenID Connect
//     provider.
//
// See docs/authorization-policy.md and docs/kubernetes-impersonation.md.
package authz

import (
	"context"
	"slices"

	"github.com/modelcontextprotocol/go-sdk/auth"
)

// GroupsKey is the auth.TokenInfo.Extra key under which token verifiers store
// the caller's groups as a []string.
const GroupsKey = "groups"

// Identity is the authenticated caller of an MCP request.
type Identity struct {
	// User is the stable user name, e.g. alice@example.com.
	User string
	// Groups are the caller's groups as asserted by the identity provider,
	// without any prefix.
	Groups []string
}

type identityKey struct{}

// WithIdentity returns a copy of ctx carrying id.
func WithIdentity(ctx context.Context, id Identity) context.Context {
	return context.WithValue(ctx, identityKey{}, id)
}

// IdentityFrom returns the identity stored in ctx by WithIdentity.
func IdentityFrom(ctx context.Context) (Identity, bool) {
	id, ok := ctx.Value(identityKey{}).(Identity)
	return id, ok
}

// IdentityFromTokenInfo builds an Identity from verified token information.
// It reports false when ti is nil or carries no user.
func IdentityFromTokenInfo(ti *auth.TokenInfo) (Identity, bool) {
	if ti == nil || ti.UserID == "" {
		return Identity{}, false
	}
	id := Identity{User: ti.UserID}
	if groups, ok := ti.Extra[GroupsKey].([]string); ok {
		id.Groups = slices.Clone(groups)
	}
	return id, true
}
