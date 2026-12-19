package authz

import (
	"strings"
	"testing"
)

func examplePolicy(t *testing.T) *Policy {
	t.Helper()
	p, err := LoadPolicy("../../examples/policy.yaml")
	if err != nil {
		t.Fatalf("load example policy: %v", err)
	}
	return p
}

func TestAuthorize(t *testing.T) {
	p := examplePolicy(t)

	alice := Identity{User: "alice@example.com", Groups: []string{"engineering"}}
	bob := Identity{User: "bob@example.com", Groups: []string{"sre-oncall"}}
	carol := Identity{User: "carol@example.com", Groups: []string{"payments-oncall"}}
	dave := Identity{User: "dave@example.com", Groups: []string{"engineering", "payments-oncall"}}
	lead := Identity{User: "platform-lead@example.com"}
	nobody := Identity{User: "eve@example.com", Groups: []string{"marketing"}}

	tests := []struct {
		name     string
		id       Identity
		tool     string
		args     string
		defNS    string
		cluster  bool
		wantRole string // empty = denied
		wantWhy  string // substring of the denial reason
	}{
		{name: "viewer reads logs", id: alice, tool: "get_pod_logs", args: `{"namespace":"payments","name":"web"}`, wantRole: "viewer"},
		{name: "viewer glob list_*", id: alice, tool: "list_events", args: `{"allNamespaces":true}`, wantRole: "viewer"},
		{name: "viewer cannot delete", id: alice, tool: "delete_pod", args: `{"namespace":"payments","name":"web"}`, wantWhy: `no role grants tool "delete_pod"`},
		{name: "unbound user", id: nobody, tool: "list_pods", wantWhy: "no role is bound"},

		{name: "responder deletes in app ns", id: bob, tool: "delete_pod", args: `{"namespace":"payments","name":"web"}`, wantRole: "responder"},
		{name: "responder denied kube-system", id: bob, tool: "delete_pod", args: `{"namespace":"kube-system","name":"x"}`, wantWhy: `namespace "kube-system" is denied`},
		{name: "responder denied glob kube-public", id: bob, tool: "list_pods", args: `{"namespace":"kube-public"}`, wantWhy: "is denied"},
		{name: "default namespace is checked", id: bob, tool: "list_pods", args: `{}`, defNS: "kube-system", wantWhy: `namespace "kube-system" is denied`},
		{name: "responder no allNamespaces", id: bob, tool: "list_pods", args: `{"allNamespaces":true}`, wantWhy: "allNamespaces=true is not permitted"},
		{name: "cluster-scoped skips ns rules", id: bob, tool: "list_nodes", args: `{}`, defNS: "kube-system", cluster: true, wantRole: "responder"},
		{name: "responder cannot scale", id: bob, tool: "scale_deployment", args: `{"namespace":"payments","name":"web","replicas":2}`, wantWhy: `no role grants tool "scale_deployment"`},

		{name: "payments scale ok", id: carol, tool: "scale_deployment", args: `{"namespace":"payments-eu","name":"web","replicas":20}`, wantRole: "payments-oncall"},
		{name: "payments over max", id: carol, tool: "scale_deployment", args: `{"namespace":"payments","name":"web","replicas":21}`, wantWhy: "replicas 21 exceeds the limit of 20"},
		{name: "payments outside allowlist", id: carol, tool: "delete_pod", args: `{"namespace":"checkout","name":"web"}`, wantWhy: "not in the allowed namespaces"},

		// A user with two roles: viewer allows reading checkout even though
		// payments-oncall's allowlist doesn't. Guardrails are per role.
		{name: "multi-role falls through", id: dave, tool: "get_pod_logs", args: `{"namespace":"checkout","name":"web"}`, wantRole: "viewer"},
		{name: "multi-role guardrail reason", id: dave, tool: "delete_pod", args: `{"namespace":"checkout","name":"web"}`, wantWhy: `role "payments-oncall": namespace "checkout" is not in the allowed namespaces`},

		{name: "user binding", id: lead, tool: "scale_deployment", args: `{"namespace":"kube-system","name":"coredns","replicas":3}`, wantRole: "break-glass"},
		{name: "user binding cap", id: lead, tool: "scale_deployment", args: `{"name":"x","replicas":51}`, wantWhy: "exceeds the limit of 50"},

		// Argument smuggling attempts must fail closed.
		{name: "case-variant key", id: bob, tool: "delete_pod", args: `{"Namespace":"kube-system","name":"x"}`, wantWhy: "ambiguous key"},
		{name: "duplicate key", id: bob, tool: "delete_pod", args: `{"namespace":"payments","namespace":"kube-system","name":"x"}`, wantWhy: "duplicate key"},
		{name: "case-duplicate key", id: bob, tool: "delete_pod", args: `{"namespace":"payments","NAMESPACE":"kube-system"}`, wantWhy: "duplicate key"},
		{name: "wrong type", id: carol, tool: "scale_deployment", args: `{"namespace":"payments","name":"web","replicas":"99"}`, wantWhy: "replicas"},
		{name: "not an object", id: bob, tool: "list_pods", args: `[1]`, wantWhy: "JSON object"},
		{name: "trailing data", id: bob, tool: "list_pods", args: `{"namespace":"payments"}{"namespace":"kube-system"}`, wantWhy: "trailing data"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d := p.Authorize(tt.id, Request{
				Tool:             tt.tool,
				Arguments:        []byte(tt.args),
				DefaultNamespace: valueOr(tt.defNS, "default"),
				ClusterScoped:    tt.cluster,
			})
			if tt.wantRole != "" {
				if !d.Allowed || d.Role != tt.wantRole {
					t.Fatalf("got %+v, want allowed by role %q", d, tt.wantRole)
				}
				return
			}
			if d.Allowed {
				t.Fatalf("got allowed by %q, want denied (%s)", d.Role, tt.wantWhy)
			}
			if !strings.Contains(d.Reason, tt.wantWhy) {
				t.Fatalf("reason = %q, want containing %q", d.Reason, tt.wantWhy)
			}
		})
	}
}

