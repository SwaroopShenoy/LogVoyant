# Roadmap

LogVoyant stays a small, local, read-only troubleshooting tool. It is not a log store.

## Before v0.1.0

- [x] Browse workloads and pods; live, merged and previous logs
- [x] Rule-based diagnosis
- [x] Problem list from cluster state and events, before any logs
- [x] Kubeconfig file picker, context and namespace selection, favourites
- [x] Access token for the local API
- [x] Command line reference
- [x] CI passes on Linux, macOS and Windows, including the real-cluster smoke test
- [ ] Manual pass over every UI control against a real cluster
- [x] One real AI call with at least one provider
- [ ] Run the released binary on Linux and macOS
- [ ] Security and code audit
- [x] `SECURITY.md` with how to report a problem
- [ ] Publish the release and test both installers against it

## Debugging views (v0.1.x)

- [ ] Events tab for a workload or pod
- [ ] Describe-style summary: states, restarts, probes, resources, image
- [ ] Read-only YAML, with environment values hidden
- [ ] "Copy kubectl command" button
- [ ] Ephemeral (debug) containers in the container list

## AI

- [x] Preview exactly what will be sent before it is sent
- [ ] Test each provider for real: Anthropic, OpenAI, Groq, Ollama
- [ ] Clear messages for a bad key, rate limit, timeout and unusable answer
- [ ] Redaction tests with realistic tokens, connection strings and keys
- [ ] Prompt injection test: log lines that try to instruct the model
- [ ] A set of known failures (OOM, bad image, failing probe, missing config, refused connection) to compare rules and models
- [ ] Amazon Bedrock (AWS credentials and role assumption)
- [ ] Google Vertex AI (service account key)
- [ ] Google Gemini (API key)

## MCP (v0.2)

[MCP](https://modelcontextprotocol.io) lets a coding agent call tools. `logvoyant mcp` would let the agent you already work in ask "why is checkout crashing?" and read the cluster itself, instead of you pasting logs into it.

An agent with a shell can already run `kubectl`. LogVoyant's value is a narrower and safer route:

- read-only by construction, with no command execution
- known secret formats masked
- logs of all pods of a workload merged, filtered and size-limited, so they do not flood the agent's context
- the rule findings, ready made

Plan:

- [ ] `logvoyant mcp` over stdio: no port and no token
- [ ] Tools: list namespaces, list workloads and pods, get logs, get events, diagnose
- [ ] Output limits on every tool
- [ ] Kubeconfig and context fixed when it starts; the agent cannot change them, since a kubeconfig can run commands
- [ ] Never: Secret values, exec, apply, delete or free-form `kubectl` arguments
- [ ] Log text marked as untrusted data
- [ ] Setup guide for Claude Code, VS Code and other clients
- [ ] Document that whatever the agent reads goes to its model provider

A general Kubernetes MCP server that changes resources is out of scope.

## Undecided

- A terminal in the UI. It would end the read-only guarantee and need `kubectl` installed. If added, it will be off unless enabled by a flag.
