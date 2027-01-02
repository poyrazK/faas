# FaasMailNotSent

## Symptom

apid and meterd send account mail (verification, password reset, sign-in
links, billing and quota notices) through one provider, chosen by
`FAAS_MAIL_TRANSPORT`. A send that fails is retried for up to
`api.MailRetryMaxWallClockMS`; after that the mail is lost.
`apid_mail_send_failures_total` and `meterd_mail_send_failures_total` count
each lost mail by reason:

- `transient`: the provider answered 429 or 5xx, or could not be reached, on
  every attempt.
- `permanent`: the provider refused the mail itself, such as an unverified
  domain, a revoked key or a bad address.

## Find the cause

```bash
journalctl -u faas-apid -u faas-meterd --since '-30m' | grep -E 'mail\.retry|resend|postmark' | tail -50
```

- `daily_quota_exceeded` or `monthly_quota_exceeded` in a 429: the provider
  plan is used up. Retries cannot help until the quota resets.
- Other 429 or 5xx: check the provider's status page.
- 401 or 403: check the provider key and the sending domain.

## Act

- Quota: raise the plan at the provider, or move the transport to the other
  provider ([mail-deliverability-dns](../ops/mail-deliverability-dns.md)).
- Customers whose sign-in, reset or verification mail was lost can ask again
  once sending works. Billing and quota notices are not repeated.
- The mail outbox ([internal-mail](../ops/internal-mail.md)) keeps mail and
  sends it later instead of losing it. It is off by default.
