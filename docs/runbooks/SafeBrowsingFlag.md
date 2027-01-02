# Safe Browsing flags a Gregale domain

Google Safe Browsing marked `gregale.app` or `gregale.dev` as unsafe. Chrome,
Firefox and Safari then show a full-page warning on hosts under that domain, so
one phishing app affects every customer.

## Symptom

- The `safe-browsing` workflow (daily) opens the issue "Safe Browsing flags a
  Gregale domain", or customers report a red warning page on their app.
- If the workflow fails without opening an issue, Google's status could not be
  read after three tries; Google sometimes refuses lookups as automated
  traffic. Treat that as unknown, and look at the domain on
  https://transparencyreport.google.com/safe-browsing/search.

## Check

```sh
make safe-browsing-check
```

1. Open Security issues for the domain in Google Search Console. It lists
   example URLs, which name the app. The list is a sample, not every bad URL.
2. Find the owner from the hostname: `gregalectl accounts find <hostname>`.
3. Look at the app's other deployments and the account's other apps, and for
   the same kit under another account (same repository name or owner).

## Recover

1. Hold the account. This stops everything it runs, and can be undone:

   ```sh
   gregalectl accounts abuse-hold place --account-id <account_uuid> --note "phishing: <hostname>" --yes
   ```

2. Check that the app is blocked on every name it has. Each must answer 403
   `account_abuse_hold`, or 404 for a deployment that no longer exists:

   ```sh
   for host in <slug>.gregale.app <slug>.gregale.dev deploy-<n>-<slug>.gregale.app; do
     curl -s -o /dev/null -w "%{http_code} $host\n" "https://$host/"
   done
   ```

3. Only then request a review on the same Search Console page. Say what the
   page was, when it was blocked and what stops the next one. A review that
   finds the page still up is refused.
4. Report the kit's repository to GitHub, if it has one.
5. Run `make safe-browsing-check` until the domain is clear, then close the
   issue. Until then the daily run keeps failing.

Keep the hold in place after the flag clears.

## Prevent

- The build-time scan (ADR-368) fails deploys that match an abuse rule.
- `app_name_blocklist` keeps brand and sign-in names off the apps domain. It
  sees only the name: `shure-proxy` matched nothing. Preview a change with
  `gregalectl accounts app-name-report --blocklist '<list>'`.
- A Public Suffix List entry makes each app its own site
  ([AppsDomainMove.md](AppsDomainMove.md), step 0).

## History

- 2026-12-27: `shure-proxy.gregale.app` relayed Google's sign-in page. Deployed
  05:34 UTC, `gregale.app` flagged 05:53 UTC, account held 20:25 UTC.
  Seen clear on 2027-01-02, 11:38 UTC.
