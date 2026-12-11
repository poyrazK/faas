# Make an app private: API key, password or IP allowlist

By default an app's public URL answers anyone; on some plans a new app starts
private. `--public-auth` picks who gets through, and refused requests never
reach your app.

```bash
gregale app update my-api --public-auth bearer
gregale app update my-api --public-auth basic --basic-user team --basic-pass "$PASS"
gregale app update my-api --public-auth ip_allowlist --ip-allowlist 203.0.113.0/24 --ip-allowlist 198.51.100.7/32
gregale app update my-api --public-auth open
```

## Pick a mode

| Mode | Who gets through | Plans |
|---|---|---|
| `open` | Anyone. | All |
| `bearer` | Requests with `Authorization: Bearer KEY`, where KEY is an API key of the app's account with `apps:read` or `admin`. A key from another account gets `403`. | Hobby, Pro, Scale |
| `basic` | Requests with HTTP basic auth matching the username and password you set. | Pro, Scale |
| `ip_allowlist` | Requests from the CIDR ranges you list. Others get `403`. | Pro, Scale |
| `internal_only` | Only Gregale itself, for example to run the app's crons. | All |

Each mode replaces the previous one, and `--public-auth open` removes it. On a
plan without the mode, the change fails with `403
plan_public_auth_bearer_not_allowed`, `plan_public_auth_basic_not_allowed` or
`plan_public_auth_ip_allowlist_not_allowed`.

## Password-protect an app

```bash
gregale app update my-api --public-auth basic --basic-user team --basic-pass "$PASS"
```

The username is 1 to 128 bytes and the password 12 to 256 bytes; Gregale
stores them encrypted. After 10 wrong passwords in a minute from one network
(an IPv4 /24 or IPv6 /64), that network gets `429` until the minute is over.
The password is passed on to your app.

## Allow only your office or VPN

```bash
gregale app update my-api --public-auth ip_allowlist --ip-allowlist 203.0.113.0/24
```

Each entry is a CIDR; a single address is `/32` (IPv4) or `/128` (IPv6). A
`/0` range is refused. Pro apps can list 16 ranges and Scale apps 64; more
fails with `400 public_auth_ip_allowlist_too_long`. The check uses the
caller's address as Gregale's edge sees it, so list your office or VPN egress
addresses, not private ones.

## Require a Gregale API key

`bearer` accepts any active API key of the app's account with `apps:read` or
`admin`. Your code never sees the key: Gregale strips the `Authorization`
header after checking it. To let only some callers through, authenticate them
inside the app instead.

A private app that starts with the API key requirement can drop it:

```bash
gregale app update my-api --no-require-authn
```

This leaves `basic`, `ip_allowlist` and `internal_only` in place.

## Keep the setting in gregale.yaml

To keep the choice with the code, set `access` at the top of the app's
`gregale.yaml`:

```yaml
access: public   # anyone can open the URL, no Gregale API key
```

`public` does what `--no-require-authn` does; `key` turns the API key
requirement on. Every production deploy applies the file, so a later
`app update` is undone by the next deploy. An app that never declared `access`
keeps whatever was set by hand. `gregale deploy --plan` shows the declared
access.

## Block callers by path, header or country instead

To stay public but block or rate-limit some callers, use
[edge rules](edge-rules.md).

## Related

- [App access control](auth.md#app-access-control)
- [Create, scope and rotate API keys](api-keys.md)
