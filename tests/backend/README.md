# Backend tests live in `backend/test/`

Go's `internal/` package visibility rule means test files outside the
`backend/` module tree cannot import `ruleforge/internal/...` packages --
it's a compiler-enforced boundary, not a config choice. See
[`../../backend/test/README.md`](../../backend/test/README.md) for the full
layout, how to run them, and what's covered.
