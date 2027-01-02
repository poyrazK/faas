from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar, cast

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.sandbox_egress_policy import SandboxEgressPolicy


T = TypeVar("T", bound="SandboxNetwork")


@_attrs_define
class SandboxNetwork:
    """What a sandbox session can reach on the internet."""

    mode: str
    policy: str | Unset = UNSET
    allow: list[str] | Unset = UNSET
    deny: list[str] | Unset = UNSET
    enforcement: str | Unset = UNSET
    reported: SandboxEgressPolicy | Unset = UNSET
    """The domains a sandbox session can and cannot reach."""
    egress_proxy: str | Unset = UNSET
    static_egress: str | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        mode = self.mode

        policy = self.policy

        allow: list[str] | Unset = UNSET
        if not isinstance(self.allow, Unset):
            allow = self.allow

        deny: list[str] | Unset = UNSET
        if not isinstance(self.deny, Unset):
            deny = self.deny

        enforcement = self.enforcement

        reported: dict[str, Any] | Unset = UNSET
        if not isinstance(self.reported, Unset):
            reported = self.reported.to_dict()

        egress_proxy = self.egress_proxy

        static_egress = self.static_egress

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "mode": mode,
            }
        )
        if policy is not UNSET:
            field_dict["policy"] = policy
        if allow is not UNSET:
            field_dict["allow"] = allow
        if deny is not UNSET:
            field_dict["deny"] = deny
        if enforcement is not UNSET:
            field_dict["enforcement"] = enforcement
        if reported is not UNSET:
            field_dict["reported"] = reported
        if egress_proxy is not UNSET:
            field_dict["egress_proxy"] = egress_proxy
        if static_egress is not UNSET:
            field_dict["static_egress"] = static_egress

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.sandbox_egress_policy import SandboxEgressPolicy

        d = dict(src_dict)
        mode = d.pop("mode")

        policy = d.pop("policy", UNSET)

        allow = cast(list[str], d.pop("allow", UNSET))

        deny = cast(list[str], d.pop("deny", UNSET))

        enforcement = d.pop("enforcement", UNSET)

        _reported = d.pop("reported", UNSET)
        reported: SandboxEgressPolicy | Unset
        if isinstance(_reported, Unset):
            reported = UNSET
        else:
            reported = SandboxEgressPolicy.from_dict(_reported)

        egress_proxy = d.pop("egress_proxy", UNSET)

        static_egress = d.pop("static_egress", UNSET)

        sandbox_network = cls(
            mode=mode,
            policy=policy,
            allow=allow,
            deny=deny,
            enforcement=enforcement,
            reported=reported,
            egress_proxy=egress_proxy,
            static_egress=static_egress,
        )

        sandbox_network.additional_properties = d
        return sandbox_network

    @property
    def additional_keys(self) -> list[str]:
        return list(self.additional_properties.keys())

    def __getitem__(self, key: str) -> Any:
        return self.additional_properties[key]

    def __setitem__(self, key: str, value: Any) -> None:
        self.additional_properties[key] = value

    def __delitem__(self, key: str) -> None:
        del self.additional_properties[key]

    def __contains__(self, key: str) -> bool:
        return key in self.additional_properties
