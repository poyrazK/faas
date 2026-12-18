# flags-node

A Node.js app that checks one feature flag, `new-checkout`, and records one
event, `checkout_completed`. It has no npm dependencies: `gregale-flags.mts`
is the Gregale Flags SDK, copied into the project. Gregale sets
`GREGALE_API_URL` in every app, which is all the SDK needs.

- `GET /` answers `{"checkout":"one-page"}` or `{"checkout":"classic"}`,
  whichever the flag selects for the calling customer.
- `POST /checkout` records `checkout_completed` (value 4200, property `plan`).

Flags decide per customer: each caller is a customer with its own API key,
and the gateway tells the app who is calling.

## 1. Deploy

```
gregale start
```

Note the app name (slug) Start shows; the commands below call it `<slug>`.

## 2. Create the flag

```
gregale flag create new-checkout          # off: everyone gets classic
```

Run flag commands from this directory: they use the linked project.

## 3. Add two customers

Each customer is a tenant, linked to an API consumer that has a key:

```
gregale app <slug> --consumer-auth-mode required --platform-tenant-required
gregale api tenant create --external-ref alice --name Alice --json      # note "id" → <tenant>
gregale api consumer create <slug> --external-ref alice --name Alice --json   # note "id" → <consumer>
gregale api tenant consumer link --id <tenant> --consumer-id <consumer>
gregale api consumer key create <slug> <consumer> --name alice --scopes read --json   # note "key"
```

Repeat for a second customer, `bob`. Call the app with a key:

```
curl -H "Authorization: Bearer <alice-key>" https://<slug>.gregale.app/
```

## 4. Roll it out

```
gregale flag rule create new-checkout --id pilot --customer <alice-tenant>  # alice only
gregale flag rollout set new-checkout 10                                   # plus 10% of everyone
gregale flag rollout set new-checkout 10 --stages 10,50,100 --every 1h \
  --metric checkout_completed                                              # grow while checkouts hold
```

The app picks up changes within 15 seconds. `gregale flag inspect --key
new-checkout --customer-id <tenant>` explains any customer's decision, and
`gregale flag kill set new-checkout` sends everyone back to classic at once.

## 5. Measure it

```
curl -X POST -H "Authorization: Bearer <alice-key>" https://<slug>.gregale.app/checkout
gregale insight event list checkout_completed --by flag:new-checkout
```

To compare the two checkouts properly, make `new-checkout` a variant flag and
run an experiment on it: see "Run an experiment" in the
[Flags docs](https://gregale.dev/docs/flags).

## Update the SDK

`gregale-flags.mts` is `sdk/node/src/flags.ts` from Gregale's SDK. Replace it
with a newer copy when the SDK changes; `gregale flag init --lang node` prints
the calls it offers.
