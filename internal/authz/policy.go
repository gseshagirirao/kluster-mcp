package authz

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path"
	"slices"
	"strings"

	"sigs.k8s.io/yaml"
)

// PolicyVersion is the only policy file version this server understands.
const PolicyVersion = 1

// Policy decides which MCP tools a caller may use. Anything not explicitly
// granted is denied. See docs/authorization-policy.md for the file format.
type Policy struct {
	Version  int             `json:"version"`
	Roles    map[string]Role `json:"roles"`
	Bindings []Binding       `json:"bindings"`
}

// Role is a named set of tools plus the guardrails that apply when a call is
// granted through this role.
type Role struct {
	Description string `json:"description,omitempty"`
	// Tools are tool names or glob patterns (path.Match syntax), e.g. "list_*".
	Tools      []string   `json:"tools"`
	Guardrails Guardrails `json:"guardrails,omitempty"`
}

// Guardrails restrict the arguments of calls granted through a role. They are
// checked by the MCP server before the call reaches Kubernetes, in addition
// to (never instead of) Kubernetes RBAC.
type Guardrails struct {
	// AllowNamespaces, if non-empty, limits namespaced tools to namespaces
	// matching one of these glob patterns. Setting it also forbids
	// allNamespaces=true.
	AllowNamespaces []string `json:"allowNamespaces,omitempty"`
	// DenyNamespaces forbids namespaces matching any of these glob patterns.
	// Setting it also forbids allNamespaces=true, since an all-namespaces
	// list would include denied namespaces.
	DenyNamespaces []string `json:"denyNamespaces,omitempty"`
	// DenyAllNamespaces forbids allNamespaces=true on list tools.
	DenyAllNamespaces bool `json:"denyAllNamespaces,omitempty"`
	// MaxReplicas caps the replicas argument (scale_deployment).
	MaxReplicas *int32 `json:"maxReplicas,omitempty"`
}

// Binding grants a role to groups and/or individual users.
type Binding struct {
	Role   string   `json:"role"`
	Groups []string `json:"groups,omitempty"`
	Users  []string `json:"users,omitempty"`
}

// Request describes one tool call to authorize.
type Request struct {
	// Tool is the MCP tool name.
	Tool string
	// Arguments are the raw JSON arguments of the call.
	Arguments json.RawMessage
	// DefaultNamespace is the namespace the tool uses when the call omits one.
	// Guardrails are checked against the namespace the tool will really use.
	DefaultNamespace string
	// ClusterScoped is true for tools that don't operate on a namespace
	// (list_nodes, list_namespaces); namespace guardrails don't apply.
	ClusterScoped bool
}

// Decision is the outcome of an authorization check.
type Decision struct {
	Allowed bool
	// Role is the role that granted the call (empty when denied).
	Role string
	// Reason explains a denial (empty when allowed).
	Reason string
}

// LoadPolicy reads and validates a policy file.
func LoadPolicy(file string) (*Policy, error) {
	b, err := os.ReadFile(file)
	if err != nil {
		return nil, fmt.Errorf("read policy: %w", err)
	}
	p, err := ParsePolicy(b)
	if err != nil {
		return nil, fmt.Errorf("policy %s: %w", file, err)
	}
	return p, nil
}

// ParsePolicy parses and validates a policy document (YAML or JSON).
// Unknown fields are an error, so a typo such as "denyNamespace" fails loudly
// instead of silently granting more than intended.
func ParsePolicy(data []byte) (*Policy, error) {
	var p Policy
	if err := yaml.UnmarshalStrict(data, &p); err != nil {
		return nil, fmt.Errorf("parse: %w", err)
	}
	if err := p.validate(); err != nil {
		return nil, err
	}
	return &p, nil
}

