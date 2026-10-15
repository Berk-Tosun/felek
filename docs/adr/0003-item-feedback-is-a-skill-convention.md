---
status: superseded by ADR-0004
---

# Item feedback is a skill convention, not a felek feature

For an Output that lists items, Feedback on single items ("12 good, 4 bad") works by convention: the Skill's script gives each item a stable id (e.g. a rank), and `SKILL.md` tells the model to prefix each item in the Output with it. felek parses neither script output nor Feedback; `output.md` and `feedback.md` sit side by side in the Run folder, which is enough to resolve the ids later.

## Considered Options

- felek parses a collection of items from script stdout: needs a schema and id rules for scripts in any language, and still numbers the wrong thing, since the model filters what the user sees.
- Item mode, where the script prints items as JSON lines, the model returns only the chosen ids and felek renders the Output: removes the model's formatting failure paths, but adds a script contract, a second Output path and new config, which is too much for the minimalist core.
- One Messenger message per item, replies attach to an item: breaks one message per Run and needs per-item message ids in `run.yaml`.

## Consequences

- No felek code: a Skill opts in through its own script and `SKILL.md`.
- Source ids instead of 1..N keep the same number in `output.md`, `run.log` and the source, and gaps show what the model filtered out.
- A single-report Output gets Feedback on the whole Output only.
