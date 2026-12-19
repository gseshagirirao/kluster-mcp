// Command kluster-mcp is a Model Context Protocol server that exposes
// tools for troubleshooting Kubernetes clusters.
//
// Usage:
//
//	kluster-mcp [--readonly] [--kubeconfig PATH] [--context NAME] [--transport stdio|http]
//	                [--oidc-issuer-url URL --oidc-audience AUD] [--policy FILE] [--impersonate]
//
// With --transport stdio (the default) the client launches the server as a
// subprocess and stdout carries the MCP protocol. With --transport http the
// server listens for MCP Streamable HTTP connections on --addr at --path.
// In both modes all logs are written to stderr.
//
// For shared deployments, --oidc-issuer-url authenticates each caller, --policy
// decides which tools they may use, and --impersonate makes Kubernetes enforce
// its own RBAC for that caller. See docs/.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/gseshagirirao/kluster-mcp/internal/authz"
	"github.com/gseshagirirao/kluster-mcp/internal/config"
	"github.com/gseshagirirao/kluster-mcp/internal/kube"
	"github.com/gseshagirirao/kluster-mcp/internal/obs"
	"github.com/gseshagirirao/kluster-mcp/internal/tools"
	"github.com/gseshagirirao/kluster-mcp/internal/version"
)

const serverName = "kluster-mcp"

func main() {
	if err := run(os.Args[1:], os.Stderr); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			os.Exit(0)
		}
		fmt.Fprintf(os.Stderr, "%s: %v\n", serverName, err)
		os.Exit(1)
	}
}

func run(args []string, stderr io.Writer) error {
	cfg, err := config.Parse(serverName, args, stderr)
	if err != nil {
		return err
	}
	if cfg.ShowVersion {
		fmt.Fprintf(stderr, "%s %s\n", serverName, version.Version)
		return nil
	}
	if cfg.Policy.ValidateOnly {
		return validatePolicy(cfg.Policy.File, stderr)
	}

	logger := slog.New(slog.NewTextHandler(stderr, &slog.HandlerOptions{Level: cfg.LogLevel}))

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	a, err := newApp(ctx, cfg, logger)
	if err != nil {
		return err
	}

	logger.Info("starting MCP server",
		"version", version.Version,
		"transport", cfg.Transport,
		"readonly", cfg.ReadOnly,
		"defaultNamespace", a.defaultNamespace,
		"policy", cfg.Policy.File,
		"impersonate", cfg.Impersonation.Enabled,
	)

	switch cfg.Transport {
	case config.TransportHTTP:
		var authn *authenticator
		authn, err = newAuthenticator(ctx, cfg.HTTP, logger)
		if err != nil {
			return err
		}
		if authn.mode == "none" {
			logger.Warn("HTTP transport has no authentication; set $" + config.AuthTokenEnv + " or --oidc-issuer-url")
		}
		err = serveHTTP(ctx, a.server, cfg.HTTP, authn, logger)
	default:
		err = a.server.Run(ctx, &mcp.StdioTransport{})
	}
	if err != nil && !errors.Is(err, context.Canceled) {
		return fmt.Errorf("server stopped: %w", err)
	}
	logger.Info("server stopped")
	return nil
}

// app is the transport-independent part of the server.
type app struct {
	server           *mcp.Server
	policy           *authz.Store // nil without --policy
	defaultNamespace string
}

// newApp builds the Kubernetes client and the MCP server with its tools,
// logging, authorization and (optionally) impersonation. A policy file, if
// configured, is watched for changes until ctx is done.
func newApp(ctx context.Context, cfg *config.Config, logger *slog.Logger) (*app, error) {
	var store *authz.Store
	if cfg.Policy.File != "" {
		var err error
		if store, err = authz.NewStore(cfg.Policy.File, logger); err != nil {
			return nil, err
		}
	}

	// Kubernetes API request pipeline (outermost first):
	//   impersonation (adds Impersonate-* headers) -> logging -> client-go.
	wrap := obs.WrapTransport(logger)
	if cfg.Impersonation.Enabled {
		impersonate := authz.ImpersonatingTransport(authz.ImpersonationConfig{
			UserPrefix:  cfg.Impersonation.UserPrefix,
			GroupPrefix: cfg.Impersonation.GroupPrefix,
		})
		logged := wrap
		wrap = func(rt http.RoundTripper) http.RoundTripper { return impersonate(logged(rt)) }
	}

	kc, err := kube.NewClient(kube.Options{
		Kubeconfig:    cfg.Kubeconfig,
		Context:       cfg.Context,
		UserAgent:     serverName + "/" + version.Version,
		WrapTransport: wrap,
	})
	if err != nil {
		return nil, err
	}

	server := mcp.NewServer(&mcp.Implementation{
		Name:    serverName,
		Title:   "Kubernetes troubleshooting",
		Version: version.Version,
	}, &mcp.ServerOptions{
		Instructions: instructions(cfg.ReadOnly),
		Logger:       logger,
	})
	// obs runs first so it also logs calls that authz denies.
	server.AddReceivingMiddleware(
		obs.Middleware(logger),
		authz.Middleware(authz.MiddlewareOptions{
			Policy:           store,
			DefaultNamespace: kc.DefaultNamespace,
			ClusterScoped:    tools.IsClusterScoped,
			Logger:           logger,
		}),
	)
	registered := tools.Register(server, kc.Clientset, tools.Options{
		ReadOnly:         cfg.ReadOnly,
		DefaultNamespace: kc.DefaultNamespace,
	})

	if store != nil {
		p := store.Policy()
		for _, w := range p.Lint(registered) {
			logger.Warn("policy lint", "file", store.File(), "warning", w)
		}
		logger.Info("policy loaded", "file", store.File(), "roles", len(p.Roles), "bindings", len(p.Bindings),
			"reloadInterval", cfg.Policy.ReloadInterval)
		go store.Watch(ctx, cfg.Policy.ReloadInterval)
	}

	return &app{server: server, policy: store, defaultNamespace: kc.DefaultNamespace}, nil
}

// validatePolicy implements --validate-policy: it loads the file, lints it
// against every tool the server can register, and prints a summary.
func validatePolicy(file string, out io.Writer) error {
	p, err := authz.LoadPolicy(file)
	if err != nil {
		return err
	}
	// Register into a throwaway server just to learn the tool names; the nil
	// client is never called.
	all := tools.Register(mcp.NewServer(&mcp.Implementation{Name: serverName}, nil), nil, tools.Options{})
	warnings := p.Lint(all)
	for _, w := range warnings {
		fmt.Fprintf(out, "warning: %s\n", w)
	}
	fmt.Fprintf(out, "%s: OK (%d roles, %d bindings, %d warnings)\n", file, len(p.Roles), len(p.Bindings), len(warnings))
	return nil
}

func instructions(readOnly bool) string {
	const base = "Tools for troubleshooting Kubernetes. A typical workflow: list_pods or list_deployments to find " +
		"unhealthy workloads, describe_pod for container states and events, get_pod_logs (previous=true for " +
		"crash loops), list_events with warningsOnly for cluster-wide problems, and list_nodes for node pressure."
	if readOnly {
		return base + " This server is running in read-only mode; no tools can modify the cluster."
	}
	return base + " Mutating tools (delete_pod, scale_deployment, restart_deployment) change cluster state; confirm with the user before using them."
}
