# Static egress addresses (operator runbook)

ADR-20261128090000. A static egress address is an additional public IPv4 the
provider routes to one compute node. Operators keep the inventory with
`gregalectl static-egress-ips`; customers on Scale pin an address assigned to
their account (`gregale app APP static-egress-ip set IP`).

The customer API is behind the `static_egress_ip` platform flag
(`gregalectl flags`); it answers 402 while the flag is off for the account.

## Offer an address to a customer

1. Order an additional IP for the node from the provider (OVHcloud
   "Additional IP" routed to the server; set its reverse DNS if the customer's
   partner checks PTR records). The node needs no interface configuration:
   vmmd aliases the address on `br-tenants` itself.
2. Record it and assign it:

   ```bash
   gregalectl static-egress-ips set --ip 203.0.113.42 --node bhs-2 \
     --account-id <account uuid> --note "ovh order 12345"
   gregalectl static-egress-ips list
   ```

   vmmd on `bhs-2` picks the change up within seconds
   (`vmmd: static egress inventory applied` in its log).
3. Tell the customer the address. They pin it on one app.

## Move an address to another node

Use this when the address's node is down for longer than the customer can
wait, or before draining it. The pinned app is unavailable from the moment the
provider stops routing the address to the old node until it runs on the new
one, so for a planned drain do both steps back to back.

1. Move the IP at the provider: on OVHcloud, move the Additional IP to the new
   server in the Control Panel or with the API's `POST /ip/{ip}/move`; it
   takes about a minute. Other providers: re-route the failover or additional
   IP to the new server.
2. Point the inventory at the new node:

   ```bash
   gregalectl static-egress-ips move --ip 203.0.113.42 --node bhs-3
   ```

   It keeps the account and note. vmmd on the new node aliases the address
   within seconds; the old node drops it. If the pinning app still runs on
   another node, apid restarts it the way `gregale app restart` does
   (`restart_requested=true`, audited as `app.restart_requested` with reason
   `static_egress_address_moved`) and schedd brings it back on the new node.
   A parked app stays parked; its next wake lands on the new node.
3. Verify: the app's `/healthz` answers, and an outbound check from the app
   (see "Verify a real address") reports the address.

## Unassign or remove

Reassigning to another account or removing is refused (409) while a live app
pins the address: ask the customer to clear the pin, or clear it for them. A
deleted app's pin does not hold the address.

```bash
gregalectl static-egress-ips set --ip 203.0.113.42 --node bhs-2   # unassigned, kept
gregalectl static-egress-ips remove --ip 203.0.113.42 --yes
```

## Behaviour to know

- A pinned production deployment is placed only on its address's node. When
  that node is down or drained, wakes are refused with the
  `static_egress_node` admission blocker; live migration does not move pinned
  instances off it.
- Pinned traffic leaves through the node's public interface, not the tenant
  egress gateway (ADR-372), so abuse reports for it name the node provider's
  address space. See "Who used an address" to trace one.
- vmmd restart adoption keeps pinned guests (their SNAT is rebuilt before the
  first host render).
- A pin on an account that left Scale is inactive; the app uses shared egress.

## Who used an address

An abuse report names a static egress address and a time. The egress flow log
records the address each pinned flow left from, so the answer survives pin
changes and app deletion (retention: `EgressFlowLogRetentionDays`):

```bash
gregalectl accounts egress-flows --source 203.0.113.42 \
  --from 2026-11-29T07:00:00Z --to 2026-11-29T09:00:00Z
```

Each row names the account, app, instance, destination and port
(`source=203.0.113.42`). Add `--remote <ip>` to narrow to the reported
destination. Flows from apps without a pin carry no `source` and are found
with `--remote` alone.

## Verify a real address

`TestMetalStaticEgressPacketFlow` checks the rendered rules in network
namespaces. After a new provider or node type, check a real address end to
end once: pin it on a test app that returns an HTTP echo of its outbound
source (for example `curl -s https://ifconfig.me` from the app), and confirm
the answer is the pinned address and that an unpinned app on the same node
answers the node's (or the egress gateway's) address.

## Legacy TOML bundle

`/etc/faas/egress/static_egress_ips.toml` (vmmd `static_egress_ip_bundle`)
still grants addresses on the node it is on, beside the inventory. Pins on
bundle-only addresses are not placement-constrained (they predate multi-node).
Prefer the inventory.
