from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.operator_multipart_recovery_item_operation import (
    OperatorMultipartRecoveryItemOperation,
    check_operator_multipart_recovery_item_operation,
)
from ..types import UNSET, Unset

T = TypeVar("T", bound="OperatorMultipartRecoveryItem")


@_attrs_define
class OperatorMultipartRecoveryItem:
    """One upload awaiting or undergoing recovery, identified by Gregale IDs."""

    upload_id: UUID
    account_id: UUID
    app_id: UUID
    bucket_id: UUID
    operation: OperatorMultipartRecoveryItemOperation
    retry_at: datetime.datetime
    lease_active: bool
    first_failed_at: datetime.datetime | Unset = UNSET
    last_error_code: str | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        upload_id = str(self.upload_id)

        account_id = str(self.account_id)

        app_id = str(self.app_id)

        bucket_id = str(self.bucket_id)

        operation: str = self.operation

        retry_at = self.retry_at.isoformat()

        lease_active = self.lease_active

        first_failed_at: str | Unset = UNSET
        if not isinstance(self.first_failed_at, Unset):
            first_failed_at = self.first_failed_at.isoformat()

        last_error_code = self.last_error_code

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "upload_id": upload_id,
                "account_id": account_id,
                "app_id": app_id,
                "bucket_id": bucket_id,
                "operation": operation,
                "retry_at": retry_at,
                "lease_active": lease_active,
            }
        )
        if first_failed_at is not UNSET:
            field_dict["first_failed_at"] = first_failed_at
        if last_error_code is not UNSET:
            field_dict["last_error_code"] = last_error_code

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        upload_id = UUID(d.pop("upload_id"))

        account_id = UUID(d.pop("account_id"))

        app_id = UUID(d.pop("app_id"))

        bucket_id = UUID(d.pop("bucket_id"))

        operation = check_operator_multipart_recovery_item_operation(d.pop("operation"))

        retry_at = datetime.datetime.fromisoformat(d.pop("retry_at"))

        lease_active = d.pop("lease_active")

        _first_failed_at = d.pop("first_failed_at", UNSET)
        first_failed_at: datetime.datetime | Unset
        if isinstance(_first_failed_at, Unset):
            first_failed_at = UNSET
        else:
            first_failed_at = datetime.datetime.fromisoformat(_first_failed_at)

        last_error_code = d.pop("last_error_code", UNSET)

        operator_multipart_recovery_item = cls(
            upload_id=upload_id,
            account_id=account_id,
            app_id=app_id,
            bucket_id=bucket_id,
            operation=operation,
            retry_at=retry_at,
            lease_active=lease_active,
            first_failed_at=first_failed_at,
            last_error_code=last_error_code,
        )

        operator_multipart_recovery_item.additional_properties = d
        return operator_multipart_recovery_item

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
