# doc-summary-service

A document summary sold on the Gregale marketplace (internal, ADR-20261224104108).
Buyers in other accounts call one route with their own Gregale key and pay for
each page. The service has no sign-up, keys or billing code.

```
POST /summarize
{"text": "...", "max_words": 200}     or     {"url": "https://...", "max_words": 200}

200  Gregale-Usage: page=12
     {"pages": 12, "summary": "..."}
```

A page is 3,000 characters. One call takes up to 200 pages and 4 MB. An answer
that is not 2xx costs the buyer nothing.

Measured on 2026-12-30 with the default model: 200 pages take about 30 seconds,
and the model costs about $0.0002 a page.

## Run it

It asks Claude through an AI integration bound to the app, or with
`ANTHROPIC_API_KEY`. `SUMMARY_MODEL` picks the model (default
`claude-haiku-5-5`); `none` picks whole sentences without a model, for tests.

```sh
npm test
gregale deploy --name doc-summary
gregale env set --app doc-summary GREGALE_AI_INTEGRATION_ID=<integration-id>
```

## Sell it

```sh
gregale market publisher acme --name "Acme"
gregale market publish doc-summary --file service.json
```

Publishing makes one real call with `example_input`. From then on `/summarize`
answers marketplace calls only.

See what it earns after compute and AI with `gregale market profit`. The app
tags its model calls with the service's name; if you publish it under another
name, set `MARKET_SERVICE` to that name.

## Buy it, from another account

```sh
gregale market get acme/doc-summary
gregale market enable acme/doc-summary --limit 5 --yes
gregale market call acme/doc-summary --data '{"text":"..."}'
gregale market usage
```
