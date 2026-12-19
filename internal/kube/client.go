// Package kube builds Kubernetes API clients from kubeconfig or in-cluster
// configuration.
package kube

import (
	"fmt"
	"net/http"

	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/tools/clientcmd"
)

// Client bundles a typed clientset with the namespace that should be used
// when a caller does not specify one.
type Client struct {
	Clientset        kubernetes.Interface
	DefaultNamespace string
}

// Options controls how the client configuration is resolved.
type Options struct {
	// Kubeconfig is an explicit kubeconfig path. Empty uses default rules.
	Kubeconfig string
	// Context overrides the kubeconfig current-context.
	Context string
	// UserAgent is sent with every API request.
	UserAgent string
	// WrapTransport, if set, wraps the HTTP transport used for API requests
	// (for example to log them).
	WrapTransport func(http.RoundTripper) http.RoundTripper
}

// NewClient resolves a REST config using the standard client-go loading rules
// ($KUBECONFIG, ~/.kube/config, falling back to in-cluster config) and
// returns a ready-to-use Client.
func NewClient(opts Options) (*Client, error) {
	rules := clientcmd.NewDefaultClientConfigLoadingRules()
	if opts.Kubeconfig != "" {
		rules.ExplicitPath = opts.Kubeconfig
	}
	overrides := &clientcmd.ConfigOverrides{CurrentContext: opts.Context}
	loader := clientcmd.NewNonInteractiveDeferredLoadingClientConfig(rules, overrides)

	restCfg, err := loader.ClientConfig()
	if err != nil {
		return nil, fmt.Errorf("load kubernetes config: %w", err)
	}
	if opts.UserAgent != "" {
		restCfg.UserAgent = opts.UserAgent
	}
	if opts.WrapTransport != nil {
		restCfg.Wrap(opts.WrapTransport)
	}

	ns, _, err := loader.Namespace()
	if err != nil {
		return nil, fmt.Errorf("resolve default namespace: %w", err)
	}

	cs, err := kubernetes.NewForConfig(restCfg)
	if err != nil {
		return nil, fmt.Errorf("create kubernetes clientset: %w", err)
	}
	return &Client{Clientset: cs, DefaultNamespace: ns}, nil
}
