from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar, cast

from attrs import define as _attrs_define
from attrs import field as _attrs_field

if TYPE_CHECKING:
    from ..models.ai_model_credit_entry import AIModelCreditEntry


T = TypeVar("T", bound="GregaleAICredit")


@_attrs_define
class GregaleAICredit:
    """AI allowance, credit, packs on sale and the newest credit changes."""

    credit_millicents: int
    """Prepaid credit left on the account; a refund of spent credit makes it negative."""
    allowance_millicents: int
    """The allowance of the current UTC month under the account plan."""
    allowance_used_millicents: int
    available_millicents: int
    """Allowance and credit left together."""
    allowance_resets_at: datetime.datetime
    pack_cents: list[int]
    """Credit packs on sale, in US cents."""
    entries: list[AIModelCreditEntry]
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        credit_millicents = self.credit_millicents

        allowance_millicents = self.allowance_millicents

        allowance_used_millicents = self.allowance_used_millicents

        available_millicents = self.available_millicents

        allowance_resets_at = self.allowance_resets_at.isoformat()

        pack_cents = self.pack_cents

        entries = []
        for entries_item_data in self.entries:
            entries_item = entries_item_data.to_dict()
            entries.append(entries_item)

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "credit_millicents": credit_millicents,
                "allowance_millicents": allowance_millicents,
                "allowance_used_millicents": allowance_used_millicents,
                "available_millicents": available_millicents,
                "allowance_resets_at": allowance_resets_at,
                "pack_cents": pack_cents,
                "entries": entries,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.ai_model_credit_entry import AIModelCreditEntry

        d = dict(src_dict)
        credit_millicents = d.pop("credit_millicents")

        allowance_millicents = d.pop("allowance_millicents")

        allowance_used_millicents = d.pop("allowance_used_millicents")

        available_millicents = d.pop("available_millicents")

        allowance_resets_at = datetime.datetime.fromisoformat(d.pop("allowance_resets_at"))

        pack_cents = cast(list[int], d.pop("pack_cents"))

        entries = []
        _entries = d.pop("entries")
        for entries_item_data in _entries:
            entries_item = AIModelCreditEntry.from_dict(entries_item_data)

            entries.append(entries_item)

        gregale_ai_credit = cls(
            credit_millicents=credit_millicents,
            allowance_millicents=allowance_millicents,
            allowance_used_millicents=allowance_used_millicents,
            available_millicents=available_millicents,
            allowance_resets_at=allowance_resets_at,
            pack_cents=pack_cents,
            entries=entries,
        )

        gregale_ai_credit.additional_properties = d
        return gregale_ai_credit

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
