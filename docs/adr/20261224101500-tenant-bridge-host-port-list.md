# The host firewall lists the bridge ports guests may use

Date: 2026-12-24
Status: Accepted
Related: spec §11 ("nftables default-drop inbound"), ADR-20261020123000 (narrowed here), ADR-169/384 (service proxy), ADR-170 (resolver), ADR-576 (private TCP services), ADR-1027 (managed-database route), ADR-20261027090013 §10 (sandbox isolation tests)

## Context

ADR-20261020123000 limits guests to the bridge subnet, the public edge and
ICMP, and leaves the choice of ports on the bridge address to each VM's own
network namespace. A daemon that listens on every address listens on the
bridge address too, so for those daemons the namespace's firewall was the only
barrier. Sessions are kept from each other by two independent barriers; the
host deserves the same.

## Decision

The host `input` chain admits the tenant bridge to the bridge subnet only on
the ports a platform service for guests uses:

| Port | Protocol | Service |
| --- | --- | --- |
| 53, 5354, 5356, 5357 | TCP, UDP | the resolvers: apps, rehearsals, sandbox `registries` and `web` |
| 10080, 10081 | TCP | service proxy |
| 10082 | TCP | private TCP services |
| 10083 | TCP | managed-database route, rehearsal PostgreSQL |
| 10084 | TCP | rehearsal object storage |
| 10085 | TCP | environment branch object relay |

Ports 80 and 443 stay open on any host address, for hairpin calls and the
private HTTPS proxy, and so do ICMP and ICMPv6. Everything else from the
bridge is dropped. The namespace's firewall still decides which of these ports
one VM may use.

All of these ports are constants, and the services refuse to listen on others,
so the list is fixed in both renderers (`HostPolicy.Render` and the Ansible
template) and needs no deployment variable.

## Consequences

- A guest that gets past its namespace's firewall still cannot reach sshd,
  vmmd, schedd or a metrics listener on its node.
- A new service on the bridge needs its port in both renderers.
  `TestHostPolicyAdmitsEveryBridgePortAGuestUses` fails when a VM's rules or a
  nat rule name a bridge port the host firewall drops, or when the host opens
  one that nothing uses.
- `TestMetalSandboxReachesNoHostServiceOrNeighbour` tests each firewall with
  the other one open, on real VMs.
