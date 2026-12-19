package tools

import (
	"context"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/fields"
)

const (
	defaultTailLines = 200
	maxTailLines     = 5000
	maxLogBytes      = 1 << 20 // 1 MiB
)

// ListPodsInput is the input for the list_pods tool.
type ListPodsInput struct {
	Namespace     string `json:"namespace,omitempty" jsonschema:"namespace to list pods in; defaults to the kubeconfig context namespace"`
	AllNamespaces bool   `json:"allNamespaces,omitempty" jsonschema:"list pods across all namespaces (overrides namespace)"`
	LabelSelector string `json:"labelSelector,omitempty" jsonschema:"label selector, e.g. app=nginx,tier!=cache"`
	FieldSelector string `json:"fieldSelector,omitempty" jsonschema:"field selector, e.g. status.phase!=Running or spec.nodeName=node-1"`
	Limit         int64  `json:"limit,omitempty" jsonschema:"maximum number of pods to return (default 500, max 5000)"`
}

func (t *toolset) listPods(ctx context.Context, _ *mcp.CallToolRequest, in ListPodsInput) (*mcp.CallToolResult, any, error) {
	ns := t.namespace(in.Namespace)
	if in.AllNamespaces {
		ns = metav1.NamespaceAll
	}
	limit := clampLimit(in.Limit)

	pods, err := t.client.CoreV1().Pods(ns).List(ctx, metav1.ListOptions{
		LabelSelector: in.LabelSelector,
		FieldSelector: in.FieldSelector,
		Limit:         limit,
	})
	if err != nil {
		return nil, nil, fmt.Errorf("list pods: %w", err)
	}
	if len(pods.Items) == 0 {
		return textResult("No pods found."), nil, nil
	}

	tbl := newTable("NAMESPACE", "NAME", "READY", "STATUS", "RESTARTS", "AGE", "NODE")
	for i := range pods.Items {
		p := &pods.Items[i]
		ready, total, restarts := containerCounts(p)
		tbl.row(p.Namespace, p.Name,
			fmt.Sprintf("%d/%d", ready, total),
			podStatus(p),
			strconv.Itoa(int(restarts)),
			t.age(p.CreationTimestamp),
			valueOr(p.Spec.NodeName, "<none>"),
		)
	}
	return textResult(tbl.String() + continueNote(pods.ListMeta, limit)), nil, nil
}

// DescribePodInput is the input for the describe_pod tool.
type DescribePodInput struct {
	Namespace string `json:"namespace,omitempty" jsonschema:"pod namespace; defaults to the kubeconfig context namespace"`
	Name      string `json:"name" jsonschema:"pod name"`
}

