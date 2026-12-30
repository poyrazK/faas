# doc-extract-service

Document extraction sold on the Gregale marketplace (internal, ADR-20261224104108).
A buyer sends a PDF or text and a JSON Schema, gets JSON in that schema, and
pays for each page. It is built like [doc-summary-service](../doc-summary-service).

```
POST /extract
{"url": "https://.../invoice.pdf", "schema": {"type": "object", "properties": {...}}}

200  Gregale-Usage: page=3
     {"pages": 3, "data": {...}, "missing": []}
```

- Send one of `url` (up to 10 MB), `text` and `pdf` (base64). The whole body takes 4 MB.
- One call takes up to 100 pages. A text page is 3,000 characters.
- `missing` names required fields the document does not state; their values in
  `data` are empty. Let a field be `null` in the schema to avoid that.
- `instructions` says what to look for, in at most 2,000 characters.
- The schema takes types, properties, items, enum, const, anyOf and common
  formats. Lengths, ranges, patterns and `$ref` are refused with a 400.
- An answer that is not 2xx costs the buyer nothing.

The model reads the document, so check values that matter.

## Run it

It asks Claude through an AI integration bound to the app, or with
`ANTHROPIC_API_KEY`. `EXTRACT_MODEL` picks the model (default
`claude-haiku-5-5`).

```sh
npm ci && npm test
gregale deploy --name doc-extract
gregale env set --app doc-extract GREGALE_AI_INTEGRATION_ID=<integration-id>
```

## Sell it

```sh
gregale market publisher acme --name "Acme"
gregale market publish doc-extract --file service.json
```

The listed price is $0.01 a page. Measured on 2026-12-30 with the default model,
a page costs up to $0.0015, and up to $0.002 in a document of more than 100,000
tokens (about 30 dense pages), where the model's price is higher. Before raising `EXTRACT_MODEL` to a larger
model, check that the price still covers it.

See what it earns after compute and AI with `gregale market profit`. The app
tags its model calls with the service's name; if you publish it under another
name, set `MARKET_SERVICE` to that name.

## Buy it, from another account

```sh
gregale market enable acme/doc-extract --limit 5 --yes
gregale market call acme/doc-extract --data '{"url":"https://...","schema":{...}}'
```

Once it is enabled, the organization's hosted agents can call it with
`gregale_market_call`.
