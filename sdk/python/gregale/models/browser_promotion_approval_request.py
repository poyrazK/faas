from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

T = TypeVar("T", bound="BrowserPromotionApprovalRequest")


@_attrs_define
class BrowserPromotionApprovalRequest:
    """Exact reviewed environment promotion submitted for human browser authorization."""

    promotion_token: str
    reason: str
    expires_in_seconds: int | Unset = UNSET
    """How long the review link works. Five minutes when omitted."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        promotion_token = self.promotion_token

        reason = self.reason

        expires_in_seconds = self.expires_in_seconds

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "promotion_token": promotion_token,
                "reason": reason,
            }
        )
        if expires_in_seconds is not UNSET:
            field_dict["expires_in_seconds"] = expires_in_seconds

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        promotion_token = d.pop("promotion_token")

        reason = d.pop("reason")

        expires_in_seconds = d.pop("expires_in_seconds", UNSET)

        browser_promotion_approval_request = cls(
            promotion_token=promotion_token,
            reason=reason,
            expires_in_seconds=expires_in_seconds,
        )

        browser_promotion_approval_request.additional_properties = d
        return browser_promotion_approval_request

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
