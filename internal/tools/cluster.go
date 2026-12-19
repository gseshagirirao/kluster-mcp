package tools

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/fields"
)

// ListNamespacesInput is the input for the list_namespaces tool.
type ListNamespacesInput struct {
	LabelSelector string `json:"labelSelector,omitempty" jsonschema:"label selector to filter namespaces"`
}

func (t *toolset) listNamespaces(ctx context.Context, _ *mcp.CallToolRequest, in ListNamespacesInput) (*mcp.CallToolResult, any, error) {
	list, err := t.client.CoreV1().Namespaces().List(ctx, metav1.ListOptions{LabelSelector: in.LabelSelector})
	if err != nil {
		return nil, nil, fmt.Errorf("list namespaces: %w", err)
	}
	if len(list.Items) == 0 {
		return textResult("No namespaces found."), nil, nil
	}
	tbl := newTable("NAME", "STATUS", "AGE")
	for _, ns := range list.Items {
		tbl.row(ns.Name, string(ns.Status.Phase), t.age(ns.CreationTimestamp))
	}
	return textResult(tbl.String()), nil, nil
}

// ListNodesInput is the input for the list_nodes tool.
type ListNodesInput struct {
	LabelSelector string `json:"labelSelector,omitempty" jsonschema:"label selector to filter nodes, e.g. node-role.kubernetes.io/control-plane"`
}

func (t *toolset) listNodes(ctx context.Context, _ *mcp.CallToolRequest, in ListNodesInput) (*mcp.CallToolResult, any, error) {
	list, err := t.client.CoreV1().Nodes().List(ctx, metav1.ListOptions{LabelSelector: in.LabelSelector})
	if err != nil {
		return nil, nil, fmt.Errorf("list nodes: %w", err)
	}
	if len(list.Items) == 0 {
		return textResult("No nodes found."), nil, nil
	}
	tbl := newTable("NAME", "STATUS", "PROBLEMS", "AGE", "VERSION", "CPU", "MEMORY")
	for i := range list.Items {
		n := &list.Items[i]
		alloc := n.Status.Allocatable
		tbl.row(n.Name, nodeStatus(n), nodeProblems(n), t.age(n.CreationTimestamp),
			n.Status.NodeInfo.KubeletVersion,
			alloc.Cpu().String(), alloc.Memory().String(),
		)
	}
	return textResult(tbl.String()), nil, nil
}

func nodeStatus(n *corev1.Node) string {
	status := "Unknown"
	for _, c := range n.Status.Conditions {
		if c.Type != corev1.NodeReady {
			continue
		}
		if c.Status == corev1.ConditionTrue {
			status = "Ready"
		} else {
			status = "NotReady"
		}
	}
	if n.Spec.Unschedulable {
		status += ",SchedulingDisabled"
	}
	return status
}

// nodeProblems lists pressure/unavailability conditions that are currently true.
func nodeProblems(n *corev1.Node) string {
	var problems []string
	for _, c := range n.Status.Conditions {
		if c.Type != corev1.NodeReady && c.Status == corev1.ConditionTrue {
			problems = append(problems, string(c.Type))
		}
	}
	if len(problems) == 0 {
		return "<none>"
	}
	return strings.Join(problems, ",")
}

// ListEventsInput is the input for the list_events tool.
type ListEventsInput struct {
	Namespace     string `json:"namespace,omitempty" jsonschema:"namespace to list events in; defaults to the kubeconfig context namespace"`
	AllNamespaces bool   `json:"allNamespaces,omitempty" jsonschema:"list events across all namespaces (overrides namespace)"`
	WarningsOnly  bool   `json:"warningsOnly,omitempty" jsonschema:"only return events of type Warning"`
	ObjectKind    string `json:"objectKind,omitempty" jsonschema:"filter by involved object kind, e.g. Pod or Deployment"`
	ObjectName    string `json:"objectName,omitempty" jsonschema:"filter by involved object name"`
	Limit         int64  `json:"limit,omitempty" jsonschema:"maximum number of events to return (default 500, max 5000)"`
}

func (t *toolset) listEvents(ctx context.Context, _ *mcp.CallToolRequest, in ListEventsInput) (*mcp.CallToolResult, any, error) {
	ns := t.namespace(in.Namespace)
	if in.AllNamespaces {
		ns = metav1.NamespaceAll
	}
	sel := fields.Set{}
	if in.WarningsOnly {
		sel["type"] = corev1.EventTypeWarning
	}
	if in.ObjectKind != "" {
		sel["involvedObject.kind"] = in.ObjectKind
	}
	if in.ObjectName != "" {
		sel["involvedObject.name"] = in.ObjectName
	}
	limit := clampLimit(in.Limit)

	list, err := t.client.CoreV1().Events(ns).List(ctx, metav1.ListOptions{
		FieldSelector: sel.AsSelector().String(),
		Limit:         limit,
	})
	if err != nil {
		return nil, nil, fmt.Errorf("list events: %w", err)
	}
	sortEvents(list.Items)
	return textResult(t.formatEvents(list.Items, true) + continueNote(list.ListMeta, limit)), nil, nil
}

// eventTime returns the most meaningful timestamp recorded on an event.
func eventTime(e *corev1.Event) metav1.Time {
	switch {
	case !e.LastTimestamp.IsZero():
		return e.LastTimestamp
	case !e.EventTime.IsZero():
		return metav1.NewTime(e.EventTime.Time)
	default:
		return e.FirstTimestamp
	}
}

// sortEvents orders events oldest first so the most recent appear last.
func sortEvents(events []corev1.Event) {
	sort.SliceStable(events, func(i, j int) bool {
		ti, tj := eventTime(&events[i]), eventTime(&events[j])
		return ti.Before(&tj)
	})
}

func (t *toolset) formatEvents(events []corev1.Event, withObject bool) string {
	if len(events) == 0 {
		return "No events found.\n"
	}
	headers := []string{"LAST SEEN", "TYPE", "REASON"}
	if withObject {
		headers = append(headers, "NAMESPACE", "OBJECT")
	}
	headers = append(headers, "COUNT", "MESSAGE")

	tbl := newTable(headers...)
	for i := range events {
		e := &events[i]
		cols := []string{t.age(eventTime(e)), e.Type, e.Reason}
		if withObject {
			cols = append(cols, e.Namespace, e.InvolvedObject.Kind+"/"+e.InvolvedObject.Name)
		}
		count := e.Count
		if count == 0 {
			count = 1
		}
		cols = append(cols, fmt.Sprint(count), strings.TrimSpace(e.Message))
		tbl.row(cols...)
	}
	return tbl.String()
}
