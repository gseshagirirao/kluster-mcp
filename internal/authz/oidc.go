package authz

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"

	"github.com/coreos/go-oidc/v3/oidc"
	"github.com/modelcontextprotocol/go-sdk/auth"
)

// OIDCConfig configures NewOIDCVerifier.
type OIDCConfig struct {
	// IssuerURL is the OpenID Connect issuer, e.g. https://login.example.com.
	// Its discovery document must be at IssuerURL/.well-known/openid-configuration.
	IssuerURL string
	// Audience is the value the token's "aud" claim must contain: the OAuth
	// client ID for ID tokens, or the API identifier for JWT access tokens.
	Audience string
	// UsernameClaim names the claim used as the user name (default "email").
	UsernameClaim string
	// GroupsClaim names the claim holding the user's groups (default
	// "groups"). A missing claim means no groups.
	GroupsClaim string
}

// NewOIDCVerifier discovers the issuer's signing keys and returns a bearer
// token verifier for the MCP HTTP endpoint. Keys are fetched from the issuer's
// JWKS endpoint and refreshed automatically on rotation; ctx bounds their
// lifetime, so pass a context that lives as long as the server.
func NewOIDCVerifier(ctx context.Context, cfg OIDCConfig, logger *slog.Logger) (auth.TokenVerifier, error) {
	provider, err := oidc.NewProvider(ctx, cfg.IssuerURL)
	if err != nil {
		return nil, fmt.Errorf("oidc discovery for %s: %w", cfg.IssuerURL, err)
	}
	return newTokenVerifier(provider.Verifier(&oidc.Config{ClientID: cfg.Audience}), cfg, logger), nil
}

// newTokenVerifier adapts an *oidc.IDTokenVerifier (which checks signature,
// issuer, audience and expiry) to an auth.TokenVerifier that also extracts the
// user name and groups.
func newTokenVerifier(v *oidc.IDTokenVerifier, cfg OIDCConfig, logger *slog.Logger) auth.TokenVerifier {
	if cfg.UsernameClaim == "" {
		cfg.UsernameClaim = "email"
	}
	if cfg.GroupsClaim == "" {
		cfg.GroupsClaim = "groups"
	}
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	return func(ctx context.Context, raw string, _ *http.Request) (*auth.TokenInfo, error) {
		reject := func(reason string, args ...any) (*auth.TokenInfo, error) {
			// The reason goes to the server log only; clients just get 401.
			logger.Debug("rejected bearer token", append([]any{"reason", reason}, args...)...)
			return nil, auth.ErrInvalidToken
		}

		tok, err := v.Verify(ctx, raw)
		if err != nil {
			return reject("verification failed", "error", err)
		}
		var claims map[string]any
		if err := tok.Claims(&claims); err != nil {
			return reject("unreadable claims", "error", err)
		}

		user, _ := claims[cfg.UsernameClaim].(string)
		if user == "" {
			return reject("missing username claim", "claim", cfg.UsernameClaim)
		}
		// Like the Kubernetes API server: an email is only trusted as an
		// identity if the provider hasn't marked it unverified.
		if cfg.UsernameClaim == "email" {
			if verified, ok := claims["email_verified"].(bool); ok && !verified {
				return reject("email not verified", "user", user)
			}
		}
		groups, err := stringList(claims[cfg.GroupsClaim])
		if err != nil {
			return reject("bad groups claim", "claim", cfg.GroupsClaim, "error", err)
		}

		return &auth.TokenInfo{
			UserID:     user,
			Expiration: tok.Expiry,
			Extra:      map[string]any{GroupsKey: groups},
		}, nil
	}
}

// stringList accepts a claim that is absent, a single string, or an array of
// strings.
func stringList(v any) ([]string, error) {
	switch v := v.(type) {
	case nil:
		return nil, nil
	case string:
		return []string{v}, nil
	case []any:
		out := make([]string, 0, len(v))
		for _, e := range v {
			s, ok := e.(string)
			if !ok {
				return nil, fmt.Errorf("non-string element %v", e)
			}
			out = append(out, s)
		}
		return out, nil
	default:
		return nil, fmt.Errorf("unexpected type %T", v)
	}
}
