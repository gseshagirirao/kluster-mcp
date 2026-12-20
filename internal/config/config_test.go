package config

import (
	"io"
	"strings"
	"testing"
)

func env(token string) func(string) string {
	return func(k string) string {
		if k == AuthTokenEnv {
			return token
		}
		return ""
	}
}

func TestParseHTTP(t *testing.T) {
	tests := []struct {
		name    string
		args    []string
		token   string
		wantErr string
	}{
		{name: "stdio default", args: nil},
		{name: "http loopback no token", args: []string{"--transport", "http"}},
		{name: "http localhost no token", args: []string{"--transport", "http", "--addr", "localhost:9000"}},
		{name: "http ipv6 loopback", args: []string{"--transport", "http", "--addr", "[::1]:9000"}},
		{name: "http all interfaces with token", args: []string{"--transport", "http", "--addr", ":8080"}, token: "t"},
		{name: "http all interfaces no token", args: []string{"--transport", "http", "--addr", ":8080"}, wantErr: "refusing to listen"},
		{name: "http public ip no token", args: []string{"--transport", "http", "--addr", "0.0.0.0:8080"}, wantErr: "refusing to listen"},
		{name: "http insecure override", args: []string{"--transport", "http", "--addr", ":8080", "--insecure-allow-unauthenticated"}},
		{name: "bad addr", args: []string{"--transport", "http", "--addr", "nope"}, wantErr: "invalid --addr"},
		{name: "bad path", args: []string{"--transport", "http", "--path", "mcp"}, wantErr: "must start with '/'"},
		{name: "reserved path", args: []string{"--transport", "http", "--path", "/healthz"}, wantErr: "reserved"},
		{name: "unknown transport", args: []string{"--transport", "sse"}, wantErr: "unsupported --transport"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg, err := parse("test", tt.args, io.Discard, env(tt.token))
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("err = %v, want containing %q", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if cfg.HTTP.AuthToken != tt.token {
				t.Errorf("AuthToken = %q, want %q", cfg.HTTP.AuthToken, tt.token)
			}
		})
	}
}

func TestParseAccessControl(t *testing.T) {
	oidc := []string{"--transport", "http", "--oidc-issuer-url", "https://idp.example.com", "--oidc-audience", "kluster-mcp"}
	with := func(base []string, extra ...string) []string { return append(append([]string{}, base...), extra...) }

	tests := []struct {
		name    string
		args    []string
		token   string
		wantErr string
	}{
		{name: "oidc", args: oidc},
		{name: "oidc on all interfaces needs no token", args: with(oidc, "--addr", ":8080")},
		{name: "oidc + policy + impersonate", args: with(oidc, "--policy", "p.yaml", "--impersonate", "--public-url", "https://mcp.example.com/mcp")},
		{name: "oauth scopes", args: with(oidc, "--public-url", "https://mcp.example.com/mcp", "--oauth-scopes", "api://a/mcp.access,offline_access")},
		{name: "oidc localhost http issuer", args: []string{"--transport", "http", "--oidc-issuer-url", "http://127.0.0.1:5556/dex", "--oidc-audience", "a"}},
		{name: "token + policy", args: []string{"--transport", "http", "--policy", "p.yaml"}, token: "t"},
		{name: "validate-policy skips transport checks", args: []string{"--validate-policy", "--policy", "p.yaml", "--transport", "nope"}},

		{name: "oidc needs audience", args: []string{"--transport", "http", "--oidc-issuer-url", "https://idp.example.com"}, wantErr: "--oidc-audience is required"},
		{name: "audience needs issuer", args: []string{"--transport", "http", "--oidc-audience", "a"}, wantErr: "requires --oidc-issuer-url"},
		{name: "oidc and token conflict", args: oidc, token: "t", wantErr: "choose one authentication method"},
		{name: "plain http issuer", args: []string{"--transport", "http", "--oidc-issuer-url", "http://idp.example.com", "--oidc-audience", "a"}, wantErr: "must use https"},
		{name: "relative issuer", args: []string{"--transport", "http", "--oidc-issuer-url", "idp", "--oidc-audience", "a"}, wantErr: "absolute URL"},
		{name: "empty username claim", args: with(oidc, "--oidc-username-claim", ""), wantErr: "username-claim"},
		{name: "public-url needs oidc", args: []string{"--transport", "http", "--public-url", "https://x/mcp"}, token: "t", wantErr: "--public-url requires"},
		{name: "oauth scopes need public-url", args: with(oidc, "--oauth-scopes", "api://a/mcp.access"), wantErr: "--oauth-scopes requires --public-url"},
		{name: "oauth scopes need oidc", args: []string{"--transport", "http", "--oauth-scopes", "s"}, token: "t", wantErr: "--oauth-scopes requires"},
		{name: "oidc on stdio", args: []string{"--oidc-issuer-url", "https://idp.example.com", "--oidc-audience", "a"}, wantErr: "only apply to --transport http"},
		{name: "policy on stdio", args: []string{"--policy", "p.yaml"}, wantErr: "--policy needs to know who is calling"},
		{name: "policy without auth", args: []string{"--transport", "http", "--policy", "p.yaml"}, wantErr: "--policy needs to know who is calling"},
		{name: "impersonate with token", args: []string{"--transport", "http", "--impersonate"}, token: "t", wantErr: "--impersonate requires"},
		{name: "impersonate on stdio", args: []string{"--impersonate"}, wantErr: "--impersonate requires"},
		{name: "validate-policy needs file", args: []string{"--validate-policy"}, wantErr: "requires --policy"},
		{name: "negative reload", args: with(oidc, "--policy", "p.yaml", "--policy-reload-interval", "-1s"), wantErr: "must not be negative"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := parse("test", tt.args, io.Discard, env(tt.token))
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("err = %v, want containing %q", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
		})
	}
}
