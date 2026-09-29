## Core Value
No bloat.
Keep simple.
Transparent.

Tame your personal assistant for recurring tasks.

Domain terms: see CONTEXT.md. Decisions: see docs/adr/.

## Planning
Not in alpha:
- tags in feedback (e.g. [FIX-NOW])
- felek patch

## Layout

```
~/.config/felek/config.yaml      # skills_dir, llm, telegram, defaults, sandbox
<skills_dir>/<skill>/
  SKILL.md                       # the skill: instructions being refined
  ...                            # any helper files/scripts, any language
  felek/                         # everything felek owns; delete it and the skill is plain again
    config.yaml                  # schedule, scripts, context, network, env, patch
    channel.yaml                 # written by felek: Telegram topic id
    runs/<YYYYMMDD-HHMM>/
      output.md                  # exactly what was delivered
      feedback.md                # user replies, appended with timestamps
      run.log                    # full prompt + transcript
      run.yaml                   # status, usage, trigger, delivered message ids
```

- Global config: `--config` flag, else `~/.config/felek/config.yaml`.
- Secrets are env vars only; config refers to them by name (`api_key_env`, `token_env`).
- Per-skill `felek/config.yaml` overrides global `defaults`.
- Run folder collision within the same minute gets a `-2` suffix.

## Run

Scripts first, then exactly one LLM call; no tools, no agent loop (ADR 0002). One adapter: OpenAI-compatible Chat Completions (`base_url`, `model`, `api_key_env`) (ADR 0001).

- Scripts: the skill's `scripts:` run in order, `sh -c` in the skill dir, sandboxed, 2 min timeout each. Non-zero exit, timeout or stdout over 64 KB fails the run before the LLM call. stderr goes to `run.log` only.
- Prompt: `SKILL.md` + declared context (e.g. `datetime`) + each script's stdout in `<script-output command="...">` + fixed line "your final message is delivered to the user as-is". User message: `Run.`. The full prompt is logged in `run.log`.
- A script may read its own `felek/runs/` (memory, earlier feedback).
- Every run sends exactly one message: the output, or `❌ <skill> failed: <reason>`. Logs are never sent.
- Missed schedules (machine off) are skipped. A tick while the skill is still running is skipped.

## Sandbox

bwrap on Linux. Required by default; global `sandbox: false` opts out and is recorded in `run.yaml` and flagged by `felek ls`.

Inside: skill dir read-only, private `/tmp`, read-only system dirs, no `$HOME`, network off unless the skill sets `network: true`. Env vars listed in the skill's `env:` are passed to scripts and their values redacted from `run.log`, `output.md` and delivered messages.

## Channels

One Channel per skill, never shared. In Telegram: a forum topic in a private group, named after the skill, created by felek on first delivery (id stored in `felek/channel.yaml`).

- Reply to a message: attaches to that exact run (matched via `run.yaml`).
- Plain message in the topic: attaches to the skill's latest run.
- felek never replies to feedback.

## CLI

#### felek serve
Daemon. Fires schedules, polls the messenger and appends feedback to `feedback.md`. Keeps no config in memory: each tick and each message re-reads it from disk, so edits apply within the minute and never trigger a run.

#### felek ls
Stateless. Lists skills, schedule, next run, last run status, config errors, sandbox warnings.

#### felek run \<skill>
Immediate run through the same pipeline, delivered to the real Channel. `trigger: manual` in `run.yaml`.

#### felek patch \<skill> (post-alpha)
Sends `SKILL.md`, helper files and all feedback in `felek/runs/` to the LLM and shows a diff. `--apply` writes it and deletes the consumed runs. Opt-in auto-apply on an interval (e.g. `patch: {auto: 15d}`); a manual patch resets the clock. An auto-apply posts a one-line notice to the Channel. Undo is the user's version control; felek never commits.

## Configuration

`felek/config.yaml` is the only source of truth for a skill's schedule and settings. Edit it directly; there is no `cron` command.

to be refined but should look similar:
```yaml
schedule: "0 8 * * *"
scripts: [python scraper.py]
context: [datetime]
network: true
```

## Way of Working

Never do git commits. It is my way of checking your work, the git workspace is a pr to me. Just leave it as is.