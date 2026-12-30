from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar, cast

from attrs import define as _attrs_define

from ..models.execution_network_policy_mode import ExecutionNetworkPolicyMode, check_execution_network_policy_mode
from ..types import UNSET, Unset

T = TypeVar("T", bound="ExecutionNetworkPolicy")


@_attrs_define
class ExecutionNetworkPolicy:
    """Network policy for a disposable run. The default is loopback only."""

    mode: ExecutionNetworkPolicyMode
    """none is loopback only, without DNS or public egress. allowlist reaches only the domains in allow, on TCP 80
    and 443; it needs a paid plan and a control plane that lists it in network_modes."""
    allow: list[str] | Unset = UNSET
    """Lowercase public domain names an allowlist run may reach. A name covers every name below it. Addresses,
    ports and wildcards are refused."""

    def to_dict(self) -> dict[str, Any]:
        mode: str = self.mode

        allow: list[str] | Unset = UNSET
        if not isinstance(self.allow, Unset):
            allow = self.allow

        field_dict: dict[str, Any] = {}

        field_dict.update(
            {
                "mode": mode,
            }
        )
        if allow is not UNSET:
            field_dict["allow"] = allow

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        mode = check_execution_network_policy_mode(d.pop("mode"))

        allow = cast(list[str], d.pop("allow", UNSET))

        execution_network_policy = cls(
            mode=mode,
            allow=allow,
        )

        return execution_network_policy
