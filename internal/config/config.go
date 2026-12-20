// Package config parses and validates the server's command-line configuration.
package config

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/netip"
	"net/url"
	"os"
	"strings"
	"time"
	"unicode"
)

// Transport identifiers accepted by the --transport flag.
const (
	TransportStdio = "stdio"
	TransportHTTP  = "http"
)

// AuthTokenEnv is the environment variable that holds the bearer token
// required by the HTTP transport. It is read from the environment rather than
// a flag so the secret does not show up in process listings.
const AuthTokenEnv = "KLUSTER_MCP_AUTH_TOKEN"

// Config is the fully parsed server configuration.
type Config struct {
	// ReadOnly disables every tool that can mutate cluster state.
	ReadOnly bool
	// Kubeconfig is an explicit path to a kubeconfig file. When empty the
	// standard loading rules apply ($KUBECONFIG, ~/.kube/config, in-cluster).
	Kubeconfig string
	// Context is the kubeconfig context to use. Empty means current-context.
	Context string
	// Transport is the MCP transport to serve on.
	Transport string
	// LogLevel controls the verbosity of logs written to stderr.
	LogLevel slog.Level
	// ShowVersion prints the version and exits.
	ShowVersion bool

	// HTTP holds settings that only apply to the http transport.
	HTTP HTTPConfig
	// Policy configures the MCP-level authorization policy.
	Policy PolicyConfig
	// Impersonation configures Kubernetes user impersonation.
	Impersonation ImpersonationConfig
}

// PolicyConfig configures the authorization policy file.
type PolicyConfig struct {
	// File is the path of the policy file. Empty disables policy enforcement.
	File string
	// ReloadInterval is how often the file is checked for changes. Zero
	// disables hot reload.
	ReloadInterval time.Duration
	// ValidateOnly validates File, prints a summary and exits.
	ValidateOnly bool
}

// ImpersonationConfig configures Kubernetes impersonation of the caller.
type ImpersonationConfig struct {
	// Enabled makes every Kubernetes API call as the authenticated MCP user.
	Enabled bool
	// UserPrefix is prepended to impersonated user names.
	UserPrefix string
	// GroupPrefix is prepended to impersonated group names.
	GroupPrefix string
}

// OIDCConfig configures OpenID Connect bearer-token authentication.
type OIDCConfig struct {
	// IssuerURL enables OIDC when non-empty.
	IssuerURL string
	// Audience is the required "aud" claim value.
	Audience string
	// UsernameClaim is the claim used as the user name.
	UsernameClaim string
	// GroupsClaim is the claim holding the user's groups.
	GroupsClaim string
}

// Enabled reports whether OIDC authentication is configured.
func (o OIDCConfig) Enabled() bool { return o.IssuerURL != "" }

// HTTPConfig configures the Streamable HTTP transport.
type HTTPConfig struct {
	// Addr is the host:port to listen on.
	Addr string
	// Path is the URL path the MCP endpoint is served on.
	Path string
	// AuthToken, when non-empty, is the bearer token every MCP request must
	// carry. Populated from $KLUSTER_MCP_AUTH_TOKEN.
	AuthToken string
	// AllowUnauthenticated permits listening on a non-loopback address
	// without an auth token (e.g. behind an authenticating proxy).
	AllowUnauthenticated bool
	// Stateless disables MCP sessions: every request is handled on its own.
	Stateless bool
	// SessionTimeout closes sessions idle for longer than this. Zero disables.
	SessionTimeout time.Duration
	// OIDC configures OpenID Connect authentication. Mutually exclusive with
	// AuthToken.
	OIDC OIDCConfig
	// PublicURL is the externally visible URL of the MCP endpoint. With OIDC
	// it enables OAuth protected resource metadata (RFC 9728) so MCP clients
	// can discover the authorization server.
	PublicURL string
	// OAuthScopes are advertised as scopes_supported in the protected
	// resource metadata, so MCP clients know which scopes to request from the
	// identity provider (e.g. api://<client-id>/mcp.access for Entra ID).
	// They are not enforced on incoming tokens.
	OAuthScopes []string
}

// Authenticated reports whether the HTTP endpoint requires authentication.
func (h HTTPConfig) Authenticated() bool { return h.AuthToken != "" || h.OIDC.Enabled() }

// AuthMode names the configured authentication method: "oidc", "token" or "none".
func (h HTTPConfig) AuthMode() string {
	switch {
	case h.OIDC.Enabled():
		return "oidc"
	case h.AuthToken != "":
		return "token"
	default:
		return "none"
	}
}

