# Filter is a Skill type felek runs itself

Most Skills turn a list from a script into a shorter list for the user. When the model writes that list freely, the user only sees what it kept, so Feedback can flag false positives but never false negatives. A Skill with `type: filter` hands the whole list to felek instead: its last Script prints one JSON Item per line (`title`, optional `url`, optional `text` delivered if kept; any other field is for the model only), the model returns only a Verdict (reason, then keep, so it reasons before it decides) per Item, and felek renders the Output with the skipped Items listed, one line each, so a Label in Feedback (`+12` should be kept, `-4` should not, optionally followed by a note) can correct either kind of mistake. Unlabeled Items count as correct (in a Run the user never saw, unseen instead; see ADR 0005), which turns each Run into a confusion matrix that `felek ls --cm` sums over `felek/runs/`. This supersedes ADR 0003; a Skill without a type keeps full control of its Output.

## Considered Options

- Keep it a convention (ADR 0003): the model lists what it skipped by itself. No felek code, but every Skill re-invents the format, the model still rewrites delivered text, and nothing can count mistakes.
- One Messenger message per Item with buttons: breaks one message per Run.
- Store Labels when serve receives them: a second write path; parsing `feedback.md` when reading keeps it a plain log.

## Consequences

- One LLM call still (ADR 0002); a reply that isn't one valid Verdict per Item fails the Run.
- The script owns what is delivered (`text`, e.g. a preview); the model only judges.
- `items.yaml` in the Run folder records each Item and Verdict; Labels stay in `feedback.md`. Deleting consumed Runs (e.g. after a patch) resets the matrix.
