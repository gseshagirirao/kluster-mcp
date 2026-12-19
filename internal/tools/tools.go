// Package tools implements the MCP tools exposed by the server for
// troubleshooting Kubernetes clusters.
package tools

import (
	"fmt"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/duration"
	"k8s.io/client-go/kubernetes"
)

const (
	defaultListLimit = 500
	maxListLimit     = 5000
)

// Options configures which tools are registered and how they behave.
type Options struct {
	// ReadOnly, when true, prevents registration of any tool that mutates
	// cluster state. Mutating tools are not merely rejected at call time;
	// they are never advertised to the client.
	ReadOnly bool
	// DefaultNamespace is used when a tool call omits the namespace.
	DefaultNamespace string
}

// toolset holds the dependencies shared by every tool handler.
type toolset struct {
	client           kubernetes.Interface
	defaultNamespace string
	now              func() time.Time
}

// Register adds all Kubernetes tools to server and returns the names of the
// tools it registered. Mutating tools are skipped when opts.ReadOnly is set.
func Register(server *mcp.Server, client kubernetes.Interface, opts Options) []string {
	ns := opts.DefaultNamespace
	if ns == "" {
		ns = metav1.NamespaceDefault
	}
	t := &toolset{client: client, defaultNamespace: ns, now: time.Now}

	r := &registrar{server: server}
	t.registerReadTools(r)
	if !opts.ReadOnly {
		t.registerWriteTools(r)
	}
	return r.names
}

// clusterScoped lists tools that don't operate on a namespace. Authorization
// guardrails on namespaces don't apply to them.
var clusterScoped = map[string]bool{
	"list_namespaces": true,
	"list_nodes":      true,
}

// IsClusterScoped reports whether the named tool is cluster-scoped (takes no
// namespace). Every other tool is namespaced and accepts a "namespace"
// argument; list tools also accept "allNamespaces".
func IsClusterScoped(tool string) bool { return clusterScoped[tool] }

// registrar records the names of tools as they are added to the server.
type registrar struct {
	server *mcp.Server
	names  []string
}

func addTool[In any](r *registrar, tool *mcp.Tool, h mcp.ToolHandlerFor[In, any]) {
	mcp.AddTool(r.server, tool, h)
	r.names = append(r.names, tool.Name)
}

// namespace returns ns, or the toolset default when ns is empty.
func (t *toolset) namespace(ns string) string {
	if ns == "" {
		return t.defaultNamespace
	}
	return ns
}

// age renders the time since ts in kubectl's compact style (e.g. "3d4h").
func (t *toolset) age(ts metav1.Time) string {
	if ts.IsZero() {
		return "<unknown>"
	}
	return duration.HumanDuration(t.now().Sub(ts.Time))
}

// clampLimit applies the default and maximum to a caller-supplied list limit.
func clampLimit(n int64) int64 {
	switch {
	case n <= 0:
		return defaultListLimit
	case n > maxListLimit:
		return maxListLimit
	default:
		return n
	}
}

// textResult wraps plain text in a CallToolResult.
func textResult(text string) *mcp.CallToolResult {
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: text}}}
}

// table is a small helper for building kubectl-style aligned output.
type table struct {
	sb strings.Builder
	tw *tabwriter.Writer
}

func newTable(headers ...string) *table {
	t := &table{}
	t.tw = tabwriter.NewWriter(&t.sb, 0, 0, 3, ' ', 0)
	t.row(headers...)
	return t
}

func (t *table) row(cols ...string) {
	fmt.Fprintln(t.tw, strings.Join(cols, "\t"))
}

func (t *table) String() string {
	_ = t.tw.Flush() // writes to a strings.Builder, which never fails
	return t.sb.String()
}

// continueNote returns a hint when a list response was truncated.
func continueNote(meta metav1.ListMeta, limit int64) string {
	if meta.Continue == "" {
		return ""
	}
	return fmt.Sprintf("\n(results truncated at %d items; narrow the query with a namespace or selector)\n", limit)
}

func ptr[T any](v T) *T { return &v }