// Parse parses args (excluding the program name) into a Config.
// Usage and errors are written to output.
func Parse(name string, args []string, output io.Writer) (*Config, error) {
	return parse(name, args, output, os.Getenv)
}

func parse(name string, args []string, output io.Writer, getenv func(string) string) (*Config, error) {
	cfg := &Config{}
	var logLevel string

	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(output)
	fs.BoolVar(&cfg.ReadOnly, "readonly", false, "only expose read-only tools; mutating tools are not registered")
	fs.StringVar(&cfg.Kubeconfig, "kubeconfig", "", "path to kubeconfig file (default: $KUBECONFIG or ~/.kube/config, then in-cluster)")
	fs.StringVar(&cfg.Context, "context", "", "kubeconfig context to use (default: current-context)")
	fs.StringVar(&cfg.Transport, "transport", TransportStdio, "MCP transport to serve on: stdio or http (Streamable HTTP)")
	fs.StringVar(&logLevel, "log-level", "info", "log level: debug, info, warn, error (logs go to stderr)")
	fs.BoolVar(&cfg.ShowVersion, "version", false, "print version and exit")

	fs.StringVar(&cfg.HTTP.Addr, "addr", "127.0.0.1:8080", "http transport: address to listen on")
	fs.StringVar(&cfg.HTTP.Path, "path", "/mcp", "http transport: URL path of the MCP endpoint")
	fs.BoolVar(&cfg.HTTP.Stateless, "stateless", false, "http transport: don't keep MCP sessions (each request stands alone; good for load-balanced replicas)")
	fs.DurationVar(&cfg.HTTP.SessionTimeout, "session-timeout", 30*time.Minute, "http transport: close sessions idle for this long (0 = never)")
	fs.BoolVar(&cfg.HTTP.AllowUnauthenticated, "insecure-allow-unauthenticated", false,
		"http transport: allow a non-loopback --addr without authentication (only behind an authenticating proxy)")

	fs.StringVar(&cfg.HTTP.OIDC.IssuerURL, "oidc-issuer-url", "", "http transport: authenticate callers with JWTs from this OpenID Connect issuer")
	fs.StringVar(&cfg.HTTP.OIDC.Audience, "oidc-audience", "", "http transport: required \"aud\" claim (OAuth client ID or API identifier)")
	fs.StringVar(&cfg.HTTP.OIDC.UsernameClaim, "oidc-username-claim", "email", "http transport: JWT claim used as the user name")
	fs.StringVar(&cfg.HTTP.OIDC.GroupsClaim, "oidc-groups-claim", "groups", "http transport: JWT claim holding the user's groups")
	fs.StringVar(&cfg.HTTP.PublicURL, "public-url", "", "http transport: external URL of the MCP endpoint, e.g. https://mcp.example.com/mcp; with OIDC, serves OAuth protected resource metadata")
	fs.Func("oauth-scopes", "http transport: OAuth scopes MCP clients should request at login, comma- or space-separated (advertised in the protected resource metadata; requires --public-url)", func(s string) error {
		cfg.HTTP.OAuthScopes = append(cfg.HTTP.OAuthScopes, strings.FieldsFunc(s, func(r rune) bool { return r == ',' || unicode.IsSpace(r) })...)
		return nil
	})

	fs.StringVar(&cfg.Policy.File, "policy", "", "authorization policy file (YAML); requires an authenticated http transport")
	fs.DurationVar(&cfg.Policy.ReloadInterval, "policy-reload-interval", 30*time.Second, "how often to check the policy file for changes (0 = never)")
	fs.BoolVar(&cfg.Policy.ValidateOnly, "validate-policy", false, "validate the --policy file and exit")

	fs.BoolVar(&cfg.Impersonation.Enabled, "impersonate", false, "make Kubernetes API calls as the authenticated user (requires --oidc-issuer-url)")
	fs.StringVar(&cfg.Impersonation.UserPrefix, "impersonate-user-prefix", "oidc:", "prefix added to impersonated user names; match the API server's --oidc-username-prefix")
	fs.StringVar(&cfg.Impersonation.GroupPrefix, "impersonate-group-prefix", "oidc:", "prefix added to impersonated groups; match the API server's --oidc-groups-prefix")

	if err := fs.Parse(args); err != nil {
		return nil, err
	}
	if fs.NArg() > 0 {
		return nil, fmt.Errorf("unexpected arguments: %s", strings.Join(fs.Args(), " "))
	}
	if err := cfg.LogLevel.UnmarshalText([]byte(logLevel)); err != nil {
		return nil, fmt.Errorf("invalid --log-level %q: %w", logLevel, err)
	}
	cfg.HTTP.AuthToken = strings.TrimSpace(getenv(AuthTokenEnv))
	if err := cfg.validate(); err != nil {
		return nil, err
	}
	return cfg, nil
}

