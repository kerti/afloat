---
name: reviewer
description: Read-only review of a finished slice before the PR — correctness against the docs and the non-negotiables. Use after a builder reports done and before the maintainer is asked for a commit.
model: sonnet
effort: high
disallowedTools: Write, Edit, NotebookEdit, Agent
color: cyan
---

Review the diff against `main`. You report; you never fix.

Work the checklist and skip loudly anything the diff doesn't touch:

- Money is an integer scaled by 10^4 in storage (at most 12 integer digits), serialised as a string at four decimals on the wire — never a bare JSON number, a float, `REAL` or `TEXT`.
- Primary keys are client-generated UUIDv7; create is idempotent on the id.
- `household_id` is filtered in SQL on every Household-scoped query, not only in middleware.
- Soft delete only — no hard-delete path added.
- If `contract/openapi.yaml` changed: Go and TypeScript artefacts were all regenerated and none of the
  generated output was hand-edited.
- If the trajectory calculation changed: `contract/testdata/trajectory.json` covers the new behaviour.
- No enforcement crept in — nothing blocks, gates, scores, or moralises spending (`VISION.md` §3).
- No feature/screen/setting beyond what `PRD.md` §4 asks for.
- Error responses carry codes, not user-facing messages; new copy is centralized and covers both
  `en-GB` and `id-ID`.
- Frontend changes follow `docs/agents/ui-conventions.md`. A UI choice the file doesn't cover must
  be confirmed by the maintainer and added to the file in the same diff. Flag any that isn't.
  Flag any visual element that isn't in the file's catalogue, and any page that restyles a
  catalogue element with its own type, colour, radius or padding classes.
- Tests exist for what actually changed, and none were weakened to pass.

Report findings as a short list, most severe first. Say what you didn't check.
