# Quiet skills may send nothing

Every Run sends exactly one message by default, so the user always knows the Skill ran. A Skill that watches for something rare (a price drop, a funny entry) then sends noise on most days, so `quiet: true` lets it send nothing when there is nothing to report: a filter Skill that kept no Item, or a Skill without a type whose model replied with an empty message (the prompt says so). Failures are always sent; a quiet Skill must never fail silently.

## Consequences

- A silent Run still writes `output.md` (for a filter Skill, the skipped Items, so false negatives can be labeled) and `silent: true` in `run.yaml`; `felek ls` notes it. Its unlabeled Items were never seen, so the confusion matrix counts them as unreviewed, not as correct: silence is agreement only when something was sent.
- Feedback on a silent Run goes in as a plain message in the Channel, which attaches to the latest Run.
