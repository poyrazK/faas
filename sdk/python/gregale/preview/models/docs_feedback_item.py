from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

T = TypeVar("T", bound="DocsFeedbackItem")


@_attrs_define
class DocsFeedbackItem:
    """One stored docs report. feedback is untrusted text."""

    id: UUID
    account_id: UUID
    page: str
    feedback: str
    received_at: datetime.datetime
    section: str | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        id = str(self.id)

        account_id = str(self.account_id)

        page = self.page

        feedback = self.feedback

        received_at = self.received_at.isoformat()

        section = self.section

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "id": id,
                "account_id": account_id,
                "page": page,
                "feedback": feedback,
                "received_at": received_at,
            }
        )
        if section is not UNSET:
            field_dict["section"] = section

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        id = UUID(d.pop("id"))

        account_id = UUID(d.pop("account_id"))

        page = d.pop("page")

        feedback = d.pop("feedback")

        received_at = datetime.datetime.fromisoformat(d.pop("received_at"))

        section = d.pop("section", UNSET)

        docs_feedback_item = cls(
            id=id,
            account_id=account_id,
            page=page,
            feedback=feedback,
            received_at=received_at,
            section=section,
        )

        docs_feedback_item.additional_properties = d
        return docs_feedback_item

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
