# Security policy

LogVoyant runs on your machine with your Kubernetes credentials, so security reports are very welcome.

## Reporting a problem

Please do not open a public issue. Use [private vulnerability reporting](https://github.com/SwaroopShenoy/LogVoyant/security/advisories/new) and include the version (`logvoyant version`), your operating system and the steps to reproduce. Leave real credentials, cluster names and logs out.

This is a personal open source project: expect a first reply within a week.

## Supported versions

Only the latest release receives fixes.

## What LogVoyant is meant to guarantee

- It only sends `GET` requests to your cluster.
- It listens on `127.0.0.1` only, and its API needs the access token.
- Nothing goes to an AI provider until you choose one and confirm the text shown.

Secret masking is best-effort and not a guarantee. A kubeconfig can run commands, so only open files you trust.

## Checking a download

Release archives carry a build attestation. With the GitHub CLI:

```sh
gh attestation verify logvoyant-linux-amd64.tar.gz --repo SwaroopShenoy/LogVoyant
```
