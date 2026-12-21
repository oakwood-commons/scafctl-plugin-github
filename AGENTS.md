# AGENTS.md

Agent guide for `oakwood-commons/scafctl-plugin-github`, a scafctl provider plugin exposing the `github` provider for GitHub GraphQL and REST API operations and repository-backed state storage.

## Commands

Repository tasks live in root `actions.yaml`. Run them with `scafctl run action <name>`:

~~~bash
scafctl run action build         # Build dist/scafctl-plugin-github (CGO_ENABLED=0)
scafctl run action test          # Run unit tests with -race and -shuffle=on
scafctl run action test-cover    # Run tests with atomic coverage into cover/cover.out
scafctl run action format-check  # Fail if any Go file needs gofmt -s
scafctl run action lint          # Run golangci-lint run ./...
scafctl run action lint-fix      # Run golangci-lint run --fix ./...
scafctl run action bench         # Run benchmarks with memory allocation stats
scafctl run action clean         # Remove dist/, cover/, coverage.out
scafctl run action ci            # Full local gate: format-check, lint, test, build
~~~

Validate solution definitions after editing `actions.yaml` or `examples/solution.yaml`:

~~~bash
scafctl validate -f actions.yaml
scafctl validate -f examples/solution.yaml
~~~

To test `examples/solution.yaml` against a locally built binary before publishing:

~~~bash
scafctl run action build
scafctl build plugin --force --name github --kind provider --version 99.0.0 --platform "$(go env GOOS)/$(go env GOARCH)=dist/scafctl-plugin-github$(go env GOEXE)"
scafctl validate -f examples/solution.yaml
scafctl run solution -f examples/solution.yaml --dry-run
~~~

## Package Layout

- `cmd/scafctl-plugin-github/main.go`: Plugin entrypoint calling `sdkplugin.Serve(github.NewPlugin())`.
- `internal/github/github.go`: `Plugin` and `Provider` implementations of `ProviderPlugin`, input/output schemas, operation dispatch, dry-run handling, and `DescribeWhatIf`.
- `internal/github/github_auth.go`: Host auth broker integration, per-step `token` and `auth_profile` overrides, cross-origin redirect header stripping, and transport URL query/fragment redaction.
- `internal/github/graphql.go`: GitHub GraphQL request execution and error helpers.
- `internal/github/github_*.go`: Domain operation handlers (reads, issues, pull requests, reviews, commits/refs, releases, repository management, labels, milestones, reactions, collaborators, webhooks, Actions workflows/variables/environments, check runs/job logs, generic `api_call`, and state operations).
- `internal/github/*_test.go`: Unit tests and benchmarks (`github_benchmark_test.go`).
- `actions.yaml`: Root scafctl Solution defining local and CI tasks.
- `examples/solution.yaml`: Minimal valid example solution exercising the `github` provider.
- `.github/workflows/ci.yaml`: Calls `oakwood-commons/.github/.github/workflows/go-ci.yml@v1` (`CI / DCO`, `CI / Lint`, `CI / Test`, `CI / Validate`).
- `.github/workflows/release.yaml`: Calls `oakwood-commons/.github/.github/workflows/plugin-release.yml@v1` using built-in `GITHUB_TOKEN`.
- `.github/workflows/benchmark.yaml`: Pull-request `Benchmark Comparison` workflow.
- `.github/workflows/test-publish.yaml`: Manual `workflow_dispatch` workflow for testing GHCR and catalog index publishing with `GITHUB_TOKEN`.

## Key Invariants

- **Provider contract coherence**: `GetProviders`, `GetProviderDescriptor`, `ExecuteProvider`, `DescribeWhatIf`, `ConfigureProvider`, `ExecuteProviderStream`, `ExtractDependencies`, and `StopProvider` must agree on `ProviderName` (`"github"`), `allOperations`, `readOperations`, `WriteOperations`, `Capabilities` (`from`, `transform`, `action`, `state`), and matching `OutputSchemas` entries for every declared capability.
- **Dry-run and redacted WhatIf safety**: Dry-run execution must return mock output without making network calls; `DescribeWhatIf` must remain side-effect-free and must never expose raw tokens or secrets (`token`, `webhook_secret`).
- **Authentication and redirect safety**: Per-step `token` and `auth_profile` overrides are mutually exclusive and fail closed on empty/whitespace values; cross-origin HTTP redirects must strip `Authorization` and `X-GitHub-Api-Version` headers.
- **Formatting, lint, and vulnerability hygiene**: Keep all Go code `gofmt -s` clean, pass `golangci-lint` (`.golangci.yml`), `go mod tidy` with zero diff, and `govulncheck ./...` with zero reachable vulnerabilities.
- **Testing**: Write table-driven tests using `testify`, keep tests `-race`-clean, and maintain 70%+ coverage on new or changed code.

## Commits and PRs

- Use [Conventional Commits](https://www.conventionalcommits.org/en/v1.0.0/).
- Every commit must include both DCO sign-off (`-s`) and a cryptographic signature (`-S`): `git commit -s -S`.
- Keep all code, comments, docs, and examples strictly public open-source content.
- Required pull request checks are `CI / DCO`, `CI / Lint`, `CI / Test`, and `CI / Validate`.
- Follow `REVIEW.md` for code review criteria.
