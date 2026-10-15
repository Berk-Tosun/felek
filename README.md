# felek - Tame your personal assistant for recurring tasks

## Motivation

LLMs are all about feedback, and the most crucial feedback is from us, humans.
There are many personal agents available but they all lack
a streamlined way to incorporate human feedback.

Agentic systems tend to get stuck in loops and go off track in the absence of human feedback. For simpler tasks, a good output can be more reliably achieved in a single LLM call. The key is a well defined instruction (skill) for the LLM.

felek is a skill runner that allows you to continuously improve your agentic skills. While using your skills, you refine them until they do exactly what you want. No one can perfectly describe a skill the first time; it requires iterations. felek makes the process easy and straightforward.

Refining skills is simple in a development environment, you can correct it right then and no extra tooling like felek is required. felek is designed to tackle scheduled, async tasks. felek is complementary to agent harnesses like Claude Code, not a replacement: you develop skills in your preferred way, felek runs them on a schedule and collects your feedback, enabling you to further develop them.

## Features
- Quick to set up
- Minimal
  - Single Go executable, <30 MB
  - Light on hardware: <100 MB RAM
  - No database, no hidden state, only human-readable text files
  - Easy and fast to set up
- Sandboxed execution
- You are in complete control, no hidden operations
- Opinated with sensible defaults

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
1. Transfer the newly created files to the home server (best to have a computer running 24/7 for scheduled tasks, not necessary)
2. Install felek
3. Set up LLM access and Telegram
4. Add `track-concerts/felek/config.yaml`:
   ```yaml
   schedule: "0 8 * * *"
   scripts: [python scraper.py]
   context: [datetime]
   network: true
   ```
5. Run `felek serve`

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
    runs/    <-- everyone run is recorded in detail
      20260901-0800/
        output.md
        feedback.md
        run.log
        run.yaml
      ...
      20260909-0800/
```
I have the complete history of agent runs and my feedback. I can go and inspect these files. Or preferably, simply call Claude Code: "Refine track-concerts skill, see my feedback to the outputs in felek/runs." I will quickly review it... and I have an improved skill now, it will fit me better. As the last step, I delete `felek/runs/`, no need to keep them - any valuable information is integrated into the skill itself.

That is the end of the first iteration loop. I have actively used the skill and simultaneously improved it in an async way. This was a simplified example; felek can do more, see full documentation.

## Layout - felek is modular

A skill is just a folder. felek keeps everything it owns in a `felek/` subfolder, so the skill stays portable: any harness can use it, and deleting `felek/` makes it a plain skill again.

```
~/.config/felek/config.yaml      # llm, telegram (optional), webscraper (optional), defaults, sandbox

~/anywhere/track-concerts/
  SKILL.md  scraper.py  ...      # the portable skill, any helper files
  felek/                         # felek's part, removable
    config.yaml                  # type, schedule, scripts, context, network, env
    channel.yaml                 # managed by felek: Topic id
    runs/20261118-0800/
      output.md                  # exactly what was delivered
      feedback.md                # your replies
      run.log                    # full prompt and transcript
      run.yaml                   # status, usage, trigger
      items.yaml                 # filter skills: each item and the model's verdict
```

Every file is plain text. No database, no hidden state. Secrets live in environment variables only; configs refer to them by name.
## CLI
```
felek - tame your personal assistant for recurring tasks

Usage:
  felek [--config <path>] <command>

Commands:
  serve          run schedules, collect feedback
  ls             list skills, schedule, next run, last status, config errors
  add <path>     add the skill folder at path: serve schedules it, collects its feedback
  remove <skill> remove an added skill; its folder is untouched
  run <path>     run the skill folder at path now, delivered like a scheduled run

Flags:
  --config <path>  global config (default ~/.config/felek/config.yaml)
  --version        print the version
```

Install: `go install github.com/Berk-Tosun/felek@latest` (Go 1.27+). Linux needs `bwrap` (package `bubblewrap`) for the sandbox.

## Configuration

Unknown keys are errors, so typos show up in `felek ls` instead of being silently ignored.

### Global: `~/.config/felek/config.yaml`

```yaml
llm:                               # any OpenAI-compatible Chat Completions API
  base_url: https://openrouter.ai/api/v1
  model: anthropic/claude-sonnet-5
  api_key_env: OPENROUTER_API_KEY  # name of the env var holding the key, never the key itself

telegram:                          # optional; needed by skills with output: telegram (the default)
  token_env: TELEGRAM_BOT_TOKEN    # name of the env var holding the bot token
  chat_id: -1001234567890          # a private group with Topics enabled

