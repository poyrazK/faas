from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

T = TypeVar("T", bound="OperatorMultipartRetryResponse")


@_attrs_define
class OperatorMultipartRetryResponse:
    """The new retry time recorded for the recovery worker."""

    backend_id: str
    upload_id: UUID
    retry_at: datetime.datetime
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        backend_id = self.backend_id

        upload_id = str(self.upload_id)

        retry_at = self.retry_at.isoformat()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "backend_id": backend_id,
                "upload_id": upload_id,
                "retry_at": retry_at,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        backend_id = d.pop("backend_id")

        upload_id = UUID(d.pop("upload_id"))

        retry_at = datetime.datetime.fromisoformat(d.pop("retry_at"))

        operator_multipart_retry_response = cls(
            backend_id=backend_id,
            upload_id=upload_id,
            retry_at=retry_at,
        )

        operator_multipart_retry_response.additional_properties = d
        return operator_multipart_retry_response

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
