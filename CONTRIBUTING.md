# Contributing to Afloat

Afloat is small and opinionated, and stays that way. Bug fixes, clarity, accessibility and
translations are the most useful contributions.

## Before you start

- Open an issue first for anything beyond a typo.
- Check features against the non-goals in [`docs/PRD.md`](docs/PRD.md) section 10. Anything that
  scores, gates or moralises spending is out.
- Use the words in [`docs/CONTEXT.md`](docs/CONTEXT.md). The rules a change must respect are in
  [`CLAUDE.md`](CLAUDE.md).

## Making a change

1. `make setup`, then `make doctor`. `make help` lists every target.
2. API changes start in `contract/openapi.yaml`. Never hand-edit generated code.
3. Trajectory changes update `contract/testdata/trajectory.json` and the tests together.
4. Run `make check` before you open a PR.
5. Label the PR `enhancement`, `bug`, `documentation` or `dependencies`. Release notes use it.

This is a public repo: no real names, real figures or local paths. Don't use `--no-verify`.
