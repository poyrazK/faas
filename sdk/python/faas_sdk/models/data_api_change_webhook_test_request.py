from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define

from ..models.data_api_change_webhook_test_request_op import (
    DataAPIChangeWebhookTestRequestOp,
    check_data_api_change_webhook_test_request_op,
)
from ..types import UNSET, Unset

T = TypeVar("T", bound="DataAPIChangeWebhookTestRequest")


@_attrs_define
class DataAPIChangeWebhookTestRequest:
    """Which rule a test delivery samples (ADR-20261130140000); both default to the webhook's first rule and its first
    operation.

    """

    table: str | Unset = UNSET
    """SCHEMA.TABLE of one of the webhook's rules."""
    op: DataAPIChangeWebhookTestRequestOp | Unset = UNSET

    def to_dict(self) -> dict[str, Any]:
        table = self.table

        op: str | Unset = UNSET
        if not isinstance(self.op, Unset):
            op = self.op

        field_dict: dict[str, Any] = {}

        field_dict.update({})
        if table is not UNSET:
            field_dict["table"] = table
        if op is not UNSET:
            field_dict["op"] = op

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        table = d.pop("table", UNSET)

        _op = d.pop("op", UNSET)
        op: DataAPIChangeWebhookTestRequestOp | Unset
        if isinstance(_op, Unset):
            op = UNSET
        else:
            op = check_data_api_change_webhook_test_request_op(_op)

        data_api_change_webhook_test_request = cls(
            table=table,
            op=op,
        )

        return data_api_change_webhook_test_request
