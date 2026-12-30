# SDLC

Afloat is pre-scaffold: `BOOTSTRAP.md` §11 "Scaffold order" is the current spine, and it supersedes
anything below until the repo skeleton, the backend, and the frontend exist. Follow it in order;
don't skip ahead to a domain feature before its prerequisite step is green.

Once the scaffold is in place, the shape per change is:

**idea → grill (if it touches trajectory/money/the contract) → draft ADR or PRD edit → issue → build →
review → merge**

- **idea** — a feature or fix. Check it against `PRD.md` §4 (in/out) and §10 (non-goals) before
  spending time on it. If it's already out of scope, say so and stop.
- **grill** — for anything reshaping the trajectory calculation, money handling, auth, or
  `contract/openapi.yaml`: stress-test the plan with the `grill` agent / `grill-with-docs` skill before
  writing code. Skip this step for mechanical changes with an already-known shape.
- **draft ADR or PRD edit** — scaffold-wide calls go in `BOOTSTRAP.md`; backend-specific ones in
  `docs/adr/go/` (see that directory's `README.md` for the `draft` convention); scope changes
  go in `PRD.md`, dated in its change log.
- **change log** (`PRD.md` §13): one row a day, saying what changed and what was ruled in a sentence or
  two, with the issue and the document that holds the rule; the detail belongs in that document. When
  several PRs are open at once, none of them adds a row: the last PR of the batch adds them together, so
  that they do not conflict on one line (ruled 30 Dec 2026).
- **issue** — once there's an issue tracker (not yet decided — see `docs/agents/issue-tracker.md` once
  it exists), break the plan into vertical slices with `to-issues`.
- **build** — `builder` for mechanical work, `builder-deep` for the trust core (trajectory, money,
  auth, the contract itself). Say in the brief whether it changes the contract — see `CLAUDE.md` "One
  backend, one contract".
- **review** — `reviewer` checks the diff against the non-negotiables before it goes to the
  maintainer.

How far up this chain a change needs to start scales with how much it commits the project to a shape:
a copy fix doesn't need a grill session; a change to how the State model reads pace does.