func (t *toolset) describePod(ctx context.Context, _ *mcp.CallToolRequest, in DescribePodInput) (*mcp.CallToolResult, any, error) {
	if in.Name == "" {
		return nil, nil, fmt.Errorf("name is required")
	}
	ns := t.namespace(in.Namespace)

	p, err := t.client.CoreV1().Pods(ns).Get(ctx, in.Name, metav1.GetOptions{})
	if err != nil {
		return nil, nil, fmt.Errorf("get pod %s/%s: %w", ns, in.Name, err)
	}

	var b strings.Builder
	fmt.Fprintf(&b, "Name:           %s\n", p.Name)
	fmt.Fprintf(&b, "Namespace:      %s\n", p.Namespace)
	fmt.Fprintf(&b, "Node:           %s\n", valueOr(p.Spec.NodeName, "<none>"))
	fmt.Fprintf(&b, "Status:         %s\n", podStatus(p))
	fmt.Fprintf(&b, "Phase:          %s\n", p.Status.Phase)
	if p.Status.Reason != "" || p.Status.Message != "" {
		fmt.Fprintf(&b, "Reason:         %s\n", p.Status.Reason)
		fmt.Fprintf(&b, "Message:        %s\n", p.Status.Message)
	}
	fmt.Fprintf(&b, "Pod IP:         %s\n", valueOr(p.Status.PodIP, "<none>"))
	fmt.Fprintf(&b, "QoS Class:      %s\n", p.Status.QOSClass)
	fmt.Fprintf(&b, "Service Acct:   %s\n", p.Spec.ServiceAccountName)
	fmt.Fprintf(&b, "Age:            %s\n", t.age(p.CreationTimestamp))
	if len(p.OwnerReferences) > 0 {
		owners := make([]string, 0, len(p.OwnerReferences))
		for _, o := range p.OwnerReferences {
			owners = append(owners, o.Kind+"/"+o.Name)
		}
		fmt.Fprintf(&b, "Controlled By:  %s\n", strings.Join(owners, ", "))
	}
	fmt.Fprintf(&b, "Labels:         %s\n", formatMap(p.Labels))

	writeContainers(&b, "Init Containers", p.Spec.InitContainers, p.Status.InitContainerStatuses)
	writeContainers(&b, "Containers", p.Spec.Containers, p.Status.ContainerStatuses)

	if len(p.Status.Conditions) > 0 {
		b.WriteString("\nConditions:\n")
		tbl := newTable("  TYPE", "STATUS", "REASON", "MESSAGE")
		for _, c := range p.Status.Conditions {
			tbl.row("  "+string(c.Type), string(c.Status), c.Reason, c.Message)
		}
		b.WriteString(tbl.String())
	}

	events, err := t.eventsFor(ctx, ns, "Pod", p.Name)
	if err != nil {
		fmt.Fprintf(&b, "\nEvents: <error: %v>\n", err)
	} else {
		b.WriteString("\nEvents:\n")
		b.WriteString(t.formatEvents(events, false))
	}

	return textResult(b.String()), nil, nil
}

func writeContainers(b *strings.Builder, title string, specs []corev1.Container, statuses []corev1.ContainerStatus) {
	if len(specs) == 0 {
		return
	}
	byName := make(map[string]corev1.ContainerStatus, len(statuses))
	for _, s := range statuses {
		byName[s.Name] = s
	}

	fmt.Fprintf(b, "\n%s:\n", title)
	for _, c := range specs {
		fmt.Fprintf(b, "  %s:\n", c.Name)
		fmt.Fprintf(b, "    Image:          %s\n", c.Image)
		if req := c.Resources.Requests; len(req) > 0 {
			fmt.Fprintf(b, "    Requests:       %s\n", formatResources(req))
		}
		if lim := c.Resources.Limits; len(lim) > 0 {
			fmt.Fprintf(b, "    Limits:         %s\n", formatResources(lim))
		}
		s, ok := byName[c.Name]
		if !ok {
			b.WriteString("    State:          <no status reported>\n")
			continue
		}
		fmt.Fprintf(b, "    State:          %s\n", containerState(s.State))
		if s.LastTerminationState.Terminated != nil {
			fmt.Fprintf(b, "    Last State:     %s\n", containerState(s.LastTerminationState))
		}
		fmt.Fprintf(b, "    Ready:          %t\n", s.Ready)
		fmt.Fprintf(b, "    Restart Count:  %d\n", s.RestartCount)
	}
}

func containerState(s corev1.ContainerState) string {
	switch {
	case s.Waiting != nil:
		return joinNonEmpty("Waiting", s.Waiting.Reason, s.Waiting.Message)
	case s.Running != nil:
		return "Running since " + s.Running.StartedAt.UTC().Format("2006-01-02T15:04:05Z")
	case s.Terminated != nil:
		t := s.Terminated
		return joinNonEmpty(
			fmt.Sprintf("Terminated (exit code %d)", t.ExitCode),
			t.Reason, t.Message,
		)
	default:
		return "Unknown"
	}
}

// GetPodLogsInput is the input for the get_pod_logs tool.
type GetPodLogsInput struct {
	Namespace    string `json:"namespace,omitempty" jsonschema:"pod namespace; defaults to the kubeconfig context namespace"`
	Name         string `json:"name" jsonschema:"pod name"`
	Container    string `json:"container,omitempty" jsonschema:"container name; required when the pod has more than one container"`
	Previous     bool   `json:"previous,omitempty" jsonschema:"return logs from the previous terminated container instance (useful for CrashLoopBackOff)"`
	TailLines    int64  `json:"tailLines,omitempty" jsonschema:"number of lines from the end of the log to return (default 200, max 5000)"`
	SinceSeconds int64  `json:"sinceSeconds,omitempty" jsonschema:"only return logs newer than this many seconds"`
}

