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
    config.yaml                  # schedule, budget, tools, context, network, env, patch
    channel.yaml                 # written by felek: Telegram topic id
    runs/<YYYYMMDD-HHMM>/
      output.md                  # exactly what was delivered
      feedback.md                # user replies, appended with timestamps
      agent.log                  # full prompt + transcript
      run.yaml                   # status, usage, trigger, delivered message ids
```

- Global config: `--config` flag, else `~/.config/felek/config.yaml`.
- Secrets are env vars only; config refers to them by name (`api_key_env`, `token_env`).
- Per-skill `felek/config.yaml` overrides global `defaults`.
- Run folder collision within the same minute gets a `-2` suffix.

## Run

felek's own minimal agent loop (ADR 0001). One adapter: OpenAI-compatible Chat Completions (`base_url`, `model`, `api_key_env`).

- Prompt: `SKILL.md` + declared context (e.g. `datetime`) + fixed line "your final message is delivered to the user as-is". User message: `Run.`. The full prompt is logged in `agent.log`.
- Tools declared per skill: `read_file`, `exec`. No write tool. The agent may read its own `felek/runs/` (memory, early feedback).
- Budget: max LLM calls and max tokens. Exceeding either ends the run.
- Every run sends exactly one message: the output, or `❌ <skill> failed: <reason>`. Logs are never sent.
- Missed schedules (machine off) are skipped. A tick while the skill is still running is skipped.

## Sandbox

bwrap on Linux. Required by default; global `sandbox: false` opts out and is recorded in `run.yaml` and flagged by `felek ls`.

Inside: skill dir read-only, private `/tmp`, read-only system dirs, no `$HOME`, network off unless the skill sets `network: true`. Env vars listed in the skill's `env:` are passed through and their values redacted from `agent.log`, `output.md` and delivered messages.

## Channels

One Channel per skill, never shared. In Telegram: a forum topic in a private group, named after the skill, created by felek on first delivery (id stored in `felek/channel.yaml`).

- Reply to a message: attaches to that exact run (matched via `run.yaml`).
- Plain message in the topic: attaches to the skill's latest run.
- felek never replies to feedback.

## CLI

#### felek serve
Daemon. Fires schedules, polls the messenger and appends feedback to `feedback.md`. fsnotify reloads config on change; it never triggers a run.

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
budget: { max_calls: 5 }
tools: [exec]
context: [datetime]
network: true
```