package authz

import (
	"context"
	"log/slog"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// MiddlewareOptions configures Middleware.
type MiddlewareOptions struct {
	// Policy, if non-nil, is enforced on tools/call and used to filter
	// tools/list. When nil the middleware only attaches the caller's identity
	// to the request context (for impersonation).
	Policy *Store
	// DefaultNamespace is the namespace tools use when a call omits one.
	DefaultNamespace string
	// ClusterScoped reports whether a tool is cluster-scoped, so namespace
	// guardrails don't apply to it. May be nil.
	ClusterScoped func(tool string) bool
	// Logger receives one audit record per authorization decision.
	Logger *slog.Logger
}

// Middleware returns MCP receiving middleware that:
//
//  1. puts the caller's Identity (from the verified bearer token) into the
//     request context, where ImpersonatingTransport picks it up;
//  2. when a policy is configured, authorizes every tools/call and removes
//     tools the caller may not use from tools/list.
//
// A denied call is returned as a tool error result (isError: true) so the
// model sees why, and is never passed to the tool handler.
func Middleware(opts MiddlewareOptions) mcp.Middleware {
	logger := opts.Logger
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	return func(next mcp.MethodHandler) mcp.MethodHandler {
		return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
			var id Identity
			authed := false
			if extra := req.GetExtra(); extra != nil {
				id, authed = IdentityFromTokenInfo(extra.TokenInfo)
			}
			if authed {
				ctx = WithIdentity(ctx, id)
			}
			if opts.Policy == nil {
				return next(ctx, method, req)
			}

			switch method {
			case "tools/call":
				params, ok := req.GetParams().(*mcp.CallToolParamsRaw)
				if !ok || params == nil {
					return next(ctx, method, req) // malformed; the SDK rejects it
				}
				var d Decision
				if authed {
					d = opts.Policy.Policy().Authorize(id, Request{
						Tool:             params.Name,
						Arguments:        params.Arguments,
						DefaultNamespace: opts.DefaultNamespace,
						ClusterScoped:    opts.ClusterScoped != nil && opts.ClusterScoped(params.Name),
					})
				} else {
					d = Decision{Reason: "request is not authenticated"}
				}
				audit(ctx, logger, id, params.Name, d)
				if !d.Allowed {
					return denied(params.Name, d.Reason), nil
				}
				return next(ctx, method, req)

			case "tools/list":
				res, err := next(ctx, method, req)
				if err != nil {
					return res, err
				}
				lr, ok := res.(*mcp.ListToolsResult)
				if !ok || lr == nil {
					return res, err
				}
				p := opts.Policy.Policy()
				out := *lr // shallow copy: don't modify the SDK's result
				out.Tools = make([]*mcp.Tool, 0, len(lr.Tools))
				for _, t := range lr.Tools {
					if authed && p.CanSeeTool(id, t.Name) {
						out.Tools = append(out.Tools, t)
					}
				}
				// The list is per user and can change on policy reload: it
				// must not be shared between users or cached.
				out.CacheScope = "private"
				out.TTLMs = 0
				return &out, nil
			}
			return next(ctx, method, req)
		}
	}
}

func denied(tool, reason string) *mcp.CallToolResult {
	return &mcp.CallToolResult{
		IsError: true,
		Content: []mcp.Content{&mcp.TextContent{
			Text: "permission denied by MCP server policy: cannot call " + tool + ": " + reason,
		}},
	}
}

func audit(ctx context.Context, logger *slog.Logger, id Identity, tool string, d Decision) {
	level := slog.LevelInfo
	attrs := []any{"user", id.User, "groups", id.Groups, "tool", tool, "allowed", d.Allowed}
	if d.Allowed {
		attrs = append(attrs, "role", d.Role)
	} else {
		level = slog.LevelWarn
		attrs = append(attrs, "reason", d.Reason)
	}
	logger.Log(ctx, level, "authz decision", attrs...)
}
