from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

T = TypeVar("T", bound="AIModelCreditGrant")


@_attrs_define
class AIModelCreditGrant:
    """The balance after a credit grant."""

    credit_millicents: int
    """Prepaid credit; negative after a refund of spent credit."""
    allowance_millicents: int
    """What the plan includes this UTC month."""
    allowance_used_millicents: int
    available_millicents: int
    """What the next calls can spend."""
    allowance_resets_at: datetime.datetime
    already_granted: bool
    """This Idempotency-Key granted the credit before; nothing was added."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        credit_millicents = self.credit_millicents

        allowance_millicents = self.allowance_millicents

        allowance_used_millicents = self.allowance_used_millicents

        available_millicents = self.available_millicents

        allowance_resets_at = self.allowance_resets_at.isoformat()

        already_granted = self.already_granted

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "credit_millicents": credit_millicents,
                "allowance_millicents": allowance_millicents,
                "allowance_used_millicents": allowance_used_millicents,
                "available_millicents": available_millicents,
                "allowance_resets_at": allowance_resets_at,
                "already_granted": already_granted,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        credit_millicents = d.pop("credit_millicents")

        allowance_millicents = d.pop("allowance_millicents")

        allowance_used_millicents = d.pop("allowance_used_millicents")

        available_millicents = d.pop("available_millicents")

        allowance_resets_at = datetime.datetime.fromisoformat(d.pop("allowance_resets_at"))

        already_granted = d.pop("already_granted")

        ai_model_credit_grant = cls(
            credit_millicents=credit_millicents,
            allowance_millicents=allowance_millicents,
            allowance_used_millicents=allowance_used_millicents,
            available_millicents=available_millicents,
            allowance_resets_at=allowance_resets_at,
            already_granted=already_granted,
        )

        ai_model_credit_grant.additional_properties = d
        return ai_model_credit_grant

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
