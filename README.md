# LogVoyant

**Find out why something is broken in Kubernetes.** A small local tool that reads pod state, events and logs and tells you what is wrong, with the evidence. One binary, no dependencies, read-only, works offline.

![LogVoyant listing what is broken in a namespace](docs/screenshot.png)

LogVoyant is for the moment when something is broken and you want to see why, including failures that happen before there is a single log line: pods that cannot be scheduled, images that will not pull, missing config, volumes that will not mount, exceeded quotas. It is not a log store or a monitoring system: it does not replace Loki, ELK or your alerts.

## Install

Linux and macOS:

```sh
curl -fsSL https://raw.githubusercontent.com/SwaroopShenoy/LogVoyant/main/install.sh | sh
```

Windows (PowerShell):

```powershell
irm https://raw.githubusercontent.com/SwaroopShenoy/LogVoyant/main/install.ps1 | iex
```

Set `VERSION=v0.1.0` to pin a release and `INSTALL_DIR` to choose the folder. You can also download an archive from [Releases](https://github.com/SwaroopShenoy/LogVoyant/releases).

## Use

```sh
logvoyant --open       # start and open the browser
logvoyant              # or open the link it prints
logvoyant --kubeconfig ./staging.yaml --context staging --namespace shop
```

The link carries an access token, so use it rather than the bare address. All flags and environment variables are in the [command line reference](docs/CLI.md).

It uses `$KUBECONFIG` or `~/.kube/config`. In the UI you can browse to another kubeconfig file and switch between its contexts. Star workloads and namespaces to keep them at the top; favourites are stored in your browser.

- Opening a namespace lists what is broken: workloads, pods, volume claims, nodes and warning events.
- Browse by namespace: Deployments, StatefulSets, DaemonSets, Jobs and Pods, updated live.
- Select a workload to follow the logs of all its pods together, including pods that appear later.
- Read the log of the run before a restart with **previous**.
- Filter by level, search, pause and download.
- **Diagnose** checks one workload or pod: its state, events, recent logs and the logs from before a restart, against built-in rules.
- **Ask AI** adds a model's explanation, if you configure one.

## AI (optional)

| Provider | Configure | Default model |
|---|---|---|
| Anthropic | `--ai anthropic` and `ANTHROPIC_API_KEY` | `claude-opus-5-6` |
| OpenAI | `--ai openai --ai-model <name>` and `OPENAI_API_KEY` | none |
| Groq | `--ai groq` and `GROQ_API_KEY` | `openai/gpt-oss-120b` |
| Ollama (local) | `--ai ollama --ai-model <name>` | none |
| Any OpenAI-compatible API | `--ai openai --ai-url <url> --ai-model <name>` and `LOGVOYANT_AI_KEY` | none |

Give the key in **AI settings** or an environment variable rather than on the command line ([why](docs/CLI.md#giving-an-api-key)). AI is off until you choose a provider with `--ai` or in **AI settings**; a key in your environment does not turn it on by itself.

**Ask AI** first shows you the text it would send: pod status, events and recent log lines. Nothing is sent until you confirm. Common secret formats and email addresses are masked, but masking is best-effort: read the preview, and do not use a remote provider for logs that must not leave your machine.

## Security

- Only `GET` requests are made to your cluster.
- It listens on `127.0.0.1` only, and its API needs the access token from the start-up link.
- A kubeconfig can run commands to fetch credentials. Only open kubeconfig files you trust.
- AI keys stay in memory. The only file written is a small preferences file in your temp directory (kubeconfig path, context, namespace).

## Cluster access

You need `get`, `list` and `watch` on pods, `pods/log`, events and the workload types, plus `namespaces` to fill the namespace list. `list` on `nodes` and `persistentvolumeclaims` lets the problem list cover them; without it they are reported as not checked. With access to only some namespaces, choose “Other…” in the namespace list and type the name.

Token, client certificate, basic and exec-plugin authentication work, so EKS, GKE, AKS and Rancher do too; exec plugins such as `aws` must be installed. The legacy `auth-provider` setting is not supported.

## Limits

- Logs come from the cluster, so you see only what the node still has: the current run and the previous one. Deleted pods' logs are gone.
- One view follows at most 40 containers.
- Browsers allow about six live connections per server, so three or more open tabs can stall.

## Planned

A built-in MCP server, and Bedrock, Vertex AI and Gemini as AI providers. See the [roadmap](ROADMAP.md).

## Build from source

```sh
go build -o logvoyant .
go test ./...
```

## License

[Apache 2.0](LICENSE)
