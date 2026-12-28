# ADR-20261227203000 · A public page where strangers become customers of a seller's agents

- **Status:** proposed (owner decisions 2026-12-27)
- **Date:** 2026-12-27
- **Extends:** ADR-20261222164500 (agents sold to customers; its hosted page,
  free runs, limits and branding)
- **Reuses:** ADR-1307 (tenant plans), ADR-20261219084814 (self-serve plan
  changes), ADR-20261022100735 (a card kept in the owner's own Stripe)
- **Capability:** `agent-offers`, internal. Off until it is on.

## Context

A seller can sell a hosted agent, but only to customers it already has. Each
customer needs a platform tenant and a one-time link, and the seller's backend
makes both. So before its first sale a seller builds a site, a login and a
backend. A stranger who hears of the agent cannot try it.

## Owner decisions (2026-12-27)

1. **Sign-in:** both ways. A one-time link by email is the default. A seller
   with a Gregale Auth app can use that too.
2. **After the free runs:** paid runs wait until the customer saves a card in
   the seller's own Stripe. A seller without Stripe approves each customer.
3. **One page per seller.** It lists the seller's agents, each agent has a
   direct link, and one sign-up covers all of them.

Everything else below is this ADR's proposal.

## Decision

### 1. The seller opens its page to strangers

`PUT /v1/account/agent-page` gains `public`:

| Field | Meaning |
|---|---|
| `slug` | The page's public name, unique on the platform: `/v1/customer-agents?seller={slug}`. On the seller's own page domain it is not needed. |
| `signup_plan_id` | The tenant plan a new customer starts on. |
| `signups_per_day` | At most this many new customers per UTC day. |
| `auth_app` | Optional: a Gregale Auth app people may sign in with too (§5). |

Leaving `public` out keeps the page private, as today. The sign-up plan decides
what strangers see: the page lists the plan's agents whose offer is active and
has `customer_start`. There is no second "public" switch on an offer that could
disagree with the plan.

`GET /v1/customer-agents/public` needs no sign-in. It returns the seller's look
and, for each listed agent, its name, title, description, price, free runs, and
what it takes. It never returns the input schema, the account, a plan ID, or an
agent that is not listed. `#agent={name}` opens one agent.

### 2. Signing up by email

1. `POST /v1/customer-agents/signup` takes the seller and an address. The
   answer is always 202 with the same body, whether or not the address is
   known, a limit was reached or the mail failed. The seller's audit log has
   the reason.
2. The email has one link. It works once, for 15 minutes. Its secret is in the
   fragment and waits for a button, like the page's other links, so a mail
   scanner uses up nothing. The button names the address it signs in.
3. Using the link creates the customer if the address is new for this seller,
   and starts the page's session. A known address gets its existing customer.

**No tenant exists before the link is used**, so nobody can fill a seller's
tenant quota with addresses they do not own.

An address identifies a customer only if that customer signed up here. A tenant
the seller created itself is never joined to an address: the seller, not the
mailbox, decides who may act for it. The seller keeps using its own links.

`agent_customer_logins` maps (account, SHA-256 of the subject) to a tenant. The
subject is the address in lower case, with its `+tag`. A second hash, of the
address without the tag, is the mailbox, and a mailbox has at most one customer
per seller. The two differ because not every mail provider treats `+` as a tag:
`ada+x@` may be somebody else, so it never signs in as `ada@`'s customer. It is
told to use the address it signed up with. The address itself
is only the new tenant's name, where the seller sees it, and in the link's row,
which is deleted after a day. The new tenant's `external_ref` is
`agent-signup:` and the start of the mailbox's hash, so a mailbox can only ever
get one.

Creating a customer takes several steps: the tenant, its plan, then the login.
Each step can be repeated, and only the last one, in one transaction, uses the
link up. A crash in between is repaired by pressing the button again, or by the
address's next link.

A session from sign-up has the scopes read, run, approve, connect and keys: the
customer acts for itself, so there is no seller's choice to make.

### 3. What a new customer may spend

`agent_customer_logins`' tenant has one row in `agent_customer_standing`:

| `state` | Runs that cost nothing | Runs that may be charged |
|---|---|---|
| `trial` | yes | refused: `agent_payment_required` |
| `card` | yes | yes |
| `approved` | yes | yes |
| `held` | yes | refused: `agent_payment_required` |

A tenant without a row, which the seller created, has no such check.

Admission makes the check where it already knows the most a run can charge, and
under the same account lock. A free run and a message of a conversation that is
already paid have a maximum of 0 and pass. A run the plan includes may still be
charged, because which runs are included is known only when they finish, so it
waits for a card too.

- **Card.** With Stripe connected, the page sends the customer to Stripe's own
  Checkout page. Gregale creates the Stripe customer only then, so people who
  only try the agent never appear in the seller's Stripe. When Checkout is done,
  apid reads the session with the seller's key, makes the card the default, and
  in one transaction sets the state to `card` and the tenant's `external_ref` to
  the Stripe customer. Statement exports bill the customer in `external_ref`, so
  the card that opened paid runs is the card that is charged. The seller's key
  must be a live one: with a test key, anyone could open paid runs with a
  published test card.
- **The seller's own reference.** A tenant whose `external_ref` the seller set
  to its own value cannot save a card, because statements could not bill it.
  The seller approves it instead.
- **Another Stripe account.** Before Checkout, apid asks Stripe whether the
  customer still exists. If not, because the seller connected another account
  or deleted it, apid creates a new one and the state goes from `card` back to
  `trial` until a card is saved there.
- **Approval.** `PUT /v1/account/platform-tenants/{id}/agent-standing` sets
  `approved` or `held`, only for a customer who signed up. It works with Stripe connected too, and a card does not
  lift the seller's hold.
- The monthly spend limit of ADR-20261222164500 §7 still applies on top.
- A failed payment is not new here: the overdue hold already stops a tenant's
  paid work.

### 4. Abuse

Free runs cost the seller model spend, so the page must not hand them out
without limit.

| Limit (`pkg/api/limits.go`) | Value |
|---|---|
| `AgentPublicReadsPerIPPerMinute` | 60 |
| `AgentSignupMailsPerIPPerHour` | 5 |
| `AgentSignupMailsPerAddressPerDay` | 5 |
| `AgentSignupMailsPerSellerPerDay` | 500 |
| `AgentSignupsPerDayDefault`, `Max` | 50, 1,000 |
| `AgentSignupLinkTTLSec` | 900 |

- One mailbox gets free runs once per seller (§2). Mail goes to the address as
  typed.
- The daily limit per address counts the mailbox. It would let anyone who knows
  a customer's address lock the customer out, so past it a customer still gets
  a link when it has no unused one that still works.
- The sign-up plan cannot get a monthly fee or minimum while it is the sign-up
  plan.
- The limits per address and per seller are counted in the database, so they
  hold across apid replicas. The seller's limit counts only new addresses:
  strangers must not be able to use up its customers' sign-in links.
- A public offer with free runs should have a model budget. Saving `public`
  warns when free runs times sign-ups per day could cost more than $100 a day.
- Turning `public` off stops new sign-ups at once. Existing customers can still
  ask for a sign-in link, or turning it off would lock them out.
- A suspended customer gets no link.

### 5. Signing in with the seller's Auth app

`auth_app` names one of the seller's Gregale Auth apps. The page then links to
that app's hosted sign-in page, which sends the browser back with an access
token in the fragment. `POST /v1/customer-agents/signup/auth` asks the Auth app
whose token it is. No claim from the browser is trusted.

The Auth app is a second way to prove an address, not a second identity. If it
says the address is verified, the browser gets the same one-time link an email
would have carried, and the page goes on as in §2, including the button that
names the address. So both ways lead to the same customer, and a link that
carries someone else's token cannot sign a person in unseen.

The link opens whichever customer has the address, so an address counts only
if nobody else could have claimed it. Refused are:

- a user without a confirmed address, and any user while the app runs with
  `--autoconfirm`, which confirms every address (saving the page refuses such
  an app too);
- a user of an organization's SSO, whose identity provider can assert any
  address;
- a token an OAuth client holds for a user, or that of somebody acting as one.

Not detected: accounts made while `--autoconfirm` was on, after it is turned
off. The guide says so.

The seller adds the page's `public_url` to the Auth app's `--redirect-urls`.

### 6. Who writes what

apid writes every new table. Offboarding a tenant suspends it and keeps its
login, which holds no address, only a hash. So the address cannot come back for
a second round of free runs. If the seller wants the customer back, it
reactivates the tenant.

## Slices

1. Schema and store: page slug and sign-up settings, logins, links, standing;
   the admission check.
2. Public listing, email sign-up and sign-in, the page, seller approval, CLI.
3. Card through Stripe Checkout, and the Auth app.
4. Guide, prod journey: a stranger signs up, uses a free run, is refused, is
   approved, and pays.

## Rejected

- **Passwords.** Another credential to store, reset and leak. The email link
  proves the same thing.
- **Creating the tenant when the form is sent.** Anyone could fill the seller's
  tenant quota.
- **Saying "this address is already a customer".** It would tell anyone who a
  seller's customers are.
- **Joining an address to a tenant the seller created.** A tenant's stored
  contact address was never proof of who may spend its money.
- **Card before the first free run.** It protects the seller best, but a
  stranger would have to pay with trust before seeing anything.
- **Gregale collecting the money.** Rejected in ADR-20261222164500; unchanged.
