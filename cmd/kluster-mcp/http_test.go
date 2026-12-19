package main

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"

	"github.com/gseshagirirao/kluster-mcp/internal/config"
	"github.com/gseshagirirao/kluster-mcp/internal/tools"
)

const testToken = "s3cret-token"

func newTestHTTPServer(t *testing.T, cfg config.HTTPConfig) *httptest.Server {
	t.Helper()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	server := mcp.NewServer(&mcp.Implementation{Name: "test", Version: "v0"}, nil)
	cs := fake.NewClientset(&corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "web-1", Namespace: "default"},
		Status:     corev1.PodStatus{Phase: corev1.PodRunning},
	})
	tools.Register(server, cs, tools.Options{ReadOnly: true, DefaultNamespace: "default"})

	authn, err := newAuthenticator(context.Background(), cfg, logger)
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(newHTTPHandler(server, cfg, authn, logger))
	t.Cleanup(ts.Close)
	return ts
}

type bearerTransport struct{ token string }

func (b bearerTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+b.token)
	return http.DefaultTransport.RoundTrip(r)
}

func connect(t *testing.T, url, token string) (*mcp.ClientSession, error) {
	t.Helper()
	httpClient := http.DefaultClient
	if token != "" {
		httpClient = &http.Client{Transport: bearerTransport{token}}
	}
	client := mcp.NewClient(&mcp.Implementation{Name: "test-client", Version: "v0"}, nil)
	return client.Connect(context.Background(), &mcp.StreamableClientTransport{
		Endpoint:   url,
		HTTPClient: httpClient,
		MaxRetries: -1,
	}, nil)
}

func TestHTTPToolCall(t *testing.T) {
	for _, stateless := range []bool{false, true} {
		name := "stateful"
		if stateless {
			name = "stateless"
		}
		t.Run(name, func(t *testing.T) {
			ts := newTestHTTPServer(t, config.HTTPConfig{Path: "/mcp", AuthToken: testToken, Stateless: stateless})

			cs, err := connect(t, ts.URL+"/mcp", testToken)
			if err != nil {
				t.Fatalf("connect: %v", err)
			}
			defer cs.Close()

			res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{
				Name:      "list_pods",
				Arguments: map[string]any{"namespace": "default"},
			})
			if err != nil {
				t.Fatalf("call list_pods: %v", err)
			}
			if res.IsError {
				t.Fatalf("list_pods returned error result: %+v", res.Content)
			}
			text := res.Content[0].(*mcp.TextContent).Text
			if !strings.Contains(text, "web-1") {
				t.Errorf("list_pods output missing pod web-1:\n%s", text)
			}
		})
	}
}

func TestHTTPRejectsBadToken(t *testing.T) {
	ts := newTestHTTPServer(t, config.HTTPConfig{Path: "/mcp", AuthToken: testToken})

	for _, tok := range []string{"", "wrong"} {
		if cs, err := connect(t, ts.URL+"/mcp", tok); err == nil {
			cs.Close()
			t.Errorf("connect with token %q succeeded; want auth failure", tok)
		}
	}

	resp, err := http.Post(ts.URL+"/mcp", "application/json", strings.NewReader(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("unauthenticated POST status = %d, want 401", resp.StatusCode)
	}
}

func TestHTTPNoAuthConfigured(t *testing.T) {
	ts := newTestHTTPServer(t, config.HTTPConfig{Path: "/mcp"})
	cs, err := connect(t, ts.URL+"/mcp", "")
	if err != nil {
		t.Fatalf("connect without token when auth disabled: %v", err)
	}
	cs.Close()
}

func TestHealthzIsUnauthenticated(t *testing.T) {
	ts := newTestHTTPServer(t, config.HTTPConfig{Path: "/mcp", AuthToken: testToken})
	resp, err := http.Get(ts.URL + "/healthz")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK || strings.TrimSpace(string(body)) != "ok" {
		t.Errorf("GET /healthz = %d %q, want 200 \"ok\"", resp.StatusCode, body)
	}
}
