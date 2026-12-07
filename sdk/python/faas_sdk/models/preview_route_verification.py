from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar, cast

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

T = TypeVar("T", bound="PreviewRouteVerification")


@_attrs_define
class PreviewRouteVerification:
    """The exact before and after targets for a preview route check."""

    evidence_url: str
    target_url: str
    path: str
    """Original app-relative GET path confirmed by the caller."""
    allowed_app_ids: list[str] | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        evidence_url = self.evidence_url

        target_url = self.target_url

        path = self.path

        allowed_app_ids: list[str] | Unset = UNSET
        if not isinstance(self.allowed_app_ids, Unset):
            allowed_app_ids = self.allowed_app_ids

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "evidence_url": evidence_url,
                "target_url": target_url,
                "path": path,
            }
        )
        if allowed_app_ids is not UNSET:
            field_dict["allowed_app_ids"] = allowed_app_ids

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        evidence_url = d.pop("evidence_url")

        target_url = d.pop("target_url")

        path = d.pop("path")

        allowed_app_ids = cast(list[str], d.pop("allowed_app_ids", UNSET))

        preview_route_verification = cls(
            evidence_url=evidence_url,
            target_url=target_url,
            path=path,
            allowed_app_ids=allowed_app_ids,
        )

        preview_route_verification.additional_properties = d
        return preview_route_verification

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