webscraper:                        # optional fetch service for scripts of skills with webscraper: true
  url: https://r.jina.ai/{url}       # {url} is left for the script to fill in; {api_key} is filled in by felek
  api_key_env: JINA_API_KEY          # optional
  headers:
    Authorization: Bearer {api_key}

sandbox: true                      # default; `false` runs scripts unsandboxed, recorded in run.yaml and flagged by `felek ls`

defaults:                          # any per-skill setting below; a skill's own config wins
  context: [datetime]
```

Telegram setup: create a group, enable Topics, add the bot (from @BotFather) and make it an admin with "Manage Topics". felek creates one topic per skill on first delivery. To find `chat_id`, send a message in the group and open `https://api.telegram.org/bot<token>/getUpdates`.

### Per skill: `<skill>/felek/config.yaml`

Optional. Without it the skill uses the defaults and runs only via `felek run`.

```yaml
schedule: "0 8 * * 5"     # cron, local time: 5 fields, or @daily / @hourly / ...; omit for manual-only
scripts:                  # run in order before the LLM call: `sh -c` in the skill dir, sandboxed, 2 min timeout
  - python scraper.py     # stdout goes into the prompt; stderr only into run.log (up to 1 MB)
type: filter              # see "Filter skills" below; without a type, the model's reply is the output
max_output_kb: 128        # stdout per script (default 128); more fails the run
context: [datetime]       # facts added to the prompt; datetime = current local date and time
network: true             # network access for scripts (default false)
env: [SCRAPER_API_KEY]    # env vars passed to scripts; their values are redacted from run.log, output.md and messages
webscraper: true          # scripts get FELEK_WEBSCRAPER_URL and FELEK_WEBSCRAPER_HEADERS ("Name: value" lines); needs network: true
                          # or a mapping adding headers to the global ones ("" drops one):
                          # webscraper: {headers: {X-Return-Format: html}}
quiet: true               # send nothing when there is nothing to report (empty reply, or a filter that kept nothing); failures are always sent
output: telegram          # telegram (default): the skill's topic, replies become feedback; console: printed to stdout of felek run / serve
```

Each setting replaces the default as a whole (`scripts: []` means no scripts).

A run is: scripts, then exactly one LLM call, whose answer is delivered. There are no tools and no agent loop, so any model works, with full reasoning. Scripts are expected to be mature: a non-zero exit, a timeout or more stdout than `max_output_kb` fails the run before the LLM is called, and you get `❌ <skill> failed: script "python scraper.py" exited 1: <last stderr line>`. Improve the script, not the prompt, when the data is wrong. A script that needs past runs (e.g. to skip what it already reported) can read `felek/runs/`.

### Filter skills

Most recurring tasks pick a few items out of many: concerts, news, entries. With `type: filter`, the last script has to generate a standardized output: it prints one JSON item per line:

```json
{"title": "Iron Maiden", "url": "https://...", "text": "Friday, Paris", "venue": "..."}
```

`title` is required; `text` is what you get if the item is kept (a preview, say); other fields are flexible and for the LLM only. The model only decides to keep or skip, with a reason, and felek writes the message: the kept items, then the skipped ones, one line each (collapsed in Telegram):

```
#1 **Iron Maiden**
https://...
Friday, Paris

> skipped
> #2 Celine Dion · pop
```

So you can correct both kinds of mistakes. Reply `-1` (should not be here) or `+2` (should be), optionally with a note: `+2, she covers AC/DC now`. Items you don't mention count as correct, and `felek ls` shows precision and recall over the runs in `felek/runs/`.

## The Project Name - felek

> Açmadı gönlüm **felek** tâ bağrumı kan etmedi\
> Kalmadı hurrem meni tâ zâr ü giryân etmedi
>
> Fuzuli

In Ottoman and Islamic cosmology, felek refers to the concentric, revolving spheres of the heavens. Because these spheres rotate with absolute mathematical precision, the felek was viewed as the primary machine running the cosmic clock. Every tick of time, every day passed, and every event that occurred was recorded by its revolutions.

Felek is often personified in Turkish folklore and literature as a fickle, sometimes cruel force that controls human luck. However the difficulties laid out by felek are not about senseless suffering; it’s a reminder of the fleeting nature of the world. A popular positive perspective is earning the ultimate maturity and resilience as one overcomes the challenges of felek.

Western culture mirrors these concepts through the allegorical figures of Lady Fortune and the Wheel of Fortune.

## License

[MIT](LICENSE)
