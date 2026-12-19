# kluster-mcp documentation

| Document | Read it when you want to… |
|---|---|
| [Architecture](architecture.md) | Understand the components, the request pipeline and the trust boundaries. |
| [Configuration reference](configuration.md) | Look up a flag or environment variable. |
| [Connecting MCP clients](clients.md) | Use the server from Claude Code, Claude Desktop, MCP Inspector or curl. |
| [Authentication](authentication.md) | Choose between no auth, a shared token and OIDC, and set up your identity provider. |
| [Authorization policy](authorization-policy.md) | Decide who may call which tool, with guardrails. Full policy file reference. |
| [Kubernetes impersonation](kubernetes-impersonation.md) | Make Kubernetes RBAC enforce per-user permissions and record the real user in audit logs. |
| [Deployment](deployment.md) | Run the server in a cluster, step by step. |
| [Security model](security.md) | Review the threat model and the hardening checklist. |
| [Development](development.md) | Change the code: project layout, adding a tool, tests. |
| [Troubleshooting](troubleshooting.md) | Fix an error message. |

## Choosing a setup

| Setup | Who it's for | Auth | Policy | Impersonation |
|---|---|---|---|---|
| **Local** | One person on their laptop | none (stdio) | — | — (uses your own kubeconfig) |
| **Shared, simple** | A small team sharing one server | shared token | optional | — |
| **Enterprise** | Many users, audit requirements | OIDC | yes | yes |

The enterprise setup combines the two layers described in
[Authorization policy](authorization-policy.md) and
[Kubernetes impersonation](kubernetes-impersonation.md):

```
            who are you?          may you use this tool        may this user touch
                                  with these arguments?        this resource?
Client ──JWT──▶ OIDC verifier ──▶ MCP policy (policy.yaml) ──▶ Kubernetes RBAC (as the user)
                     401                 tool error                    403
```