func (p *Policy) validate() error {
	if p.Version != PolicyVersion {
		return fmt.Errorf("unsupported version %d (want %d)", p.Version, PolicyVersion)
	}
	var errs []error
	for name, r := range p.Roles {
		if name == "" {
			errs = append(errs, errors.New("role with empty name"))
		}
		if len(r.Tools) == 0 {
			errs = append(errs, fmt.Errorf("role %q: tools must not be empty", name))
		}
		for _, pat := range r.Tools {
			if err := checkPattern(pat); err != nil {
				errs = append(errs, fmt.Errorf("role %q: tool pattern: %w", name, err))
			}
		}
		g := r.Guardrails
		for _, pat := range slices.Concat(g.AllowNamespaces, g.DenyNamespaces) {
			if err := checkPattern(pat); err != nil {
				errs = append(errs, fmt.Errorf("role %q: namespace pattern: %w", name, err))
			}
		}
		if g.MaxReplicas != nil && *g.MaxReplicas < 0 {
			errs = append(errs, fmt.Errorf("role %q: maxReplicas must be >= 0", name))
		}
	}
	for i, b := range p.Bindings {
		if _, ok := p.Roles[b.Role]; !ok {
			errs = append(errs, fmt.Errorf("binding %d: unknown role %q", i, b.Role))
		}
		if len(b.Groups) == 0 && len(b.Users) == 0 {
			errs = append(errs, fmt.Errorf("binding %d (role %q): needs at least one group or user", i, b.Role))
		}
		for _, s := range slices.Concat(b.Groups, b.Users) {
			if strings.TrimSpace(s) == "" {
				errs = append(errs, fmt.Errorf("binding %d (role %q): empty group or user", i, b.Role))
			}
		}
	}
	return errors.Join(errs...)
}

func checkPattern(pat string) error {
	if pat == "" {
		return errors.New("empty pattern")
	}
	if _, err := path.Match(pat, ""); err != nil {
		return fmt.Errorf("%q: %w", pat, err)
	}
	return nil
}

// Lint returns warnings for tool patterns that match none of the known tools,
// which usually means a typo. It does not fail validation, because a policy
// may legitimately mention tools that are hidden by --readonly.
func (p *Policy) Lint(knownTools []string) []string {
	var warnings []string
	for _, name := range sortedKeys(p.Roles) {
		for _, pat := range p.Roles[name].Tools {
			if !slices.ContainsFunc(knownTools, func(t string) bool { return match(pat, t) }) {
				warnings = append(warnings, fmt.Sprintf("role %q: tool pattern %q matches no registered tool", name, pat))
			}
		}
	}
	return warnings
}

// CanSeeTool reports whether any of id's roles grants tool, ignoring
// guardrails. It decides what tools/list shows the caller.
func (p *Policy) CanSeeTool(id Identity, tool string) bool {
	for _, rb := range p.rolesFor(id) {
		if matchAny(rb.role.Tools, tool) {
			return true
		}
	}
	return false
}

// Authorize decides whether id may make the tool call described by req. The
// call is allowed if any one of the caller's roles grants the tool and that
// same role's guardrails accept the arguments. Guardrails of different roles
// are never mixed.
func (p *Policy) Authorize(id Identity, req Request) Decision {
	roles := p.rolesFor(id)
	if len(roles) == 0 {
		return Decision{Reason: "no role is bound to this user or their groups"}
	}

	var args callArgs
	argsErr := args.parse(req.Arguments)

	reason := fmt.Sprintf("no role grants tool %q", req.Tool)
	for _, rb := range roles {
		if !matchAny(rb.role.Tools, req.Tool) {
			continue
		}
		if argsErr != nil {
			// Fail closed: arguments we can't read unambiguously can't be
			// checked against guardrails.
			return Decision{Reason: argsErr.Error()}
		}
		why := rb.role.Guardrails.violation(args, req)
		if why == "" {
			return Decision{Allowed: true, Role: rb.name}
		}
		reason = fmt.Sprintf("role %q: %s", rb.name, why)
	}
	return Decision{Reason: reason}
}

type namedRole struct {
	name string
	role Role
}

// rolesFor returns the roles bound to id, in a deterministic order.
func (p *Policy) rolesFor(id Identity) []namedRole {
	var out []namedRole
	seen := map[string]bool{}
	for _, b := range p.Bindings {
		if seen[b.Role] {
			continue
		}
		if slices.Contains(b.Users, id.User) ||
			slices.ContainsFunc(b.Groups, func(g string) bool { return slices.Contains(id.Groups, g) }) {
			seen[b.Role] = true
			out = append(out, namedRole{b.Role, p.Roles[b.Role]})
		}
	}
	return out
}

