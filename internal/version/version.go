// Package version holds build metadata injected at link time.
package version

// Version is the server version. Override at build time with:
//
//	go build -ldflags "-X github.com/gseshagirirao/kluster-mcp/internal/version.Version=v0.1.0"
var Version = "dev"
