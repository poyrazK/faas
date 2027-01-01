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

Decision 1 used 3 bytes a token for everything. Checked before release:

- **Claude**, on about 30,000 billed answers without thinking (Opus 5.5 and
  5.6, Fable 5.2): text has 2.7 to 2.8 bytes a token. A tool call bills about
  100 tokens plus one per 2.2 to 2.5 bytes of arguments, so the old rule charged
  about half for a stream cut after a finished tool call.
- **OpenAI**, with its public tokenizer on the same answers: 4.1 bytes a token
  of text and 3.1 of tool arguments, so the old rule charged a third too much
  for text.

The estimate now uses 2.7 bytes of text, 2.25 bytes of tool arguments and 100
tokens a tool call for Claude, and 4 and 3 bytes for OpenAI's formats. The
other Bedrock Converse models use Claude's rates. One token per stream event
stays the minimum, which covers scripts with fewer bytes a token on providers
that send a token an event. The numbers are in `pkg/api/limits.go`.

Against about 120,000 billed answers in older logs, the estimate came to
0.98 to 1.09 times the billed output in total, per model and kind of answer;
the old rule came to 0.58 to 0.94. Not measured: Haiku, answers in other
scripts, and streams that were really cut.
