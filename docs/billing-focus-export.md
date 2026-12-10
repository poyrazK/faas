# Export invoices in FOCUS format for FinOps tools

Gregale exports a month's invoices as a FOCUS 1.4 Invoice Detail dataset,
the open billing format FinOps tools read. The export is in beta and partial:
its metadata says which facts each invoice is missing.

## Export a month

```sh
gregale billing export --month 2026-09 --out invoices.zip
gregale billing export --month 2026-09 --format csv --out invoices.csv
gregale billing export --month 2026-09 --format metadata --out metadata.json
```

The ZIP holds `gregale-invoice-detail-2026-09.csv` and `metadata.json` from
the same snapshot. Use it when the CSV and its metadata must match: separate
downloads can see newer billing events in between. `--out -` writes to
stdout. Existing files are never overwritten.

The API is `GET /v1/billing/focus?month=2026-09&format=zip`, with `format`
`zip`, `csv` or `metadata`. Both need `usage:read` and session MFA, and keep
working while an account is suspended for billing recovery.

## Which invoices a month includes

`--month` selects invoices by the end of their billing period, in UTC, as
`GET /v1/invoices` does. An invoice whose period ends at
`2026-10-01T00:00:00Z` is in the October export. Draft and void invoices are
left out and counted in the metadata.

## What is in the CSV

- The 18 required FOCUS Invoice Detail columns, in alphabetical order.
- A charge row and, when it is not zero, a tax row for each invoice line,
  when the lines add up exactly to the invoice totals. Otherwise one usage
  row and one tax row for the invoice.
- Amounts as exact decimal strings and dates in UTC RFC 3339. Empty fields
  are nulls.

The metadata has the CSV's SHA-256, row count, totals by currency and the
known gaps, such as missing payment terms.

## Fill in missing invoice details

An invoice whose line items are incomplete exports as one aggregate row.
Refresh it from the billing provider to fetch its lines:

```sh
gregale billing invoices                         # find the invoice ID
gregale billing refresh-invoice INVOICE_ID
```

To import invoices from the provider's history that Gregale never stored, run
the backfill one page at a time:

```sh
gregale billing backfill-invoices
gregale billing backfill-invoices --cursor NEXT_CURSOR
```

It only adds missing invoices, and replaying a page is safe.

## Limits

At most 1,000 invoices a month, 10,000 rows and 3 MiB per file. Past a limit
the export fails with 422, the limit and the observed count; it never returns
a truncated file. Currencies without two decimal places (JPY, KWD) and
inconsistent amounts fail the download with 409 rather than guessing.

## Related

- [Download invoices and update your payment card](billing-invoices.md)
- [Billing](billing.md#focus-invoice-export)
- [FOCUS 1.4 Invoice Detail specification](https://focus.finops.org/docs/specification/v1-4/datasets/invoice-detail/)
