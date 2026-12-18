from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

T = TypeVar("T", bound="AccountSandboxCloseResponse")


@_attrs_define
class AccountSandboxCloseResponse:
    """The sandbox sessions an operator close closed or asked agentd to close."""

    account_id: UUID
    closed: list[UUID]
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        account_id = str(self.account_id)

        closed = []
        for closed_item_data in self.closed:
            closed_item = str(closed_item_data)
            closed.append(closed_item)

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "account_id": account_id,
                "closed": closed,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        account_id = UUID(d.pop("account_id"))

        closed = []
        _closed = d.pop("closed")
        for closed_item_data in _closed:
            closed_item = UUID(closed_item_data)

            closed.append(closed_item)

        account_sandbox_close_response = cls(
            account_id=account_id,
            closed=closed,
        )

        account_sandbox_close_response.additional_properties = d
        return account_sandbox_close_response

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
