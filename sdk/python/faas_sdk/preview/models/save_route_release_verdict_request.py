from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

T = TypeVar("T", bound="SaveRouteReleaseVerdictRequest")


@_attrs_define
class SaveRouteReleaseVerdictRequest:
    """Digest returned by the exact settled comparison to save."""

    evidence_sha256: str
    require_current: bool | Unset = UNSET
    """Revalidate the evidence digest against current budgets and telemetry even if the verdict is already saved."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        evidence_sha256 = self.evidence_sha256

        require_current = self.require_current

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "evidence_sha256": evidence_sha256,
            }
        )
        if require_current is not UNSET:
            field_dict["require_current"] = require_current

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        evidence_sha256 = d.pop("evidence_sha256")

        require_current = d.pop("require_current", UNSET)

        save_route_release_verdict_request = cls(
            evidence_sha256=evidence_sha256,
            require_current=require_current,
        )

        save_route_release_verdict_request.additional_properties = d
        return save_route_release_verdict_request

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
