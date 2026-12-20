package main

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/modelcontextprotocol/go-sdk/oauthex"

	"github.com/gseshagirirao/kluster-mcp/internal/authz"
	"github.com/gseshagirirao/kluster-mcp/internal/config"
)

// shutdownTimeout bounds how long in-flight requests get to finish after a
// shutdown signal before connections are closed.
const shutdownTimeout = 10 * time.Second

// authenticator is the configured way of verifying bearer tokens on the MCP
// endpoint.
type authenticator struct {
	// mode is "oidc", "token" or "none".
	mode     string
	verifier auth.TokenVerifier // nil when mode is "none"
	// allowMissingExpiration is set for the static token, which never expires.
	allowMissingExpiration bool
	// resourceMetadata, when set, is served at metadataPaths and advertised in
	// WWW-Authenticate challenges (RFC 9728) so MCP clients can find the
	// OAuth authorization server.
	resourceMetadata    *oauthex.ProtectedResourceMetadata
	resourceMetadataURL string
	metadataPaths       []string
}

// newAuthenticator builds the verifier for cfg. For OIDC it contacts the
// issuer for discovery, so startup fails fast on a wrong issuer URL.
func newAuthenticator(ctx context.Context, cfg config.HTTPConfig, logger *slog.Logger) (*authenticator, error) {
	switch {
	case cfg.OIDC.Enabled():
		v, err := authz.NewOIDCVerifier(ctx, authz.OIDCConfig{
			IssuerURL:     cfg.OIDC.IssuerURL,
			Audience:      cfg.OIDC.Audience,
			UsernameClaim: cfg.OIDC.UsernameClaim,
			GroupsClaim:   cfg.OIDC.GroupsClaim,
		}, logger)
		if err != nil {
			return nil, err
		}
		a := &authenticator{mode: "oidc", verifier: v}
		if cfg.PublicURL != "" {
			if err := a.setResourceMetadata(cfg.PublicURL, cfg.OIDC.IssuerURL, cfg.OAuthScopes); err != nil {
				return nil, err
			}
		}
		return a, nil
	case cfg.AuthToken != "":
		return &authenticator{mode: "token", verifier: staticTokenVerifier(cfg.AuthToken), allowMissingExpiration: true}, nil
	default:
		return &authenticator{mode: "none"}, nil
	}
}

// setResourceMetadata configures OAuth 2.0 Protected Resource Metadata for the
// MCP endpoint at publicURL. Per RFC 9728 it is served at
// /.well-known/oauth-protected-resource followed by the resource's path, and
// also at the bare well-known path for clients that don't append it. scopes,
// if any, tell clients which scopes to request from the authorization server.
func (a *authenticator) setResourceMetadata(publicURL, issuer string, scopes []string) error {
	u, err := url.Parse(publicURL)
	if err != nil {
		return fmt.Errorf("--public-url: %w", err)
	}
	const wellKnown = "/.well-known/oauth-protected-resource"
	p := strings.TrimSuffix(u.EscapedPath(), "/")
	a.metadataPaths = []string{wellKnown}
	if p != "" {
		a.metadataPaths = append(a.metadataPaths, wellKnown+p)
	}
	a.resourceMetadataURL = u.Scheme + "://" + u.Host + a.metadataPaths[len(a.metadataPaths)-1]
	a.resourceMetadata = &oauthex.ProtectedResourceMetadata{
		Resource:               publicURL,
		AuthorizationServers:   []string{issuer},
		BearerMethodsSupported: []string{"header"},
		ScopesSupported:        scopes,
		ResourceName:           "kluster-mcp (Kubernetes troubleshooting)",
	}
	return nil
}