func (t *toolset) getPodLogs(ctx context.Context, _ *mcp.CallToolRequest, in GetPodLogsInput) (*mcp.CallToolResult, any, error) {
	if in.Name == "" {
		return nil, nil, fmt.Errorf("name is required")
	}
	ns := t.namespace(in.Namespace)

	tail := in.TailLines
	switch {
	case tail <= 0:
		tail = defaultTailLines
	case tail > maxTailLines:
		tail = maxTailLines
	}

	opts := &corev1.PodLogOptions{
		Container:  in.Container,
		Previous:   in.Previous,
		TailLines:  &tail,
		LimitBytes: ptr(int64(maxLogBytes)),
	}
	if in.SinceSeconds > 0 {
		opts.SinceSeconds = &in.SinceSeconds
	}

	raw, err := t.client.CoreV1().Pods(ns).GetLogs(in.Name, opts).DoRaw(ctx)
	if err != nil {
		return nil, nil, fmt.Errorf("get logs for pod %s/%s: %w", ns, in.Name, err)
	}
	if len(raw) == 0 {
		return textResult("(no log output)"), nil, nil
	}
	return textResult(string(raw)), nil, nil
}

// eventsFor lists events whose involvedObject matches kind/name, oldest first.
func (t *toolset) eventsFor(ctx context.Context, ns, kind, name string) ([]corev1.Event, error) {
	sel := fields.Set{
		"involvedObject.kind": kind,
		"involvedObject.name": name,
	}.AsSelector().String()
	list, err := t.client.CoreV1().Events(ns).List(ctx, metav1.ListOptions{FieldSelector: sel})
	if err != nil {
		return nil, err
	}
	sortEvents(list.Items)
	return list.Items, nil
}

// podStatus derives a kubectl-like one-word status for a pod.
func podStatus(p *corev1.Pod) string {
	if p.DeletionTimestamp != nil {
		return "Terminating"
	}
	reason := string(p.Status.Phase)
	if p.Status.Reason != "" {
		reason = p.Status.Reason
	}
	for _, s := range p.Status.InitContainerStatuses {
		switch {
		case s.State.Terminated != nil && s.State.Terminated.ExitCode == 0:
			continue
		case s.State.Terminated != nil:
			return "Init:" + valueOr(s.State.Terminated.Reason, "Error")
		case s.State.Waiting != nil && s.State.Waiting.Reason != "" && s.State.Waiting.Reason != "PodInitializing":
			return "Init:" + s.State.Waiting.Reason
		default:
			return "Init:" + reason
		}
	}
	for _, s := range p.Status.ContainerStatuses {
		switch {
		case s.State.Waiting != nil && s.State.Waiting.Reason != "":
			return s.State.Waiting.Reason
		case s.State.Terminated != nil && s.State.Terminated.Reason != "":
			reason = s.State.Terminated.Reason
		}
	}
	return reason
}

func containerCounts(p *corev1.Pod) (ready, total int, restarts int32) {
	total = len(p.Spec.Containers)
	for _, s := range p.Status.ContainerStatuses {
		if s.Ready {
			ready++
		}
		restarts += s.RestartCount
	}
	return ready, total, restarts
}

func formatResources(rl corev1.ResourceList) string {
	keys := make([]string, 0, len(rl))
	for k := range rl {
		keys = append(keys, string(k))
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		q := rl[corev1.ResourceName(k)]
		parts = append(parts, k+"="+q.String())
	}
	return strings.Join(parts, ", ")
}

func formatMap(m map[string]string) string {
	if len(m) == 0 {
		return "<none>"
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		parts = append(parts, k+"="+m[k])
	}
	return strings.Join(parts, ",")
}

func valueOr(s, fallback string) string {
	if s == "" {
		return fallback
	}
	return s
}

func joinNonEmpty(parts ...string) string {
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if p != "" {
			out = append(out, p)
		}
	}
	return strings.Join(out, ": ")
}
