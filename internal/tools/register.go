package tools

import (
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// readOnlyAnnotations is the annotation set shared by every non-mutating tool.
var readOnlyAnnotations = &mcp.ToolAnnotations{
	ReadOnlyHint:   true,
	IdempotentHint: true,
	OpenWorldHint:  ptr(false),
}

func (t *toolset) registerReadTools(r *registrar) {
	addTool(r, &mcp.Tool{
		Name:        "list_namespaces",
		Description: "List namespaces in the cluster with their phase and age.",
		Annotations: readOnlyAnnotations,
	}, t.listNamespaces)

	addTool(r, &mcp.Tool{
		Name:        "list_nodes",
		Description: "List nodes with readiness, active pressure conditions (MemoryPressure, DiskPressure, PIDPressure, NetworkUnavailable), kubelet version and allocatable CPU/memory.",
		Annotations: readOnlyAnnotations,
	}, t.listNodes)

	addTool(r, &mcp.Tool{
		Name:        "list_pods",
		Description: "List pods with ready count, kubectl-style status (e.g. CrashLoopBackOff, ImagePullBackOff, OOMKilled), restarts, age and node. Start here to find unhealthy pods.",
		Annotations: readOnlyAnnotations,
	}, t.listPods)

	addTool(r, &mcp.Tool{
		Name:        "describe_pod",
		Description: "Show detailed pod state: container states and last termination reasons, exit codes, restart counts, resource requests/limits, conditions, owner and recent events.",
		Annotations: readOnlyAnnotations,
	}, t.describePod)

	addTool(r, &mcp.Tool{
		Name:        "get_pod_logs",
		Description: "Fetch container logs from a pod. Set previous=true to read the logs of the last crashed container instance.",
		Annotations: readOnlyAnnotations,
	}, t.getPodLogs)

	addTool(r, &mcp.Tool{
		Name:        "list_events",
		Description: "List Kubernetes events, oldest first, optionally filtered to warnings or to a specific object. Useful for scheduling failures, image pull errors, probe failures and evictions.",
		Annotations: readOnlyAnnotations,
	}, t.listEvents)

	addTool(r, &mcp.Tool{
		Name:        "list_deployments",
		Description: "List deployments with ready/updated/available replica counts and any unhealthy conditions such as ProgressDeadlineExceeded.",
		Annotations: readOnlyAnnotations,
	}, t.listDeployments)
}

func (t *toolset) registerWriteTools(r *registrar) {
	addTool(r, &mcp.Tool{
		Name:        "delete_pod",
		Description: "Delete a pod. If it is managed by a controller (Deployment, StatefulSet, ...) it will be recreated.",
		Annotations: &mcp.ToolAnnotations{DestructiveHint: ptr(true), OpenWorldHint: ptr(false)},
	}, t.deletePod)

	addTool(r, &mcp.Tool{
		Name:        "scale_deployment",
		Description: "Set the replica count of a deployment.",
		Annotations: &mcp.ToolAnnotations{DestructiveHint: ptr(true), IdempotentHint: true, OpenWorldHint: ptr(false)},
	}, t.scaleDeployment)

	addTool(r, &mcp.Tool{
		Name:        "restart_deployment",
		Description: "Trigger a rolling restart of a deployment (equivalent to `kubectl rollout restart`).",
		Annotations: &mcp.ToolAnnotations{DestructiveHint: ptr(false), OpenWorldHint: ptr(false)},
	}, t.restartDeployment)
}
