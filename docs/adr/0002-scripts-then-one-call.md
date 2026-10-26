# Scripts first, then one LLM call

A Run no longer gives the model tools. felek runs the Skill's declared scripts in the sandbox, puts their stdout into the prompt and makes exactly one LLM call. Recurring tasks rest on mature scripts: when feedback shows the data is wrong or incomplete, the script is fixed in a controlled way (with a harness like Claude Code), not worked around by the model at run time. This supersedes the agent loop of ADR 0001; the single OpenAI-compatible Chat Completions adapter stands.

## Considered Options

- Keep the tool loop (`read_file`, `exec`) next to scripts: lets the model fetch more on its own, but costs a loop, a Budget and tool calling, which some models only allow without reasoning (OpenAI's Luna models over Chat Completions).

## Consequences

- No Budget: one call per Run, prompt bounded by `scripts.max_output_kb` per script (default 128 KB).
- A failing script (non-zero exit, timeout, too much output) fails the Run before the LLM is called.
- A Skill that needs past Runs reads `felek/runs/` from its own script.
- A SKILL.md may still tell an agent to run its scripts, so the same Skill works in an agent harness. The prompt says the commands in `<script-output>` were already run and to use their output instead.
- Open-ended tasks that need exploration are out of scope; they belong in an agent harness.
