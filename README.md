# felek - Tame your personal assistant for recurring tasks

<p align="center">
  <img src="assets/felek_summary.jpeg" alt="Project Summary as Example" width="600">
</p>

This diagram visualizes [our getting started example below](#example-get-started).

## Motivation

felek is a skill runner that allows you to continuously improve your agentic skills. While using your skills, you refine them until they do exactly what you want. No one can perfectly describe a skill the first time; it requires iterations. felek makes the process easy and straightforward.

LLMs are all about feedback, and the most crucial feedback is from us, humans.
There are many personal agents available but they all lack a streamlined way to incorporate human feedback, yet they are full of features you do not need.

Agentic systems tend to get stuck in loops and go off track in the absence of human feedback. For simpler tasks, a good output can be more reliably achieved in a single LLM call. The key is a well defined instruction (skill) for the LLM. felek will get you there.

felek is designed to tackle scheduled, async tasks. felek is complementary to agent harnesses like Claude Code, not a replacement: you develop skills in your preferred way, felek runs them on a schedule and collects your feedback, enabling you to further develop them.

## Features
- Quick to set up
- Minimal
  - Single Go executable, <30 MB
  - Light on hardware: <100 MB RAM
  - No database, no hidden state, only human-readable text files
- Sandboxed execution
- You are in complete control, no hidden operations
- Opinionated with sensible defaults

## Install

> [!NOTE]
> Current versions are **Linux only**. Support for macOS and Windows is planned on our [roadmap](ROADMAP.md).

On Linux, scripts run sandboxed with bubblewrap.

1. [Download the latest single-file binary](https://github.com/Berk-Tosun/felek/releases) for your architecture and make it executable:
   ```sh
   chmod +x /path/to/felek
   ```
2. install the `bubblewrap` package (`apt install bubblewrap`, `dnf install bubblewrap`, `pacman -S bubblewrap`).
3. Set up [the global config](#global-configfelekconfigyaml) 
4. For delivery to your phone, [set up Telegram](#telegram-setup). 
5. For scheduled runs, [run `felek serve` as a daemon](#run-felek-serve-as-a-daemon).

See example in the next section for a walkthrough.

### Alternatively Build from Source

Needs Go 1.27+. `CGO_ENABLED=0` builds a static binary that runs on any Linux.

```sh
CGO_ENABLED=0 go install github.com/Berk-Tosun/felek@latest
felek version
```

## Example (Get Started)

I want to set a tracker to catch concerts in my area.

**On my laptop**:

I create a new skill which describes that I like rock music and prefer to go to concerts on Fridays. With the help of Claude Code, I create a supplementary Python script as well; it scrapes a website I have been manually checking for events.

```
track-concerts/
  SKILL.md
  scraper.py
```

**On my home server**:
1. Transfer the newly created files to the home server (best to have a computer running 24/7 for scheduled tasks, not necessary).

> [!TIP]
> The workflow is flexible and up to you, I prefer doing development in my laptop. I deploy it in my server as I have tasks that run at midnight, when my laptop is off. Deploying in a server also guarantees that the feedback will be collected properly, for example telegram imposes a 24hour rule. If you are sticking with this example, I recommend using `rsync` for file transfers between your server and development environment.

2. [Install felek](#install)
3. Set up [LLM access](#global-configfelekconfigyaml) and [Telegram](#telegram-setup)
4. Add `track-concerts/felek/config.yaml`:
   ```yaml
   schedule: "0 8 * * *"
   scripts:
     run: [python scraper.py]
     network: true
   ```
5. Add the skill: `felek add track-concerts`
6. Run `nohup felek serve &`: it keeps running after I close the terminal, and its log goes to `nohup.out`

>[!TIP]
> See [daemonization](#run-felek-serve-as-a-daemon) once you are sold and commit to felek for long term use.

**On my mobile**:
1. Every day I receive my report in Telegram, in the `track-concerts` topic
2. I can reply to it as feedback. felek does not reply but listens and records

Day 1:
> felek: ...Eminem will be in your city on 25th September, Friday....
>
> me: That is great, I love Eminem.

Initially, I told it I like rock music only. However, it is not that simple; I take this as an opportunity to inform my assistant further on my preferences.

...

Day 8:
> felek: ...Iron Maiden will perform close to you, in Paris, on 16th October, Friday...
>
> me: I cannot easily travel to Paris on Fridays. For my favourite bands, if the trip is longer than 2 hours check whether they perform on Saturday, too.

Life is complex, the simple assumptions I have are not known to the LLM. Luckily, describing it once in a clean manner is often sufficient. Perhaps I can plan for Friday but Saturday will be preferable in this case.

**Back on my laptop**:

felek has been collecting my runs and feedback for many days now:
```
track-concerts/
  SKILL.md
  scraper.py
  felek/
    config.yaml
    channel.yaml
    runs/    <-- every run is recorded in detail
      20260901-0800/
        output.md
        feedback.md
        run.log
        run.yaml
      ...
      20260909-0800/
```
I have the complete history of agent runs and my feedback. I can go and inspect these files. Or preferably, simply call Claude Code: "Refine track-concerts skill, see my feedback to the outputs in felek/runs." I will quickly review the modifications... and I have an improved skill now, it will fit me better. As the last step, I delete `felek/runs/`, no need to keep them - any valuable information is integrated into the skill itself.

That is the end of the first iteration loop. I have actively used the skill and simultaneously improved it in an async way. This was a simplified example; felek can do more, keep reading.

## Layout - felek is modular

A skill is just a folder. felek keeps everything it owns in a `felek/` subfolder, so the skill stays portable: any harness can use it, and deleting `felek/` makes it a plain skill again.

```
~/.config/felek/config.yaml      # llm, telegram (optional), sandbox, defaults
~/.config/felek/.env             # your secrets: NAME=value lines (optional)
~/.config/felek/serve.pid        # managed by felek serve: its pid; one serve per config

~/anywhere/track-concerts/
  SKILL.md  scraper.py  ...      # the portable skill, any helper files
  felek/                         # felek's part, removable
    config.yaml                  # schedule, scripts, type, context, quiet, output
    channel.yaml                 # managed by felek: topic id
    run.lock                     # locked while a run is in progress
    runs/20261118-0800/
      output.md                  # exactly what was delivered
      feedback.md                # your replies
      run.log                    # full prompt and transcript
      run.yaml                   # status, usage, trigger
      items.yaml                 # filter skills: each item and the model's verdict
```

Every file is plain text. No database, no hidden state.

## CLI
```
felek - tame your personal assistant for recurring tasks

Usage:
  felek [--config <path>] <command>

Commands:
  serve            start the daemon: runs added skills, collects feedback
  ls [flags]       list skills: schedule, next run, status, runs, errors
    --runs         one line per run: status, feedback, seen
    --cm           show confusion matrix of filter skills: precision, recall
    --path         show each skill's folder
  add <path>       add the skill folder at path for felek serve
  remove <skill>   remove an added skill; its folder is untouched
  run <path>       run the skill folder at path now, like a scheduled run
  version          print the version

Flags:
  --config <path>  global config (default ~/.config/felek/config.yaml)
```

## Configuration

### Global: `~/.config/felek/config.yaml`

```yaml
llm:                               # any OpenAI-compatible Chat Completions API
  base_url: https://openrouter.ai/api/v1
  model: anthropic/claude-sonnet-5
  api_key_env: OPENROUTER_API_KEY  # name of the env var holding the key, never the key itself

telegram:                          # optional; needed by skills with output: telegram
  token_env: TELEGRAM_BOT_TOKEN    # name of the env var holding the bot token
  chat_id: -1001234567890          # a private group with Topics enabled

sandbox: true                      # default; `false` runs scripts unsandboxed

defaults:                          # any per-skill setting; a skill's own config wins
  scripts:
    network: true
```

#### Secrets

Keys and tokens never go in `config.yaml`, so you can share or commit your config and skills safely. It only names environment variables (`api_key_env`, `token_env`, and a skill's `scripts.env`); put their values in `~/.config/felek/.env`, next to the config, one per line:

```sh
OPENROUTER_API_KEY=sk-or-...
TELEGRAM_BOT_TOKEN=123456:ABC...
```

```sh
chmod 600 ~/.config/felek/.env   # readable only by you
```

Remember to keep this file private.

felek reads it with the config, so `felek serve` picks up a change within a minute, no restart needed. Prefer another way to inject secrets (shell `export`, systemd, Docker, a secrets manager)? That works too: a variable already set in felek's environment wins over `.env`, and the file is optional.

#### Telegram setup

1. **Bot**: message [@BotFather](https://t.me/BotFather), send `/newbot` and copy the token it gives you. Add it to `~/.config/felek/.env` as `TELEGRAM_BOT_TOKEN=...` (see [Secrets](#secrets)).
2. **Group**: create a new group (phone: compose icon → New Group; desktop: ☰ → New Group) and add your bot as its member. New groups are private by default. Then enable Topics: open the group, tap its name → Edit (desktop: ⋮ → Manage group) → Topics.
3. **Bot as admin**: in the same screen, Administrators → Add Admin → your bot, with "Manage Topics" on.
4. **`chat_id`**: send any message in the group, then look up the group's id (a negative number, starting with `-100`). 
   ```sh
   curl -s "https://api.telegram.org/bot<token>/getUpdates" | grep -o '"chat":{"id":-[0-9]*'
   ```
5. **Config**: add the `telegram:` section above with that `chat_id`.
6. **Try it**: `felek run path/to/skill`. On its first delivery, felek creates a topic named after the skill and posts the output there; every skill gets its own topic.

Replies are collected by `felek serve`. While it is down, Telegram holds them for up to 24 hours; replies older than that when `serve` comes back are lost (they stay visible in the chat, so you can copy them into `feedback.md` by hand). `felek ls` warns when `serve` is not running.

### Per skill: `<skill>/felek/config.yaml`

```yaml
schedule: "0 8 * * 5"     # when felek serve runs it. cron, local time: 5 fields, or @daily / @hourly / ...; omit for manual-only
scripts:                  # run before the LLM call, sandboxed
  run:                    # in order, `sh -c` in the skill dir
    - python scraper.py   # stdout goes into the prompt; stderr only into run.log (up to 1 MB)
  max_output_kb: 128      # stdout per script (default 128); more fails the run
  timeout_seconds: 120    # per script (default 120); longer fails the run
  network: true           # network access (default false)
  env: [SCRAPER_API_KEY]  # env vars passed to scripts; their values are redacted from run.log, output.md and messages
type: filter              # see "Filter skills" below; without a type, the model's reply is the output
context: [datetime]       # facts added to the prompt (default [datetime]; [] for none); datetime = current local date and time
quiet: true               # send nothing when there is nothing to report (empty reply, or a filter that kept nothing); failures are always sent
output: telegram          # telegram (default): the skill's topic, replies become feedback; console: printed to stdout of felek run / serve
```

Each setting replaces the default as a whole, also inside `scripts:` (`run: []` means no scripts).

Describing the skill in SKILL.md is rarely enough. It often needs to be supplemented by some custom scripts.

A felek run first executes the scripts, the script outputs are appended. Afterwards, felek makes the single LLM call with the SKILL.md and the combined outputs. The LLM reply is outputted to user.

Scripts must be reliable. A non-zero exit, a timeout or too much stdout (`max_output_kb`) fails the run before the LLM call. You get:

```
❌ <skill> failed: script "python scraper.py" exited 1: <last stderr line>
```

### Filter skills

Most recurring tasks pick a few items out of many: concerts, news, entries. With `type: filter`, the last script has to generate a standardized output: it prints one JSON item per line:

```json
{"title": "Iron Maiden", "url": "https://...", "text": "Friday, Paris", "venue": "..."}
```

`title` and `text` fields are required. `text` is what you get if the item is kept (a preview, say); other fields are flexible and for the LLM only. The model only decides to keep or skip, with a reason, and felek writes the message: the kept items, then the skipped ones, one line each (collapsed in Telegram):

```
#1 **Iron Maiden**
https://...
Friday, Paris

> skipped
> #2 Celine Dion · pop
```

This way you can correct all error kinds, both False Positive and False Negatives. In your feedback, use following:

`-1` (bad result, should have been skipped)

`+2` (bad result, should have been included), optionally with a note: `+2, she covers AC/DC now`.

Items you don't mention count as correct, and `felek ls --cm` shows [precision and recall](https://en.wikipedia.org/wiki/Precision_and_recall) over the runs in `felek/runs/`. A `quiet` run that sent nothing and got no feedback is the exception: you never saw its items, so they count as unseen.

## Run `felek serve` as a daemon

Schedules fire and feedback is collected only while `felek serve` runs. A systemd user service keeps it running: it restarts after a crash, starts on boot and needs no root. Save as `~/.config/systemd/user/felek.service`:

```ini
[Unit]
Description=felek serve

[Service]
ExecStart=%h/.local/bin/felek serve
Restart=on-failure
RestartSec=1min
# a run interrupted by a stop still sends its ❌ message; give it time
TimeoutStopSec=3min

[Install]
WantedBy=default.target
```

`%h` is your home directory; point `ExecStart` at wherever your `felek` binary is (`go install` puts it in `~/go/bin`). For a config elsewhere, add `--config /path/to/config.yaml` before `serve`.

```sh
systemctl --user daemon-reload
systemctl --user enable --now felek   # start now and on every login
loginctl enable-linger                # keep it running when you are logged out, and start at boot
journalctl --user -u felek -f         # follow its log
```

Edits to `config.yaml`, `.env` and skills apply within a minute, no restart needed; restart only after replacing the binary: `systemctl --user restart felek`. On stop, a run in progress is cancelled and reported as `❌ <skill> failed: interrupted (felek stopped)`. `felek ls` warns when no `serve` is running.

No systemd? `nohup felek serve >> ~/felek.log 2>&1 &` keeps it running after you close the terminal, but not across reboots.

## The Project Name - felek

> Açmadı gönlüm **felek** tâ bağrumı kan etmedi\
> Kalmadı hurrem meni tâ zâr ü giryân etmedi
>
> Fuzuli

Felek is often personified in Turkish folklore and literature as a fickle, sometimes cruel force that controls human luck. However, the difficulties laid out by felek are not about senseless suffering; it's a reminder of the fleeting nature of the world. Another positive perspective is earning the ultimate maturity and resilience as one overcomes the challenges of felek. That is why we use this name, felek gets you battle-tested skills.

Western culture mirrors these concepts through the allegorical figures of Lady Fortune and the Wheel of Fortune.

## License

[MIT](LICENSE)
