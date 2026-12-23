# Contributing to mongo-go

Thank you for your interest in contributing to **mongo-go**!

## Prerequisites

- Go 1.24 or later
- A running MongoDB instance (optional for unit tests; recommended for end-to-end verification)

## Project Structure

```text
mongo-go/
├── cmd/mongo-go/       # CLI entrypoint & end-to-end CLI tests
├── mongosql/           # Public Go SDK (SQL compiler, executor, streaming cursor)
│   └── driver/         # Standard database/sql/driver ("mongogo")
├── docs/               # SQL support matrix, mongosh compat, SDK roadmap & task guides
│   └── guides/         # Bilingual task guides (en/ and zh/)
├── site/               # Landing page & live WASM SQL playground (GitHub Pages)
├── internal/
│   ├── bsonconv/       # JS <-> BSON conversion & BSON shell constructors
│   ├── client/         # MongoDB driver v2 session, TLS, auth & prompt state
│   ├── completion/     # Outer-shell completion script generator (bash/zsh/fish)
│   ├── config/         # mongosh-compatible CLI flag, URI & encrypted profile parser
│   ├── engine/         # Goja JS runtime, shell preprocessor, db/collection/cursor/rs/sh
│   ├── output/         # Colored pretty-printer, Extended JSON & ASCII table formatter
│   ├── repl/           # Readline REPL, multi-line input & Tab completion
│   ├── sql/            # Zero-dependency SQL lexer, parser & MongoDB compiler
│   └── sqlexec/        # Shared headless SQL plan executor (used by mongosql & CLI)
└── Makefile
```

## Development Workflow

1. Fork the repository and clone your fork:
   ```bash
   git clone https://github.com/<your-username>/mongo-go.git
   cd mongo-go
   ```
2. Create a feature or fix branch:
   ```bash
   git checkout -b feat/your-feature
   ```
3. Build and run unit tests:
   ```bash
   make build
   make test
   ```
4. Verify formatting and static checks:
   ```bash
   gofmt -s -w .
   go vet ./...
   ```

## Guidelines

- Keep the binary **pure Go with zero CGO** (`CGO_ENABLED=0`). Avoid introducing dependencies that require CGO.
- Follow standard Go conventions (`gofmt`, idiomatic error handling, focused packages under `internal/`).
- Add unit tests for new parsing, conversion, formatting, or engine behavior whenever possible.
- Keep commit messages clear and concise (e.g., `feat(sql): add WHERE clause compiler`, `fix(repl): handle escaped quotes in multi-line input`).
- Update `README.md` / `README_zh.md` if you add or change user-facing CLI flags or shell commands.

## Submitting a Pull Request

- Ensure `make test` and `make build` pass cleanly.
- Describe the motivation and summary of changes in your PR description, and reference any related issues.
