package main

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-jose/go-jose/v4"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/gseshagirirao/kluster-mcp/internal/config"
)

// This file tests the full enterprise path end to end:
//
//	MCP client --OIDC JWT--> HTTP auth --> policy middleware --> tool
//	  --> impersonating client-go --> (fake) Kubernetes API with its own RBAC

// --- fake OpenID Connect provider -----------------------------------------

type fakeIdP struct {
	*httptest.Server
	signer jose.Signer
}

func newFakeIdP(t *testing.T) *fakeIdP {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := jose.NewSigner(jose.SigningKey{Algorithm: jose.RS256, Key: key},
		(&jose.SignerOptions{}).WithHeader("kid", "k1"))
	if err != nil {
		t.Fatal(err)
	}
	idp := &fakeIdP{signer: signer}
	mux := http.NewServeMux()
	mux.HandleFunc("/.well-known/openid-configuration", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"issuer":                                idp.URL,
			"jwks_uri":                              idp.URL + "/jwks",
			"authorization_endpoint":                idp.URL + "/authorize",
			"token_endpoint":                        idp.URL + "/token",
			"id_token_signing_alg_values_supported": []string{"RS256"},
		})
	})
	mux.HandleFunc("/jwks", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(jose.JSONWebKeySet{Keys: []jose.JSONWebKey{
			{Key: key.Public(), KeyID: "k1", Algorithm: "RS256", Use: "sig"},
		}})
	})
	idp.Server = httptest.NewServer(mux)
	t.Cleanup(idp.Close)
	return idp
}

func (idp *fakeIdP) token(t *testing.T, email string, groups ...string) string {
	t.Helper()
	payload, _ := json.Marshal(map[string]any{
		"iss": idp.URL, "aud": "kluster-mcp", "sub": email,
		"email": email, "email_verified": true, "groups": groups,
		"iat": time.Now().Unix(), "exp": time.Now().Add(time.Hour).Unix(),
	})
	jws, err := idp.signer.Sign(payload)
	if err != nil {
		t.Fatal(err)
	}
	s, err := jws.CompactSerialize()
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// --- fake Kubernetes API server with its own RBAC ---------------------------

type apiCall struct {
	verb, namespace, user string
	groups                []string
}

type fakeKubeAPI struct {
	*httptest.Server
	mu    sync.Mutex
	calls []apiCall
}

// k8sAllows is the fake cluster's RBAC: only bob may delete, and only in
// payments. Everyone may read.
func k8sAllows(user, verb, ns string) bool {
	if verb == http.MethodGet {
		return true
	}
	return user == "oidc:bob@example.com" && ns == "payments"
}

func newFakeKubeAPI(t *testing.T) *fakeKubeAPI {
	t.Helper()
	f := &fakeKubeAPI{}
	f.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// /api/v1/namespaces/{ns}/pods[/{name}]
		parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
		ns := ""
		if len(parts) >= 4 && parts[2] == "namespaces" {
			ns = parts[3]
		}
		user := r.Header.Get("Impersonate-User")
		f.mu.Lock()
		f.calls = append(f.calls, apiCall{r.Method, ns, user, r.Header.Values("Impersonate-Group")})
		f.mu.Unlock()

		w.Header().Set("Content-Type", "application/json")
		if !k8sAllows(user, r.Method, ns) {
			w.WriteHeader(http.StatusForbidden)
			fmt.Fprintf(w, `{"kind":"Status","apiVersion":"v1","status":"Failure","reason":"Forbidden","code":403,`+
				`"message":"pods is forbidden: User \"%s\" cannot %s resource \"pods\" in namespace \"%s\""}`, user, strings.ToLower(r.Method), ns)
			return
		}
		switch r.Method {
		case http.MethodGet:
			fmt.Fprintf(w, `{"kind":"PodList","apiVersion":"v1","metadata":{},"items":[`+
				`{"metadata":{"name":"web-1","namespace":%q},"status":{"phase":"Running"}}]}`, ns)
		case http.MethodDelete:
			_, _ = w.Write([]byte(`{"kind":"Status","apiVersion":"v1","status":"Success"}`))
		}
	}))
	t.Cleanup(f.Close)
	return f
}

func (f *fakeKubeAPI) snapshot() []apiCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.calls)
}

// --- the test ----------------------------------------------------------------

