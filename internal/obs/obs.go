// Package obs provides request logging for the MCP server: one log line per
// MCP request (with tool name and arguments for tools/call) and one per
// Kubernetes API request, correlated by the MCP request ID.
package obs

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// maxArgBytes caps how much of a tool call's arguments is logged.
const maxArgBytes = 1024

type ctxKey struct{}

// callInfo identifies the MCP request a Kubernetes API call was made for.
type callInfo struct {
	reqID string
	tool  string
}

func withCall(ctx context.Context, ci callInfo) context.Context {
	return context.WithValue(ctx, ctxKey{}, ci)
}

func callFrom(ctx context.Context) (callInfo, bool) {
	ci, ok := ctx.Value(ctxKey{}).(callInfo)
	return ci, ok
}

// Middleware logs every MCP request the server receives.
//
// tools/call and other requests are logged at Info; pings and notifications
// at Debug. Failed requests and tool results with isError are logged at Warn.
func Middleware(logger *slog.Logger) mcp.Middleware {
	return func(next mcp.MethodHandler) mcp.MethodHandler {
		return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
			start := time.Now()
			attrs := []any{"method", method}

			ci := callInfo{}
			if id := req.GetID(); id.IsValid() {
				ci.reqID = fmt.Sprint(id.Raw())
				attrs = append(attrs, "id", ci.reqID)
			}
			if s, ok := req.GetSession().(*mcp.ServerSession); ok && s.ID() != "" {
				attrs = append(attrs, "session", shortID(s.ID()))
			}
			if extra := req.GetExtra(); extra != nil && extra.TokenInfo != nil && extra.TokenInfo.UserID != "" {
				attrs = append(attrs, "user", extra.TokenInfo.UserID)
			}
			if p, ok := req.GetParams().(*mcp.CallToolParamsRaw); ok && p != nil {
				ci.tool = p.Name
				attrs = append(attrs, "tool", p.Name, "args", truncate(string(p.Arguments), maxArgBytes))
			}

			res, err := next(withCall(ctx, ci), method, req)

			attrs = append(attrs, "duration", time.Since(start).Round(time.Microsecond))
			level := slog.LevelInfo
			if method == "ping" || strings.HasPrefix(method, "notifications/") {
				level = slog.LevelDebug
			}
			switch {
			case err != nil:
				level = slog.LevelWarn
				attrs = append(attrs, "error", err)
			default:
				if r, ok := res.(*mcp.CallToolResult); ok && r != nil && r.IsError {
					level = slog.LevelWarn
					attrs = append(attrs, "toolError", toolErrorText(r))
				}
			}
			logger.Log(ctx, level, "mcp request", attrs...)
			return res, err
		}
	}
}

// WrapTransport returns a client-go transport wrapper that logs each
// Kubernetes API request at Info (Warn for errors and 4xx/5xx), tagged with
// the MCP request ID and tool name that triggered it and, when impersonation
// is on, the user the request was made as. Install it inside the
// impersonation wrapper so it sees the Impersonate-User header.
func WrapTransport(logger *slog.Logger) func(http.RoundTripper) http.RoundTripper {
	return func(rt http.RoundTripper) http.RoundTripper {
		return roundTripFunc(func(req *http.Request) (*http.Response, error) {
			start := time.Now()
			resp, err := rt.RoundTrip(req)

			attrs := []any{"verb", req.Method, "path", req.URL.RequestURI()}
			if as := req.Header.Get("Impersonate-User"); as != "" {
				attrs = append(attrs, "as", as)
			}
			if ci, ok := callFrom(req.Context()); ok {
				if ci.reqID != "" {
					attrs = append(attrs, "id", ci.reqID)
				}
				if ci.tool != "" {
					attrs = append(attrs, "tool", ci.tool)
				}
			}
			level := slog.LevelInfo
			if err != nil {
				level = slog.LevelWarn
				attrs = append(attrs, "error", err)
			} else {
				attrs = append(attrs, "status", resp.StatusCode)
				if resp.StatusCode >= 400 {
					level = slog.LevelWarn
				}
			}
			// For streamed bodies (logs, watches) this is time to headers.
			attrs = append(attrs, "duration", time.Since(start).Round(time.Microsecond))
			logger.Log(req.Context(), level, "kube api", attrs...)
			return resp, err
		})
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func toolErrorText(r *mcp.CallToolResult) string {
	for _, c := range r.Content {
		if t, ok := c.(*mcp.TextContent); ok {
			return truncate(t.Text, 256)
		}
	}
	return ""
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…(truncated)"
}

func shortID(id string) string {
	if len(id) > 8 {
		return id[:8]
	}
	return id
}