// newHTTPHandler returns the full HTTP handler: the MCP Streamable HTTP
// endpoint at cfg.Path (behind bearer-token auth when configured, and
// cross-origin protection), an unauthenticated /healthz, and OAuth protected
// resource metadata when configured.
func newHTTPHandler(server *mcp.Server, cfg config.HTTPConfig, authn *authenticator, logger *slog.Logger) http.Handler {
	var mcpHandler http.Handler = mcp.NewStreamableHTTPHandler(
		func(*http.Request) *mcp.Server { return server },
		&mcp.StreamableHTTPOptions{
			Stateless:      cfg.Stateless,
			SessionTimeout: cfg.SessionTimeout,
			Logger:         logger,
		},
	)
	// Reject browser-initiated cross-site requests (CSRF). Non-browser MCP
	// clients don't send Sec-Fetch-Site/Origin and are unaffected.
	mcpHandler = http.NewCrossOriginProtection().Handler(mcpHandler)
	if authn != nil && authn.verifier != nil {
		mcpHandler = auth.RequireBearerToken(authn.verifier, &auth.RequireBearerTokenOptions{
			AllowMissingExpiration: authn.allowMissingExpiration,
			ResourceMetadataURL:    authn.resourceMetadataURL,
		})(mcpHandler)
	}

	mux := http.NewServeMux()
	mux.Handle(cfg.Path, mcpHandler)
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, _ = w.Write([]byte("ok\n"))
	})
	if authn != nil && authn.resourceMetadata != nil {
		h := auth.ProtectedResourceMetadataHandler(authn.resourceMetadata)
		for _, p := range authn.metadataPaths {
			mux.Handle(p, h)
		}
	}
	return mux
}

// staticTokenVerifier accepts exactly one shared secret. Both sides are
// hashed first so the constant-time compare doesn't leak the token length.
func staticTokenVerifier(token string) auth.TokenVerifier {
	want := sha256.Sum256([]byte(token))
	return func(_ context.Context, got string, _ *http.Request) (*auth.TokenInfo, error) {
		h := sha256.Sum256([]byte(got))
		if subtle.ConstantTimeCompare(h[:], want[:]) != 1 {
			return nil, auth.ErrInvalidToken
		}
		// A fixed UserID lets the SDK bind each session to the authenticated
		// principal, and lets a policy file grant roles to the shared token
		// (bind users: ["static-token"]).
		return &auth.TokenInfo{UserID: staticTokenUser}, nil
	}
}

// staticTokenUser is the identity of every caller using $KLUSTER_MCP_AUTH_TOKEN.
const staticTokenUser = "static-token"

// serveHTTP listens on cfg.Addr and serves until ctx is cancelled, then shuts
// down gracefully.
func serveHTTP(ctx context.Context, server *mcp.Server, cfg config.HTTPConfig, authn *authenticator, logger *slog.Logger) error {
	ln, err := net.Listen("tcp", cfg.Addr)
	if err != nil {
		return fmt.Errorf("listen on %s: %w", cfg.Addr, err)
	}

	srv := &http.Server{
		Handler:           newHTTPHandler(server, cfg, authn, logger),
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       2 * time.Minute,
		// No WriteTimeout: SSE streams and slow tool calls are long-lived.
		ErrorLog: slog.NewLogLogger(logger.Handler(), slog.LevelWarn),
		BaseContext: func(net.Listener) context.Context {
			return ctx
		},
	}

	logger.Info("serving MCP over Streamable HTTP",
		"url", "http://"+ln.Addr().String()+cfg.Path,
		"auth", authn.mode,
		"stateless", cfg.Stateless,
	)

	errc := make(chan error, 1)
	go func() { errc <- srv.Serve(ln) }()

	select {
	case err := <-errc:
		return fmt.Errorf("http server: %w", err)
	case <-ctx.Done():
	}

	logger.Info("shutting down HTTP server")
	shutdownCtx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		// Long-lived SSE streams may not finish in time; force-close them.
		_ = srv.Close()
		if !errors.Is(err, context.DeadlineExceeded) {
			return fmt.Errorf("http shutdown: %w", err)
		}
	}
	if err := <-errc; err != nil && !errors.Is(err, http.ErrServerClosed) {
		return fmt.Errorf("http server: %w", err)
	}
	return nil
}