func TestCanSeeTool(t *testing.T) {
	p := examplePolicy(t)
	alice := Identity{User: "alice@example.com", Groups: []string{"engineering"}}
	if !p.CanSeeTool(alice, "list_pods") || !p.CanSeeTool(alice, "get_pod_logs") {
		t.Error("viewer should see read tools")
	}
	if p.CanSeeTool(alice, "delete_pod") {
		t.Error("viewer should not see delete_pod")
	}
	if p.CanSeeTool(Identity{User: "x"}, "list_pods") {
		t.Error("unbound user should see nothing")
	}
}

func TestParsePolicyErrors(t *testing.T) {
	tests := []struct {
		name, doc, want string
	}{
		{"wrong version", "version: 2\nroles: {}\n", "unsupported version 2"},
		{"unknown field", "version: 1\nroles:\n  r:\n    tools: [x]\n    guardrails: {denyNamespace: [a]}\n", "unknown field"},
		{"unknown role", "version: 1\nroles:\n  r: {tools: [x]}\nbindings:\n  - {role: nope, groups: [g]}\n", `unknown role "nope"`},
		{"empty tools", "version: 1\nroles:\n  r: {tools: []}\n", "tools must not be empty"},
		{"bad tool glob", "version: 1\nroles:\n  r: {tools: [\"list_[\"]}\n", "tool pattern"},
		{"bad ns glob", "version: 1\nroles:\n  r: {tools: [x], guardrails: {denyNamespaces: [\"[\"]}}\n", "namespace pattern"},
		{"negative max", "version: 1\nroles:\n  r: {tools: [x], guardrails: {maxReplicas: -1}}\n", "maxReplicas"},
		{"empty binding", "version: 1\nroles:\n  r: {tools: [x]}\nbindings:\n  - {role: r}\n", "at least one group or user"},
		{"blank subject", "version: 1\nroles:\n  r: {tools: [x]}\nbindings:\n  - {role: r, users: [\" \"]}\n", "empty group or user"},
		{"not yaml", "version: [", "parse"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := ParsePolicy([]byte(tt.doc))
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("err = %v, want containing %q", err, tt.want)
			}
		})
	}
}

func TestLint(t *testing.T) {
	p, err := ParsePolicy([]byte("version: 1\nroles:\n  r: {tools: [list_*, delete_pods]}\n"))
	if err != nil {
		t.Fatal(err)
	}
	w := p.Lint([]string{"list_pods", "delete_pod"})
	if len(w) != 1 || !strings.Contains(w[0], `"delete_pods"`) {
		t.Fatalf("lint = %v, want one warning about delete_pods", w)
	}
}

func valueOr(s, def string) string {
	if s == "" {
		return def
	}
	return s
}
