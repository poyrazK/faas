from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.ai_model_credit_entry_kind import AIModelCreditEntryKind, check_ai_model_credit_entry_kind
from ..types import UNSET, Unset

T = TypeVar("T", bound="AIModelCreditEntry")


@_attrs_define
class AIModelCreditEntry:
    """One change of AI model credit."""

    id: UUID
    kind: AIModelCreditEntryKind
    amount_millicents: int
    created_at: datetime.datetime
    note: str | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        id = str(self.id)

        kind: str = self.kind

        amount_millicents = self.amount_millicents

        created_at = self.created_at.isoformat()

        note = self.note

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "id": id,
                "kind": kind,
                "amount_millicents": amount_millicents,
                "created_at": created_at,
            }
        )
        if note is not UNSET:
            field_dict["note"] = note

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        id = UUID(d.pop("id"))

        kind = check_ai_model_credit_entry_kind(d.pop("kind"))

        amount_millicents = d.pop("amount_millicents")

        created_at = datetime.datetime.fromisoformat(d.pop("created_at"))

        note = d.pop("note", UNSET)

        ai_model_credit_entry = cls(
            id=id,
            kind=kind,
            amount_millicents=amount_millicents,
            created_at=created_at,
            note=note,
        )

        ai_model_credit_entry.additional_properties = d
        return ai_model_credit_entry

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
