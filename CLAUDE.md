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
~/.config/felek/config.yaml      # llm, then optional: telegram, sandbox, defaults
~/.config/felek/.env             # optional, written by the user: secrets as NAME=value lines
~/.config/felek/skills/<skill>   # symlink to an added skill's folder, written by felek add/remove
~/.config/felek/serve.pid        # written by felek serve: its pid, locked while it runs
<anywhere>/<skill>/
  SKILL.md                       # the skill: instructions being refined
  ...                            # any helper files/scripts, any language
  felek/                         # everything felek owns; delete it and the skill is plain again
    config.yaml                  # schedule, scripts (run, max_output_kb, timeout_seconds, network, env), type, context, quiet, output, patch
    channel.yaml                 # written by felek: Telegram topic id
    run.lock                     # locked while a run is in progress
    runs/<YYYYMMDD-HHMM>/
      output.md                  # exactly what was delivered (or would have been, for a silent run)
      feedback.md                # user replies, appended with timestamps
      run.log                    # full prompt + transcript
      run.yaml                   # status, usage, trigger, delivered message ids
      items.yaml                 # type: filter only: each Item and its Verdict
```

- Global config: `--config` flag, else `~/.config/felek/config.yaml`. The `skills/` folder sits next to it.
- A skill's name is its folder name; two added skills can't share one.
- Secrets are env vars only; config refers to them by name (`api_key_env`, `token_env`, `scripts.env`). felek's own environment wins; else `.env` next to the config, read with the config on every load (so `serve` sees edits without a restart). `.env` lines: `NAME=value`, `#` comments, optional `export ` and quotes; a bad line fails the load, naming the line, never the value.
- Per-skill `felek/config.yaml` overrides global `defaults`.
- Run folder collision within the same minute gets a `-2` suffix.

## Run

Scripts first, then exactly one LLM call; no tools, no agent loop (ADR 0002). One adapter: OpenAI-compatible Chat Completions (`base_url`, `model`, `api_key_env`) (ADR 0001).

- Scripts: `scripts.run` runs in order, `sh -c` in the skill dir, sandboxed. Everything about scripts sits under `scripts:` (`run`, `max_output_kb`, `timeout_seconds`, `network`, `env`); `type`, `context` and the rest stay top-level. Non-zero exit, running past `scripts.timeout_seconds` (default 120) or stdout over `scripts.max_output_kb` (default 128) fails the run before the LLM call. stderr goes to `run.log` only, capped at 1 MB (truncated, never fails the run).
- Prompt: `SKILL.md` + context (default `[datetime]`, `context: []` for none) + a fixed line saying the scripts were already run (so a SKILL.md written for an agent that runs them itself still reads right) + each script's stdout in `<script-output command="...">` + fixed line "your final message is delivered to the user as-is". User message: `Run.`. The full prompt is logged in `run.log`.
- A script may read its own `felek/runs/` (memory, earlier feedback).
- `type: filter` (ADR 0004): the last script prints one JSON Item per line (`title`, optional `url`, optional `text` delivered if kept; other fields for the model only); earlier scripts' stdout is context as usual. The prompt lists the Items as `<item n="1">` and asks for a JSON array of `{n, reason, keep}` (reason first, so the model reasons before it decides) instead of the final line. A reply that isn't exactly one Verdict per Item fails the run; no Items means no LLM call. felek renders the Output: kept Items as `#n **title**`, url, text; then `> skipped` and `> #n title · reason` lines (collapsed in Telegram). Without a type, the model's reply is the Output.
- Fetch services (e.g. Jina Reader) are the script's business: it reads the key from `scripts.env` and calls the service itself. felek has no webscraper config.
- Every run sends exactly one message: the output, or `❌ <skill> failed: <reason>`. Logs are never sent.
- `quiet: true` (ADR 0005): a run with nothing to report sends nothing: a filter skill that kept no Item, or a skill without a type whose model replied empty (the prompt adds a line saying so). Failures are always sent. `run.yaml` records `silent: true`; without Feedback the run is unseen.
- `output: telegram` (default) delivers to the skill's Channel; `output: console` prints to stdout of `felek run` / `felek serve` and collects no feedback. Telegram is required only by skills that output to it.
- Missed schedules (machine off) are skipped. A tick while the skill is still running is skipped.

