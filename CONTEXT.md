# felek

A runner for scheduled LLM skills that collects user feedback on each run so the skill can be refined over time.

## Language

**Skill**:
A directory holding a `SKILL.md` (the instructions being refined), optional per-skill settings, and any helper files the user chooses (scripts in any language, data, etc.).
_Avoid_: task, job, skill.py

**Run**:
One execution of a Skill: its Scripts run, then one LLM call produces the Output.
_Avoid_: job, execution, session

**Script**:
A command a Skill declares to run, sandboxed, before the LLM call; its stdout is given to the model. Scripts are expected to be mature: one that fails fails the Run.
_Avoid_: tool, hook, pre-step

**Context**:
Facts given to the model at the start of each Run (e.g. current date and time). `datetime` is on by default; a Skill can declare its own list or none.
_Avoid_: preamble, injection

**Output**:
The final message a Run delivers to the user.
_Avoid_: report, result

**Feedback**:
The user's replies attached to one specific Run's Output.
_Avoid_: note, reply, comment

**Run history**:
The record of a Skill's past Runs, with their Outputs and Feedback, kept inside the Skill. Deleting it resets what future Runs can see.
_Avoid_: logs, archive

**Messenger**:
An external messaging integration that carries Outputs to the user and Feedback back (e.g. Telegram).
_Avoid_: channel, provider, integration

**Channel**:
A Skill's own space inside a Messenger (in Telegram, a forum topic). Exactly one Channel per Skill, never shared.
_Avoid_: topic, chat

**Skill type**:
What felek does with a Skill's script output, set by `type:` in its config. Without one, `SKILL.md` controls the whole Output. `filter`: the last Script lists Items, the model keeps or skips each one.
_Avoid_: mode, kind

**Item**:
One entry a filter Skill's last Script lists, as one JSON line; its handle is its position (`#1`, `#2`, ...).
_Avoid_: entry, record, candidate

**Verdict**:
The model's decision on one Item: keep or skip, with a short reason.
_Avoid_: decision, score, classification

**Label**:
The user's correction of one Verdict, a Feedback line starting with `+12` (should be kept) or `-4` (should be skipped), optionally followed by a note. An Item without a Label counts as correctly judged.
_Avoid_: tag, vote, rating

**Added skill**:
A Skill registered with `felek add`: `serve` runs it on schedule and collects its Feedback. Skills themselves live anywhere; felek only keeps a symlink to each.
_Avoid_: installed, enabled, skills directory, vault
