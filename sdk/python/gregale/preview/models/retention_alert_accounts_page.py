from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.retention_alert_account import RetentionAlertAccount


T = TypeVar("T", bound="RetentionAlertAccountsPage")


@_attrs_define
class RetentionAlertAccountsPage:
    """Retention alert accounts page."""

    from_: datetime.datetime
    """Inclusive start of the latest cohort's checkpoint window."""
    until: datetime.datetime
    """Exclusive end of the checkpoint window."""
    missed: int
    """Number of accounts that missed the checkpoint when the alert fired."""
    total: int
    """Number of saved accounts still present in the project account directory."""
    accounts: list[RetentionAlertAccount]
    next_cursor: UUID | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        from_ = self.from_.isoformat()

        until = self.until.isoformat()

        missed = self.missed

        total = self.total

        accounts = []
        for accounts_item_data in self.accounts:
            accounts_item = accounts_item_data.to_dict()
            accounts.append(accounts_item)

        next_cursor: str | Unset = UNSET
        if not isinstance(self.next_cursor, Unset):
            next_cursor = str(self.next_cursor)

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "from": from_,
                "until": until,
                "missed": missed,
                "total": total,
                "accounts": accounts,
            }
        )
        if next_cursor is not UNSET:
            field_dict["next_cursor"] = next_cursor

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.retention_alert_account import RetentionAlertAccount

        d = dict(src_dict)
        from_ = datetime.datetime.fromisoformat(d.pop("from"))

        until = datetime.datetime.fromisoformat(d.pop("until"))

        missed = d.pop("missed")

        total = d.pop("total")

        accounts = []
        _accounts = d.pop("accounts")
        for accounts_item_data in _accounts:
            accounts_item = RetentionAlertAccount.from_dict(accounts_item_data)

            accounts.append(accounts_item)

        _next_cursor = d.pop("next_cursor", UNSET)
        next_cursor: UUID | Unset
        if isinstance(_next_cursor, Unset):
            next_cursor = UNSET
        else:
            next_cursor = UUID(_next_cursor)

        retention_alert_accounts_page = cls(
            from_=from_,
            until=until,
            missed=missed,
            total=total,
            accounts=accounts,
            next_cursor=next_cursor,
        )

        retention_alert_accounts_page.additional_properties = d
        return retention_alert_accounts_page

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
