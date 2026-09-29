# Own minimal agent loop over an OpenAI-compatible API

_The agent loop is superseded by ADR 0002 (scripts, then one call). The single OpenAI-compatible adapter stands._

felek runs skills with its own small agent loop instead of shelling out to an existing harness (Claude Code, codex, ...). felek is complementary to those harnesses, not a replacement: you write and refine skills with them, felek runs them unattended. Owning the loop is what makes hard budgets, sandboxed tools, a fully logged prompt and a single small binary possible.

The loop speaks one API: OpenAI-compatible Chat Completions. One adapter reaches most hosted models (directly or via OpenRouter) and local servers (Ollama, vLLM, llama.cpp) through `base_url`.

## Considered Options

- Shell out to an agent CLI: nearly free to build, same behaviour as the authoring harness, but budgets depend on that CLI's flags and the single-binary / low-RAM promise breaks.
- Anthropic Messages API: native prompt caching and tool use, but reaches Claude only.

## Consequences

- A skill may behave slightly differently under felek than in the harness it was written with.
- Anthropic-native features (prompt caching) are not used.
