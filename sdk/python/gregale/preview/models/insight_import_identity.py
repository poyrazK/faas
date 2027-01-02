from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define

T = TypeVar("T", bound="InsightImportIdentity")


@_attrs_define
class InsightImportIdentity:
    """Says an anonymous identifier in the imported history is a user. It never changes the user an identifier already has."""

    anonymous_id: str
    subject: str

    def to_dict(self) -> dict[str, Any]:
        anonymous_id = self.anonymous_id

        subject = self.subject

        field_dict: dict[str, Any] = {}

        field_dict.update(
            {
                "anonymous_id": anonymous_id,
                "subject": subject,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        anonymous_id = d.pop("anonymous_id")

        subject = d.pop("subject")

        insight_import_identity = cls(
            anonymous_id=anonymous_id,
            subject=subject,
        )

        return insight_import_identity