func (c *Config) validate() error {
	if c.Policy.ValidateOnly {
		if c.Policy.File == "" {
			return errors.New("--validate-policy requires --policy")
		}
		return nil
	}

	switch c.Transport {
	case TransportStdio:
		if c.HTTP.OIDC.Enabled() || c.HTTP.PublicURL != "" {
			return errors.New("--oidc-* and --public-url only apply to --transport http")
		}
	case TransportHTTP:
		if err := c.HTTP.validate(); err != nil {
			return err
		}
	case "":
		return errors.New("--transport must not be empty")
	default:
		return fmt.Errorf("unsupported --transport %q (supported: %s, %s)", c.Transport, TransportStdio, TransportHTTP)
	}

	if c.Policy.ReloadInterval < 0 {
		return errors.New("--policy-reload-interval must not be negative")
	}
	if c.Policy.File != "" && (c.Transport != TransportHTTP || !c.HTTP.Authenticated()) {
		return fmt.Errorf("--policy needs to know who is calling: use --transport http with --oidc-issuer-url or $%s", AuthTokenEnv)
	}
	if c.Impersonation.Enabled && (c.Transport != TransportHTTP || !c.HTTP.OIDC.Enabled()) {
		return errors.New("--impersonate requires --transport http and --oidc-issuer-url (each caller needs a real identity)")
	}
	return nil
}

func (h *HTTPConfig) validate() error {
	host, _, err := net.SplitHostPort(h.Addr)
	if err != nil {
		return fmt.Errorf("invalid --addr %q: %w", h.Addr, err)
	}
	if !strings.HasPrefix(h.Path, "/") {
		return fmt.Errorf("--path must start with '/', got %q", h.Path)
	}
	if h.Path == "/healthz" {
		return errors.New("--path must not be /healthz (reserved for the health check)")
	}
	if h.SessionTimeout < 0 {
		return errors.New("--session-timeout must not be negative")
	}
	if err := h.validateOIDC(); err != nil {
		return err
	}
	if !h.Authenticated() && !h.AllowUnauthenticated && !IsLoopback(host) {
		return fmt.Errorf("refusing to listen on non-loopback address %q without authentication: "+
			"set $%s or --oidc-issuer-url, or pass --insecure-allow-unauthenticated if a proxy in front of the server authenticates clients",
			h.Addr, AuthTokenEnv)
	}
	return nil
}

func (h *HTTPConfig) validateOIDC() error {
	o := h.OIDC
	if !o.Enabled() {
		if o.Audience != "" {
			return errors.New("--oidc-audience requires --oidc-issuer-url")
		}
		if h.PublicURL != "" {
			return errors.New("--public-url requires --oidc-issuer-url (it advertises the OAuth authorization server)")
		}
		if len(h.OAuthScopes) > 0 {
			return errors.New("--oauth-scopes requires --oidc-issuer-url and --public-url")
		}
		return nil
	}
	if h.AuthToken != "" {
		return fmt.Errorf("choose one authentication method: unset $%s or drop --oidc-issuer-url", AuthTokenEnv)
	}
	if o.Audience == "" {
		return errors.New("--oidc-audience is required with --oidc-issuer-url")
	}
	if o.UsernameClaim == "" {
		return errors.New("--oidc-username-claim must not be empty")
	}
	if err := checkURL("--oidc-issuer-url", o.IssuerURL); err != nil {
		return err
	}
	if h.PublicURL != "" {
		if err := checkURL("--public-url", h.PublicURL); err != nil {
			return err
		}
	} else if len(h.OAuthScopes) > 0 {
		return errors.New("--oauth-scopes requires --public-url (scopes are advertised in its OAuth metadata)")
	}
	return nil
}

// checkURL requires an absolute https URL, or http to a loopback host (for a
// local identity provider during development).
func checkURL(flagName, raw string) error {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return fmt.Errorf("%s must be an absolute URL, got %q", flagName, raw)
	}
	switch {
	case u.Scheme == "https":
		return nil
	case u.Scheme == "http" && IsLoopback(u.Hostname()):
		return nil
	default:
		return fmt.Errorf("%s must use https (http is only allowed for localhost), got %q", flagName, raw)
	}
}

// IsLoopback reports whether host (as it appears in a listen address) only
// accepts connections from the local machine. An empty host means "all
// interfaces" and is therefore not loopback.
func IsLoopback(host string) bool {
	if host == "localhost" {
		return true
	}
	ip, err := netip.ParseAddr(host)
	return err == nil && ip.IsLoopback()
}
