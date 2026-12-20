# Contributing

Please open a focused issue or pull request. Include the operating system, bridge and agent versions, a minimal example and the behavior you expected. Use [private reporting](SECURITY.md) for sensitive issues.

## Local checks

Use Go 1.25 or newer. No backend, account or API key is required.

```sh
gofmt -w *.go
go mod verify
go vet ./...
go test ./...
go test -race ./...
go build .
```

The race detector needs a supported platform and C compiler. The suite launches the test binary as a scripted ACP peer in a temporary directory. Extend that peer for protocol regressions. Keep worker calls asynchronous, avoid process I/O while holding the crew lock and reserve stdout for MCP.

For optional live checks, use a disposable directory and a trusted backend. Start two read-only tasks, cancel one, follow up on the other, close both and confirm the list is empty. Real model calls can cost money. Never commit transcripts or local configuration.

## Releases

Maintainers build from a clean checkout at a semantic version tag after CI passes. On macOS or Linux with Bash, Go, tar, zip and shasum, run `./scripts/dist.sh`. It creates a fresh `dist/<tag>` directory for the six platform archives and SHA-256 manifest. Test the native executable, then upload the archives and manifest to the matching GitHub release. The archives are unsigned.
