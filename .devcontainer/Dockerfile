FROM mcr.microsoft.com/devcontainers/go:1.26-bookworm

RUN apt-get update \
    && apt-get install -y --no-install-recommends \
        jq \
        shellcheck \
    && rm -rf /var/lib/apt/lists/* \
    && mkdir -p /go/pkg/mod \
    && chown -R vscode:golang /go

USER vscode

RUN go install github.com/golangci/golangci-lint/v2/cmd/golangci-lint@v2.15.0 \
    && go install golang.org/x/vuln/cmd/govulncheck@v1.9.0 \
    && go clean -cache -modcache
