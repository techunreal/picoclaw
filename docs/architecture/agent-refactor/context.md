# Context

## What this document covers

This document makes explicit the boundaries of context management in the agent loop:

- what fills the context window and how space is divided
- what is stored in session history vs. built at request time
- when and how context compression happens
- how token budgets are estimated

These are existing concepts. This document clarifies their boundaries rather than introducing new ones.

---

## Context window regions

The context window is the model's total input capacity. Four regions fill it:

| Region | Assembled by | Stored in session? |
|---|---|---|
| System prompt | `BuildMessages()` — static + dynamic parts | No |
| Summary | The `ContextManager` stores it; `BuildMessages()` injects it | Separate from history |
| Session history | User / assistant / tool messages | Yes |
| Tool definitions | Provider adapter injects at call time | No |

`MaxTokens` (the output generation limit) must also be reserved from the total budget.

The available space for history is therefore:

```
history_budget = ContextWindow - system_prompt - summary - tool_definitions - MaxTokens
```

---

## ContextWindow vs MaxTokens

These serve different purposes:

- **MaxTokens** — maximum tokens the LLM may generate in one response. Sent as the `max_tokens` request parameter.
- **ContextWindow** — the model's total input context capacity.

These were previously set to the same value, which caused the summarization threshold to fire either far too early (at the default 32K) or not at all (when a user raised `max_tokens`).

Current default when not explicitly configured: `ContextWindow = MaxTokens * 4`.

---

## Session history

Session history stores only conversation messages:

- `user` — user input
- `assistant` — LLM response (may include `ToolCalls`)
- `tool` — tool execution results

Session history does **not** contain:

- System prompts — assembled at request time by `BuildMessages`
- Summary content — kept by the `ContextManager`, injected by `BuildMessages`

This distinction matters: any code that operates on session history — compression, boundary detection, token estimation — must not assume a system message is present.

---

## Turn

A **Turn** is one complete cycle:

> user message -> LLM iterations (possibly including tool calls) -> final assistant response

This definition comes from the agent loop design (#1316). In session history, Turn boundaries are identified by `user`-role messages.

A summary normally takes whole Turns. Inside a long Turn it takes whole steps, so an assistant message with `ToolCalls` is never separated from its `tool` results.

---

## Summaries

A chat is not touched until its prompt is too long, or until the user asks for it with `/compact`. The code is in `compaction.go` and `summary_request.go`.

`contextRoom` has the two sizes that count:

- `usable`: `ContextWindow - MaxTokens`
- `limit`: `summarize_token_percent` percent of `usable`

`fitContext` runs before **every** LLM call of a Turn, so a Turn that reads a lot is also summarized while it runs. Above `limit`:

1. `choose` picks the messages that go: all but the present message and the two Turns before it. What stays may have at most 10% of `usable` and 20,000 tokens; older Turns go first, then the older tool steps of the newest Turn. A tool call and its results always go together.
2. `summarize` asks the model of the chat, and no other one, for one summary. The request has the same start as the chat (system message, tools, history), so a server can use its cache, and the instruction comes last. Messages that do not fit into one request are summarized in parts. The earlier summary is part of the new one. A tool call in the answer is not run, and reasoning is not part of the summary.
3. `apply` stores the summary with the `ContextManager` and rebuilds the prompt.

When two tries bring no summary, nothing is left out as long as the prompt fits into `usable`. It is tried again when the prompt has grown by 5% of `usable`. Only when it does not fit, the oldest Turns are left out, and the user is told.

`recoverContext` does the same after a provider refused the prompt as too long. `isContextLengthError` (`context_error.go`) decides that: errors about the length of the prompt always count, errors about `max_tokens`, other settings or limits per minute never do, and for vague words such as "token limit" the size of the prompt decides. When the request for the summary fails for another reason and the prompt fits by our count, nothing is left out. It reads the whole message of the server and its code (`providers.ErrorText`), not the part that people see and nothing else of the answer, which can repeat the request. A full graphics card (`providers.IsGraphicsCardFull`) is never about the length: `llm_wait.go` waits for it, as for `Retry-After`.

When neither the settings nor the server say how large the context is, `contextGuess` (`context_guess.go`) keeps asking: before a turn, at most once a minute and for one second, and once after an answer. The size only changes while no turn of the agent runs.

The messages stay in the session. A `ContextManager` only knows which of them a summary stands for: seahorse in its database, the legacy one in the `.meta.json` of the session, and both only in memory for an incognito chat. Regenerate and edit drop a summary that also stands for the replaced answer, and what it was made of comes back.

---

## Token estimation

Estimation uses a heuristic of ~2.5 characters per token (`chars * 2 / 5`).

`estimateMessageTokens` counts:

- `Content` (rune count, for multibyte correctness)
- `ReasoningContent` (extended thinking / chain-of-thought)
- `ToolCalls` — ID, type, function name, arguments
- `ToolCallID` (tool result metadata)
- Per-message overhead (role label, JSON structure)
- `Media` items — flat per-item token estimate, added directly to the final count (not through the character heuristic, since actual cost depends on resolution and provider-specific image tokenization)

`estimateToolDefsTokens` counts tool definition overhead: name, description, JSON schema of parameters.

The estimate is corrected with the prompt size that the model reports (`token_scale.go`), for each model, within limits and with 5% to spare. The meter in the chat (`contextUsage`) uses the same count.

---

## Known gaps

- **A model that reports no usage is counted by the heuristic alone.** Image tokens depend on the provider and are only a flat number.
- **`/btw` does not check the size.** Directly after a change to a much smaller model it can be refused.

---

## What this document does not cover

- How `AGENT.md` frontmatter configures context parameters — that is part of the Agent definition work
- How the context builder assembles context in the new architecture — that is upcoming work
- How compression events surface through the event system — that is part of the event model (#1316)
- Subagent context isolation — that is a separate track
