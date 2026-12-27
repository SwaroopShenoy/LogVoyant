# Command line reference

```
logvoyant [start] [flags]
logvoyant version
logvoyant --help
```

`start` is optional. Flags work with one or two dashes (`-port` or `--port`), and take a value as `--port 4000` or `--port=4000`.

## Flags

| Flag | Value | Default | What it does |
|---|---|---|---|
| `--port` | number | `3100` | Port to serve the UI on. The address is always `127.0.0.1`. `0` picks a free port. |
| `--kubeconfig` | path or path list | see below | Kubeconfig to use. Separate several files with `:` (Linux, macOS) or `;` (Windows); the first file to define a name wins. Also forgets the remembered context and namespace. |
| `--context` | name | see below | Kubeconfig context. Also resets the namespace to that context's default. LogVoyant stops with an error if the file has no context of that name. |
| `--namespace` | name | see below | Namespace to show first. To see all namespaces, choose it in the UI. |
| `--ai` | `anthropic`, `openai`, `groq`, `ollama` | off | AI provider for **Ask AI**. |
| `--ai-model` | model ID | provider's default | Required for `openai` and `ollama`, which have no default. |
| `--ai-url` | URL | provider's URL | Base URL of a compatible API, for example `https://llm.internal/v1`. |
| `--ai-key` | key | from the environment | API key. **Not recommended:** see [Giving an API key](#giving-an-api-key). |
| `--ai-key-file` | path | | File that contains only the API key. |
| `--open` | | off | Open the UI in your browser. |
| `--help`, `-h` | | | Print usage. |

`logvoyant version` (or `--version`) prints the version.

## Environment variables

| Variable | What it does |
|---|---|
| `KUBECONFIG` | Kubeconfig to use when `--kubeconfig` is not given. |
| `ANTHROPIC_API_KEY`, `OPENAI_API_KEY`, `GROQ_API_KEY` | Provider keys. A key is only sent to that provider's own URL. |
| `LOGVOYANT_AI_KEY` | Key for a custom `--ai-url`. If set, it is used instead of the provider variables. |
| `LOGVOYANT_TOKEN` | Access token, at least 16 characters. By default a new one is made on every start. |

## Which value wins

- **Kubeconfig:** `--kubeconfig`, then `KUBECONFIG`, then the last one used, then `~/.kube/config`.
- **Context:** `--context`, then the last one used, then the file's `current-context`.
- **Namespace:** `--namespace`, then your last choice, then the context's namespace, then all namespaces.
- **AI provider:** `--ai`, or your choice in **AI settings**. A key in the environment does not turn AI on by itself.

`--ai-key`, `--ai-key-file`, `--ai-model` and `--ai-url` need `--ai`. An invalid AI setup stops LogVoyant with an error.

Relative kubeconfig paths are turned into absolute ones before they are remembered.

## Giving an API key

LogVoyant keeps a key in memory and never writes it to disk. In order of preference:

1. **Type it into AI settings** in the UI. It stays out of your shell history and environment, and is gone when LogVoyant stops.
2. **Set the provider's environment variable.** Typing it at a prompt keeps it out of your shell history:

   ```sh
   # Linux and macOS
   printf 'Key: '; read -rs GROQ_API_KEY; echo; export GROQ_API_KEY
   logvoyant --ai groq
   ```

   ```powershell
   # Windows
   $env:GROQ_API_KEY = Read-Host "Key"
   logvoyant --ai groq
   ```

   Programs you start from that shell can read it, including kubeconfig credential plugins that LogVoyant runs.
3. **Keep it in a file** and pass `--ai-key-file`. The file holds only the key. It stays on disk in plain text, so keep it outside any repository and readable only by you (`chmod 600`; LogVoyant warns on Linux and macOS if it is not).

   ```sh
   logvoyant --ai groq --ai-key-file ~/.config/logvoyant/groq.key
   ```

4. **`--ai-key`, only if you must.** Other users of the machine may see it in the process list, and your shell saves it in its history. LogVoyant warns when you use it.

`--ai-key-file` or `--ai-key` (not both) wins over `LOGVOYANT_AI_KEY`, which wins over the provider's variable. A key alone does not turn AI on: you still need `--ai`.

## Access link

On start LogVoyant prints a link such as:

```
http://127.0.0.1:3100/#token=K7QD...
```

Open that link once. The browser remembers the token for that port, so reloads and new tabs work until LogVoyant restarts. `--open` does this for you with a one-time link.

Scripts that need to know the token in advance can set `LOGVOYANT_TOKEN` to a long random value. Make a new one for each run and do not store or bookmark it: anyone who has it can use LogVoyant as you, and on a shared machine another user could capture a reused one.

Scripts send the token in a header:

```sh
curl -H "X-Logvoyant-Token: $LOGVOYANT_TOKEN" http://127.0.0.1:3100/api/status
```

The HTTP API serves the UI and may change between releases.

## Files

LogVoyant writes one file, `logvoyant-<user>/prefs.json` in your temp directory, holding the kubeconfig path, context and namespace. Deleting it is harmless. Favourites are kept in your browser, per kubeconfig file and cluster address; using another port starts an empty list.

## Installer variables

| Variable | What it does |
|---|---|
| `VERSION` | Release to install, for example `v0.1.0`. Default: the latest. |
| `INSTALL_DIR` | Where to put the binary. |
| `BASE_URL` | Download from another location (mirrors and testing). |
