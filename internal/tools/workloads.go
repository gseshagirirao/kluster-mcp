package tools

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	appsv1 "k8s.io/api/apps/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
)

// ListDeploymentsInput is the input for the list_deployments tool.
type ListDeploymentsInput struct {
	Namespace     string `json:"namespace,omitempty" jsonschema:"namespace to list deployments in; defaults to the kubeconfig context namespace"`
	AllNamespaces bool   `json:"allNamespaces,omitempty" jsonschema:"list deployments across all namespaces (overrides namespace)"`
	LabelSelector string `json:"labelSelector,omitempty" jsonschema:"label selector to filter deployments"`
}

func (t *toolset) listDeployments(ctx context.Context, _ *mcp.CallToolRequest, in ListDeploymentsInput) (*mcp.CallToolResult, any, error) {
	ns := t.namespace(in.Namespace)
	if in.AllNamespaces {
		ns = metav1.NamespaceAll
	}
	list, err := t.client.AppsV1().Deployments(ns).List(ctx, metav1.ListOptions{LabelSelector: in.LabelSelector})
	if err != nil {
		return nil, nil, fmt.Errorf("list deployments: %w", err)
	}
	if len(list.Items) == 0 {
		return textResult("No deployments found."), nil, nil
	}
	tbl := newTable("NAMESPACE", "NAME", "READY", "UP-TO-DATE", "AVAILABLE", "AGE", "PROBLEMS")
	for i := range list.Items {
		d := &list.Items[i]
		tbl.row(d.Namespace, d.Name,
			fmt.Sprintf("%d/%d", d.Status.ReadyReplicas, desiredReplicas(d)),
			fmt.Sprint(d.Status.UpdatedReplicas),
			fmt.Sprint(d.Status.AvailableReplicas),
			t.age(d.CreationTimestamp),
			deploymentProblems(d),
		)
	}
	return textResult(tbl.String()), nil, nil
}

func desiredReplicas(d *appsv1.Deployment) int32 {
	if d.Spec.Replicas == nil {
		return 1
	}
	return *d.Spec.Replicas
}

// deploymentProblems summarises unhealthy deployment conditions.
func deploymentProblems(d *appsv1.Deployment) string {
	var problems []string
	for _, c := range d.Status.Conditions {
		unhealthy := (c.Type == appsv1.DeploymentAvailable && c.Status != "True") ||
			(c.Type == appsv1.DeploymentProgressing && c.Reason == "ProgressDeadlineExceeded") ||
			(c.Type == appsv1.DeploymentReplicaFailure && c.Status == "True")
		if unhealthy {
			problems = append(problems, joinNonEmpty(string(c.Type), c.Reason))
		}
	}
	if len(problems) == 0 {
		return "<none>"
	}
	return strings.Join(problems, "; ")
}

// DeletePodInput is the input for the delete_pod tool.
type DeletePodInput struct {
	Namespace string `json:"namespace,omitempty" jsonschema:"pod namespace; defaults to the kubeconfig context namespace"`
	Name      string `json:"name" jsonschema:"pod name"`
}

func (t *toolset) deletePod(ctx context.Context, _ *mcp.CallToolRequest, in DeletePodInput) (*mcp.CallToolResult, any, error) {
	if in.Name == "" {
		return nil, nil, fmt.Errorf("name is required")
	}
	ns := t.namespace(in.Namespace)
	if err := t.client.CoreV1().Pods(ns).Delete(ctx, in.Name, metav1.DeleteOptions{}); err != nil {
		return nil, nil, fmt.Errorf("delete pod %s/%s: %w", ns, in.Name, err)
	}
	return textResult(fmt.Sprintf("pod %s/%s deleted", ns, in.Name)), nil, nil
}

// ScaleDeploymentInput is the input for the scale_deployment tool.
type ScaleDeploymentInput struct {
	Namespace string `json:"namespace,omitempty" jsonschema:"deployment namespace; defaults to the kubeconfig context namespace"`
	Name      string `json:"name" jsonschema:"deployment name"`
	Replicas  int32  `json:"replicas" jsonschema:"desired replica count (>= 0)"`
}

func (t *toolset) scaleDeployment(ctx context.Context, _ *mcp.CallToolRequest, in ScaleDeploymentInput) (*mcp.CallToolResult, any, error) {
	if in.Name == "" {
		return nil, nil, fmt.Errorf("name is required")
	}
	if in.Replicas < 0 {
		return nil, nil, fmt.Errorf("replicas must be >= 0, got %d", in.Replicas)
	}
	ns := t.namespace(in.Namespace)
	deployments := t.client.AppsV1().Deployments(ns)

	scale, err := deployments.GetScale(ctx, in.Name, metav1.GetOptions{})
	if err != nil {
		return nil, nil, fmt.Errorf("get scale for deployment %s/%s: %w", ns, in.Name, err)
	}
	from := scale.Spec.Replicas
	scale.Spec.Replicas = in.Replicas
	if _, err := deployments.UpdateScale(ctx, in.Name, scale, metav1.UpdateOptions{}); err != nil {
		return nil, nil, fmt.Errorf("scale deployment %s/%s: %w", ns, in.Name, err)
	}
	return textResult(fmt.Sprintf("deployment %s/%s scaled from %d to %d replicas", ns, in.Name, from, in.Replicas)), nil, nil
}

// RestartDeploymentInput is the input for the restart_deployment tool.
type RestartDeploymentInput struct {
	Namespace string `json:"namespace,omitempty" jsonschema:"deployment namespace; defaults to the kubeconfig context namespace"`
	Name      string `json:"name" jsonschema:"deployment name"`
}

func (t *toolset) restartDeployment(ctx context.Context, _ *mcp.CallToolRequest, in RestartDeploymentInput) (*mcp.CallToolResult, any, error) {
	if in.Name == "" {
		return nil, nil, fmt.Errorf("name is required")
	}
	ns := t.namespace(in.Namespace)
	// Same mechanism as `kubectl rollout restart`.
	patch := fmt.Sprintf(
		`{"spec":{"template":{"metadata":{"annotations":{"kubectl.kubernetes.io/restartedAt":%q}}}}}`,
		t.now().Format(time.RFC3339),
	)
	_, err := t.client.AppsV1().Deployments(ns).Patch(ctx, in.Name, types.StrategicMergePatchType, []byte(patch), metav1.PatchOptions{})
	if err != nil {
		return nil, nil, fmt.Errorf("restart deployment %s/%s: %w", ns, in.Name, err)
	}
	return textResult(fmt.Sprintf("deployment %s/%s restarted", ns, in.Name)), nil, nil
}