func (g Guardrails) violation(a callArgs, req Request) string {
	if g.MaxReplicas != nil && a.Replicas != nil && *a.Replicas > *g.MaxReplicas {
		return fmt.Sprintf("replicas %d exceeds the limit of %d", *a.Replicas, *g.MaxReplicas)
	}
	if req.ClusterScoped {
		return ""
	}
	if a.AllNamespaces {
		if g.DenyAllNamespaces || len(g.AllowNamespaces) > 0 || len(g.DenyNamespaces) > 0 {
			return "allNamespaces=true is not permitted; specify a namespace"
		}
		return ""
	}
	ns := a.Namespace
	if ns == "" {
		ns = req.DefaultNamespace
	}
	if matchAny(g.DenyNamespaces, ns) {
		return fmt.Sprintf("namespace %q is denied", ns)
	}
	if len(g.AllowNamespaces) > 0 && !matchAny(g.AllowNamespaces, ns) {
		return fmt.Sprintf("namespace %q is not in the allowed namespaces", ns)
	}
	return ""
}

// callArgs are the tool arguments that guardrails inspect.
type callArgs struct {
	Namespace     string
	AllNamespaces bool
	Replicas      *int32
}

// guardedArgs are the argument names guardrails depend on.
var guardedArgs = []string{"namespace", "allNamespaces", "replicas"}

// parse reads the guarded arguments from raw JSON. It rejects input that a
// JSON decoder could read differently from how we read it: duplicate keys,
// and keys that differ from a guarded name only by case (encoding/json
// matches field names case-insensitively, so {"Namespace": "kube-system"}
// would otherwise slip past a check on "namespace").
func (a *callArgs) parse(raw json.RawMessage) error {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || bytes.Equal(raw, []byte("null")) {
		return nil
	}
	fields, err := objectFields(raw)
	if err != nil {
		return fmt.Errorf("arguments: %w", err)
	}
	for key, val := range fields {
		for _, name := range guardedArgs {
			if !strings.EqualFold(key, name) {
				continue
			}
			if key != name {
				return fmt.Errorf("arguments: ambiguous key %q (did you mean %q?)", key, name)
			}
			var dst any
			switch name {
			case "namespace":
				dst = &a.Namespace
			case "allNamespaces":
				dst = &a.AllNamespaces
			case "replicas":
				dst = &a.Replicas
			}
			if err := json.Unmarshal(val, dst); err != nil {
				return fmt.Errorf("arguments: %s: %w", name, err)
			}
		}
	}
	return nil
}

// objectFields decodes the top level of a JSON object, rejecting duplicate
// keys (compared case-insensitively).
func objectFields(raw []byte) (map[string]json.RawMessage, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	tok, err := dec.Token()
	if err != nil {
		return nil, err
	}
	if d, ok := tok.(json.Delim); !ok || d != '{' {
		return nil, errors.New("must be a JSON object")
	}
	fields := map[string]json.RawMessage{}
	seen := map[string]bool{}
	for dec.More() {
		tok, err := dec.Token()
		if err != nil {
			return nil, err
		}
		key, _ := tok.(string)
		lk := strings.ToLower(key)
		if seen[lk] {
			return nil, fmt.Errorf("duplicate key %q", key)
		}
		seen[lk] = true
		var val json.RawMessage
		if err := dec.Decode(&val); err != nil {
			return nil, err
		}
		fields[key] = val
	}
	if _, err := dec.Token(); err != nil { // closing '}'
		return nil, err
	}
	if dec.More() {
		return nil, errors.New("trailing data after JSON object")
	}
	return fields, nil
}

func match(pattern, s string) bool {
	ok, _ := path.Match(pattern, s) // patterns are validated at load time
	return ok
}

func matchAny(patterns []string, s string) bool {
	return slices.ContainsFunc(patterns, func(p string) bool { return match(p, s) })
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}
