package authz

import (
	"errors"
	"net/http"
	"strings"

	"k8s.io/client-go/transport"
)

// ErrNoIdentity is returned for a Kubernetes API call made without an
// authenticated caller in its context while impersonation is enabled.
var ErrNoIdentity = errors.New("refusing Kubernetes API call: no authenticated user to impersonate")

// ImpersonationConfig configures ImpersonatingTransport.
type ImpersonationConfig struct {
	// UserPrefix is prepended to the user name, e.g. "oidc:". It must match
	// the API server's --oidc-username-prefix so the same RoleBindings apply
	// to kubectl and to MCP access.
	UserPrefix string
	// GroupPrefix is prepended to every group, e.g. "oidc:". It must match the
	// API server's --oidc-groups-prefix. A prefix also stops an identity
	// provider group named "system:masters" from mapping onto the real one.
	GroupPrefix string
}

// ImpersonatingTransport returns a client-go transport wrapper that sends
// every Kubernetes API request as the user found in the request context (see
// WithIdentity), using Impersonate-User and Impersonate-Group headers.
//
// It fails closed: a request with no identity in its context is refused
// rather than sent with the server's own service-account permissions.
func ImpersonatingTransport(cfg ImpersonationConfig) func(http.RoundTripper) http.RoundTripper {
	return func(rt http.RoundTripper) http.RoundTripper {
		return roundTripFunc(func(req *http.Request) (*http.Response, error) {
			id, ok := IdentityFrom(req.Context())
			if !ok || id.User == "" {
				return nil, ErrNoIdentity
			}
			req = req.Clone(req.Context())
			// Drop any impersonation headers already present so nothing
			// upstream can widen the identity.
			for k := range req.Header {
				if strings.HasPrefix(http.CanonicalHeaderKey(k), "Impersonate-") {
					req.Header.Del(k)
				}
			}
			req.Header.Set(transport.ImpersonateUserHeader, cfg.UserPrefix+id.User)
			for _, g := range id.Groups {
				req.Header.Add(transport.ImpersonateGroupHeader, cfg.GroupPrefix+g)
			}
			return rt.RoundTrip(req)
		})
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