## Sandbox

bwrap on Linux. Required by default; global `sandbox: false` opts out and is recorded in `run.yaml`; `serve` and `run` warn on start, `felek ls` per skill with scripts.

Inside: skill dir read-only, private `/tmp`, read-only system dirs, no `$HOME`, network off unless the skill sets `scripts.network: true`. Env vars listed in the skill's `scripts.env` are passed to scripts and their values redacted from `run.log`, `output.md` and delivered messages.

## Channels

One Channel per skill, never shared. In Telegram: a forum topic in a private group, named after the skill, created by felek on first delivery (id stored in `felek/channel.yaml`).

- Reply to a message: attaches to that exact run (matched via `run.yaml`).
- Plain message in the topic: attaches to the skill's latest run.
- felek never replies to feedback.
- Label: a feedback line `+12` (Item 12 should be kept) or `-4` (should be skipped), optionally followed by a note (`+12, witty!`). Parsed from `feedback.md` when read; a later Label wins. Unlabeled Items count as correct, except in an unseen run (silent, no Feedback), where they count as unseen.

## CLI

#### felek serve
Daemon. Fires schedules, polls the messenger and appends feedback to `feedback.md`. Keeps no config in memory: each tick and each message re-reads it from disk, so edits apply within the minute and never trigger a run. One per config: it holds a flock on `serve.pid` (pid inside), so a second `serve` fails with the first one's pid; the kernel drops the lock on exit or crash, so the file is never stale. A run holds `felek/run.lock` the same way. A skill whose config turns invalid is not scheduled; `serve` posts `⚠️ <skill> is not scheduled until its config is fixed: <error>` to its Channel once per error (only if it has one), so it never goes quiet unnoticed. Telegram holds replies for 24 hours while `serve` is down; older ones are lost.

#### felek ls
Stateless. Lists added skills, schedule (or `manual`), next run, status and a summary of `felek/runs/` (`12 runs, 3 feedback, 2 unseen`: runs with a `feedback.md`, silent runs without one). STATUS is the last run's, or `undelivered`, `config error`, `error` (runs unreadable), `missing` (folder gone). Below the table, on stderr: `error:` lines with the details, then a `warning:` per unsandboxed skill, and one when a skill has a schedule but no `serve` holds `serve.pid`. Writes nothing. `--runs` lists each run instead: status, Feedback (a non-empty `feedback.md`) and seen (sent, or got Feedback). `--cm` shows the confusion matrix of filter skills, per skill or per run (precision, recall, TP/FP/FN/TN, unseen). `--path` shows each skill's folder (`~` for the home directory).

#### felek add \<path>
Adds the skill folder at path: a symlink in `skills/`. `serve` schedules it and collects its feedback. Adding it again is a no-op. Prints the schedule and next run, or `manual`, and the `serve` warning of `ls`.

#### felek remove \<skill>
Removes the symlink. The skill's folder, `felek/` included, is untouched.

#### felek run \<path>
Immediate run of the skill folder at path, added or not, through the same pipeline, delivered to the real Channel. `trigger: manual` in `run.yaml`. It does not add the skill.

#### felek patch \<skill> (post-alpha)
Sends `SKILL.md`, helper files and all feedback in `felek/runs/` to the LLM and shows a diff. `--apply` writes it and deletes the consumed runs. Opt-in auto-apply on an interval (e.g. `patch: {auto: 15d}`); a manual patch resets the clock. An auto-apply posts a one-line notice to the Channel. Undo is the user's version control; felek never commits.

## Configuration

`felek/config.yaml` is the only source of truth for a skill's schedule and settings. Edit it directly; there is no `cron` command.

to be refined but should look similar:
```yaml
schedule: "0 8 * * *"
scripts:
  run: [python scraper.py]
  network: true
type: filter
output: console
```

## Way of Working

Never do git commits. It is my way of checking your work, the git workspace is a pr to me. Just leave it as is.