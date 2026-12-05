# Contributing to stai

Thank you for your interest in contributing to `stai`!

## Core Engineering Principles

1. **Minimal pure-Go dependencies (zero CGO)**: Core packages (`internal/*`) remain standard-library only (`go 1.24+`); third-party dependencies are strictly limited to the Charm TUI stack (`bubbletea`, `bubbles`, `lipgloss`) for interactive terminal UIs so `stai` always compiles to a single CGO-free static binary.
2. **Safety redlines (non-negotiable)**:
   - Git hooks (`prepare-commit-msg`, `pre-commit`, `pre-push`) must never block commits/pushes on AI or network errors, and must never modify working-tree files or invoke `apply-fixes`.
   - Write operations (`stai apply-fixes`, `stai mergetool`) require an interactive TTY and explicit per-item user key confirmation.
   - All `stai mcp` tools must remain strictly **read-only**.
   - Reject flag-like git refs (`-` prefix) and enforce symlink containment inside the repository root for all file/template reads.
3. **Bilingual parity**: Any new key in `internal/i18n/messages.go` must exist in both `zhCN` and `en` (enforced by `TestKeyParity`). Preserve copy contracts tested in `cmd/stai/copy_test.go`.

## Local Development

```bash
# Format & static analysis
gofmt -w cmd internal
go vet ./...

# Run full test suite with race detector
go test -race -count=1 ./...

# Build binary & verify cross-compilation
go build -o ./stai ./cmd/stai
GOOS=linux GOARCH=amd64 go build ./cmd/stai
GOOS=windows GOARCH=amd64 go build ./cmd/stai
```

## Pull Request Checklist

- [ ] `gofmt -l cmd internal` produces no output
- [ ] `go vet ./...` passes cleanly
- [ ] `go test -race -count=1 ./...` passes with tests covering new behavior
- [ ] README (`README.md` & `README.en.md`) and `SECURITY.md` updated if CLI flags, config keys, or security boundaries changed
- [ ] Conventional Commits message (`feat`, `fix`, `refactor`, `docs`, `test`, `chore`, etc.)
