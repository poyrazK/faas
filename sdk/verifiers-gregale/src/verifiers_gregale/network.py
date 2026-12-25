"""verifiers network rules as Gregale rules.

The two differ in one way that matters: a Gregale rule for a name covers every
name below it. A rule that Gregale would widen, or cannot express, is refused
before a sandbox starts, so a rollout never runs under another policy than the
one its environment asks for.
"""

from __future__ import annotations

from ipaddress import ip_address, ip_network
from typing import Dict, Iterable, List, Optional

from verifiers.v1.configs.runtime import NetworkPolicyConfig
from verifiers.v1.utils.network import parse_network_rule

# Gregale takes an empty allow list as "everything", so a policy that allows
# nothing allows a port nobody serves, on a name that does not exist.
NOTHING = "none.gregale.dev:1"


def _address(text: str) -> Optional[str]:
    try:
        return str(ip_network(text.strip("[]"), strict=False))
    except ValueError:
        return None


def _allow(rule: str, subdomains: bool) -> str:
    # A range such as 203.0.113.0/24 would parse as a host with a path.
    address = _address(rule)
    if address:
        return address
    url, host, port = parse_network_rule(rule)
    if not host or url.path.strip("/"):
        raise ValueError(f"Gregale cannot allow {rule!r}: write a host, an address or a range, with an optional port")
    address = _address(host)
    name = host.removeprefix("*.")
    if not address:
        if "*" in name or "?" in name or "[" in name:
            raise ValueError(f"Gregale cannot allow {rule!r}: only a leading '*.' may stand for other names")
        if not subdomains:
            raise ValueError(f"Gregale opens {name!r} together with every name below it, which is more than {rule!r} asks for. Set allow_subdomains = true on the runtime to accept that")
    target = address or name
    if port is None:
        return target
    return f"[{target}]:{port}" if ":" in target else f"{target}:{port}"


def _block(rule: str) -> str:
    address = _address(rule)
    if address:
        return address
    url, host, port = parse_network_rule(rule)
    if not host or port is not None or url.path.strip("/") or "*" in host or "?" in host or "[" in host:
        raise ValueError(f"Gregale cannot block {rule!r} alone: write a plain host, which blocks the names below it too, or an address or range")
    return _address(host) or host


def rules(policy: NetworkPolicyConfig, subdomains: bool, routes: Iterable[str] = ()) -> Dict[str, List[str]]:
    """The policy as `update_network` takes it. `routes` are the URLs that the
    framework serves the agent from; they stay reachable under any allowlist.
    One inside the box, such as the framework's relay, never meets the rules."""
    if policy.allow == ["*"]:
        return {"allow": [], "deny": [_block(rule) for rule in policy.block]}
    allow = [_allow(_origin(route), True) for route in routes if not _inside(route)]
    allow += [_allow(rule, subdomains) for rule in policy.allow]
    return {"allow": list(dict.fromkeys(allow)) or [NOTHING], "deny": []}


def _inside(url: str) -> bool:
    host = parse_network_rule(url)[1]
    try:
        return ip_address(host).is_loopback
    except ValueError:
        return host == "localhost"


def _origin(url: str) -> str:
    parsed, host, port = parse_network_rule(url)
    host = f"[{host}]" if ":" in host else host
    # Gregale's rule without a port opens 80 and 443.
    return host if port in (None, 80, 443) else f"{host}:{port}"
