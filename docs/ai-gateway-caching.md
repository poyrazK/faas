# Cache AI responses

The [AI gateway](ai-gateway.md) can answer repeated calls without paying the
provider again. Three caches work together:

- **Response cache.** Identical calls, streamed or not, are answered from the
  gateway's cache. The cache keys a call by its body and headers, leaving out
  per-call telemetry such as `traceparent`, `baggage` and `user-agent`.
- **Prompt caching.** For Claude on Anthropic, Vertex and Bedrock, the gateway
  marks repeated system prompts and tool lists and continuing conversations
  for the provider's cache, so repeated input is billed at the cache-read
  price.
- **Semantic cache** (Pro and Scale). A reworded question, one that asks the
  same thing in other words, can be answered from the response cache too.

Usage shows cache hits and what the response cache and prompt caching saved.

```sh
gregale ai policy <id> --prompt-cache on
gregale ai policy <id> --semantic-cache on --semantic-embedding-integration <openai-id> \
  --semantic-embedding-model text-embedding-3-small
gregale ai usage <id>
```

## Semantic cache

With the semantic cache on, a call the exact cache misses can still be
answered from it when its last user message means the same as a cached
call's. Everything else must match exactly: the model, system prompt,
earlier turns, tools and parameters, and the calling app. By default each
end user (`X-Gregale-AI-User`) has their own answers;
`--semantic-share-users on` lets end users share them.

- It needs the response cache (`response_cache_ttl_seconds` above 0) and a
  Pro or Scale plan.
- The gateway embeds the last user message through one of your OpenAI or
  Gemini integrations, on that integration's key. Each candidate call the
  exact cache misses costs one embedding call, shown in usage as
  "Semantic cache embeddings".
- A hit needs a cosine similarity of at least the threshold: 0.95 by
  default, 0.85 to 0.99 with `--semantic-threshold`. Higher is safer. Two
  differently worded questions can still need different answers, so turn
  this on only where that risk is acceptable.
- Chat completions, Responses, Claude messages and Gemini
  `generateContent` calls are candidates when the last message is the
  user's, is text only (no images, audio, files or tool results), is at most
  8 KiB, and the conversation has at most 3 user messages. Batch calls and
  calls sent with `Cache-Control: no-cache` are not.
- A hit is billed like an exact cache hit and carries
  `X-Gregale-AI-Cache: semantic` and `X-Gregale-AI-Similarity`. If the
  embedding call fails or takes longer than 1 second, the call goes to the
  provider.
- The index is kept in memory; a gateway restart empties it.

## Related

- [AI gateway](ai-gateway.md): integrations, caps and errors.
- [Tags, traces and quality](ai-gateway-usage-quality.md).
