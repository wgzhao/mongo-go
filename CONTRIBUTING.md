# Contributing to mongo-go

Thank you for your interest in contributing to **mongo-go**!

## Prerequisites

- Go 1.24 or later
- A running MongoDB instance (optional for unit tests; recommended for end-to-end verification)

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
