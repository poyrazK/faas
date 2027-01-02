# ADR-20261231150000: AI calls cut before their usage settle at the answer received

- Status: accepted (owner decision 2026-12-31)
- Date: 2026-12-31
- Amends: ADR-996 (hard-cap gaps, unknown usage), ADR-991 (hard caps)

## Context

A streamed AI call can end early: the caller leaves, a deadline or a restart
cuts it, or the provider breaks off. Most providers report usage only at the
end of the stream. Tested through the gateway with about 10,000 tokens
streamed before the caller left:

- **Claude settled almost free.** An Anthropic stream starts with the input
  usage and an output count of about 1, so the call looked complete with one
  output token. A caller that always left before the end went around every
  spend cap.
- **OpenAI settled at the most it could have cost.** Without any usage the
  call settled at its reservation (ADR-996): 16,384 tokens for `gpt-4o`
  without a ceiling.

## Decision

1. **A cut stream settles at the answer received.** Output is estimated at one
   token per 3 bytes of text and tool arguments (amendment 1: by provider), or one per stream event if that is more, and never above the
   reservation's output. Input is the provider's count when the stream sent
   one, or else the reservation's.
2. **It settles at the reserved output when the stream does not show
   everything billed:** nothing arrived yet; the model thought (Claude shows
   only a summary of it); Claude was still writing a tool call, whose
   arguments it sends late; the provider ran a tool; the provider finishes the
   call after the caller leaves (a Responses call with `background`, or a body
   too large to tell); or a Chat Completions model may think, which that stream
   does not say. Only the `gpt-4`, `gpt-3.5` and `chatgpt-4o` families count as
   not thinking.
3. **A stream the provider ends with an error before any text** settles
   without output, unless rule 2 says it may have thought. This holds only for
   formats whose text the gateway reads; Gemini and the other Bedrock models
   keep the reservation. A search model keeps its search fee in every case.
4. These calls keep the outcome `unknown`, and the span attribute
   `gregale.ai.usage_estimated`.

Unchanged: a call that got no response headers, a cut JSON answer, and a whole
answer without usage settle at the reservation. Gemini reports running totals,
which count as they are.

## Rejected

- **Always the reservation.** It closes the gap, but a Claude call cut after a
  few words could cost its whole `max_tokens`.
- **Reading the rest of the provider's answer after the caller left.** It would
  give the exact count, and bill the customer for text nobody reads.

## Consequences

- ADR-996 rejected estimating from bytes. The estimate can be wrong either way:
  English prose is overestimated by about a third, and long runs of digits or
  random characters can be underestimated.
- A cut Claude call that thought now costs its `max_tokens`, where it used to
  cost almost nothing. Lower `max_tokens` lowers it.

## Amendment 1 (2027-01-01): measured rates

Decision 1 used 3 bytes a token for everything. Measured before release, on
billed Claude answers without thinking and with OpenAI's public tokenizers:

- Letters, digits and symbols, and non-ASCII text differ most. OpenAI has about
  5 bytes a token of English letters but 1.5 of digits and symbols, so JSON,
  tables and hex came out at half or less at a flat rate.
- Claude has about 3 bytes a token of letters and bills 70 to 100 tokens around
  each tool call, so a stream cut after a finished tool call was charged about
  half.

The estimate counts the three kinds of bytes separately, with the rates in
`pkg/api/limits.go`, and adds 100 tokens a tool call for Claude. OpenAI's rates
apply only to models with an OpenAI name on OpenAI's formats; every other model,
also behind an OpenAI-compatible API, uses Claude's higher rates, and settles at
the reserved output while a Responses tool call is still being written. One
token per stream event stays the minimum.

On a random sample of about 30,000 billed Claude answers, partly the same ones
the rates were chosen on, the estimate came to 0.97 to 1.04 times the billed
output in total, per model and kind of answer. Against OpenAI's tokenizers it came to 0.99 to 1.02. A single
answer can be a third off.

Not measured: Haiku, Claude in other scripts, and streams that were really cut.
In samples of other scripts, OpenAI's current tokenizer has more bytes a token
than the 3 used; its older one (GPT-4) has up to a third fewer for some.

## Amendment 2 (2027-01-01): a cut Claude call costs at most what its time allows

Owner decision 2027-01-01. Real calls cut in production showed that decision 2
applies to most Claude calls: Haiku 5.5 and Sonnet 5.6 think unless told not to,
and Sonnet 5.6 refuses to be told. A Sonnet call cut after 3.6 seconds settled at
its whole `max_tokens`; with a ceiling of 32,000 that is $0.32.

When a Claude stream hides output (thinking, a tool call still being written, or
nothing received yet), its output now settles at 500 tokens
(`api.OutboundAIClaudeMaxTokensPerSecond`) for each second since the request was
sent, at least one second, or at the estimate of the text received if that is
more. Each answer of a call that asked for several counts. It stays at most the
reserved output. The model is Claude when its name says so, on any format.

Measured on real streams, 2027-01-01: Haiku 5.5 reached 373 tokens a second after
its first event and 312 over the whole call, Sonnet 5.6 reached 218 and 198. In
local logs, half of the Opus 5.6 answers over 4,000 tokens ran at 145 or less. The
rate has to stay above the fastest model, or cutting calls would again cost less
than it should; a faster Claude model needs a new measurement.

Still at the reserved output:

- a call in which a provider tool ran, or could have on Chat Completions, whose
  streams do not say: the tool's results are billed as input and may have a fee;
- other models, whose speeds differ by more than ten times between providers;
- a body or an event too large to read, and background calls.

## Amendment 3 (2027-01-01): usage says which charges are estimates, and why

A customer saw only a count of calls with unknown usage. It mixed a cut answer
that cost ten tokens, an unanswered call at its whole reservation, and a token
count the provider gives away.

- Each call settled at an estimate keeps its reason: `received_text`,
  `run_time`, `no_answer` or `reserved_maximum`. The gateway adds the call and
  its settled cost to `outbound_ai_usage_estimates_daily`, per caller, model and
  reason, in the same transaction as the totals. Only estimated calls write to
  it. The usage API, `gregale ai usage` and the dashboard show it.
- A successful call the provider does not charge for (counting tokens,
  moderation, polling a video) settles as known usage of zero, and the day
  counts it in `free_requests`. Quality rates leave these calls out, and they do
  not end a streak of repeated tool calls.
- Charges do not change. The estimated cost is part of the totals, not added to
  them.

Days before this release show no reasons. A call still has the reason only in
the daily totals, not in its request log entry.