func TestEnterpriseAuthzEndToEnd(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))

	idp := newFakeIdP(t)
	kubeAPI := newFakeKubeAPI(t)

	kubeconfig := filepath.Join(t.TempDir(), "kubeconfig")
	if err := os.WriteFile(kubeconfig, []byte(fmt.Sprintf(`apiVersion: v1
kind: Config
clusters: [{name: c, cluster: {server: %q}}]
users: [{name: sa, user: {token: service-account-token}}]
contexts: [{name: c, context: {cluster: c, user: sa, namespace: default}}]
current-context: c
`, kubeAPI.URL)), 0o600); err != nil {
		t.Fatal(err)
	}

	cfg := &config.Config{
		Kubeconfig: kubeconfig,
		Transport:  config.TransportHTTP,
		HTTP: config.HTTPConfig{
			Path:        "/mcp",
			PublicURL:   "https://mcp.example.com/mcp",
			OAuthScopes: []string{"api://kluster-mcp/mcp.access", "offline_access"},
			OIDC: config.OIDCConfig{
				IssuerURL: idp.URL, Audience: "kluster-mcp",
				UsernameClaim: "email", GroupsClaim: "groups",
			},
		},
		Policy:        config.PolicyConfig{File: "../../examples/policy.yaml"},
		Impersonation: config.ImpersonationConfig{Enabled: true, UserPrefix: "oidc:", GroupPrefix: "oidc:"},
	}

	a, err := newApp(ctx, cfg, logger)
	if err != nil {
		t.Fatalf("newApp: %v", err)
	}
	authn, err := newAuthenticator(ctx, cfg.HTTP, logger)
	if err != nil {
		t.Fatalf("newAuthenticator: %v", err)
	}
	srv := httptest.NewServer(newHTTPHandler(a.server, cfg.HTTP, authn, logger))
	t.Cleanup(srv.Close)

	session := func(email string, groups ...string) *mcp.ClientSession {
		t.Helper()
		cs, err := connect(t, srv.URL+"/mcp", idp.token(t, email, groups...))
		if err != nil {
			t.Fatalf("connect as %s: %v", email, err)
		}
		t.Cleanup(func() { cs.Close() })
		return cs
	}
	call := func(cs *mcp.ClientSession, tool string, args map[string]any) (string, bool) {
		t.Helper()
		res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: tool, Arguments: args})
		if err != nil {
			t.Fatalf("call %s: %v", tool, err)
		}
		return res.Content[0].(*mcp.TextContent).Text, res.IsError
	}

	alice := session("alice@example.com", "engineering")
	bob := session("bob@example.com", "sre-oncall")
	lead := session("platform-lead@example.com")

	t.Run("tools/list is filtered per user", func(t *testing.T) {
		res, err := alice.ListTools(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		var names []string
		for _, tl := range res.Tools {
			names = append(names, tl.Name)
		}
		if !slices.Contains(names, "list_pods") || slices.Contains(names, "delete_pod") {
			t.Fatalf("alice sees %v; want read tools only", names)
		}
	})

	t.Run("allowed read is impersonated", func(t *testing.T) {
		text, isErr := call(alice, "list_pods", map[string]any{"namespace": "payments"})
		if isErr || !strings.Contains(text, "web-1") {
			t.Fatalf("list_pods: isError=%v %s", isErr, text)
		}
		calls := kubeAPI.snapshot()
		last := calls[len(calls)-1]
		if last.user != "oidc:alice@example.com" || !slices.Equal(last.groups, []string{"oidc:engineering"}) {
			t.Fatalf("API saw %+v; want impersonated alice", last)
		}
	})

	t.Run("policy denial never reaches Kubernetes", func(t *testing.T) {
		before := len(kubeAPI.snapshot())
		text, isErr := call(alice, "delete_pod", map[string]any{"namespace": "payments", "name": "web-1"})
		if !isErr || !strings.Contains(text, "permission denied by MCP server policy") {
			t.Fatalf("alice delete_pod: isError=%v %s", isErr, text)
		}
		text, isErr = call(bob, "delete_pod", map[string]any{"namespace": "kube-system", "name": "coredns"})
		if !isErr || !strings.Contains(text, `namespace "kube-system" is denied`) {
			t.Fatalf("bob delete in kube-system: isError=%v %s", isErr, text)
		}
		if n := len(kubeAPI.snapshot()); n != before {
			t.Fatalf("denied calls reached the API server (%d new requests)", n-before)
		}
	})

	t.Run("both layers allow", func(t *testing.T) {
		text, isErr := call(bob, "delete_pod", map[string]any{"namespace": "payments", "name": "web-1"})
		if isErr || !strings.Contains(text, "deleted") {
			t.Fatalf("bob delete_pod: isError=%v %s", isErr, text)
		}
		calls := kubeAPI.snapshot()
		if last := calls[len(calls)-1]; last.verb != http.MethodDelete || last.user != "oidc:bob@example.com" {
			t.Fatalf("API saw %+v; want DELETE as bob", last)
		}
	})

	t.Run("Kubernetes RBAC has the final say", func(t *testing.T) {
		// break-glass may delete anywhere per the MCP policy, but the
		// cluster's RBAC doesn't let this user delete in checkout.
		text, isErr := call(lead, "delete_pod", map[string]any{"namespace": "checkout", "name": "web-1"})
		if !isErr || !strings.Contains(text, "forbidden") {
			t.Fatalf("lead delete in checkout: isError=%v %s", isErr, text)
		}
	})

	t.Run("unauthenticated is rejected with discovery hint", func(t *testing.T) {
		resp, err := http.Post(srv.URL+"/mcp", "application/json", strings.NewReader(`{}`))
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("status = %d, want 401", resp.StatusCode)
		}
		want := "https://mcp.example.com/.well-known/oauth-protected-resource/mcp"
		if h := resp.Header.Get("WWW-Authenticate"); !strings.Contains(h, want) {
			t.Fatalf("WWW-Authenticate = %q, want resource_metadata %s", h, want)
		}
		if _, err := connect(t, srv.URL+"/mcp", "not-a-jwt"); err == nil {
			t.Fatal("connect with a bad token succeeded")
		}
	})

	t.Run("protected resource metadata", func(t *testing.T) {
		resp, err := http.Get(srv.URL + "/.well-known/oauth-protected-resource/mcp")
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var md struct {
			Resource             string   `json:"resource"`
			AuthorizationServers []string `json:"authorization_servers"`
			ScopesSupported      []string `json:"scopes_supported"`
		}
		if err := json.NewDecoder(resp.Body).Decode(&md); err != nil {
			t.Fatal(err)
		}
		if md.Resource != "https://mcp.example.com/mcp" || !slices.Equal(md.AuthorizationServers, []string{idp.URL}) ||
			!slices.Equal(md.ScopesSupported, []string{"api://kluster-mcp/mcp.access", "offline_access"}) {
			t.Fatalf("metadata = %+v", md)
		}
	})
}
