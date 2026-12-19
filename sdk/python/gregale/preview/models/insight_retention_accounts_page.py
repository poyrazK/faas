from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.insight_retention_account import InsightRetentionAccount


T = TypeVar("T", bound="InsightRetentionAccountsPage")


@_attrs_define
class InsightRetentionAccountsPage:
    """Insight retention accounts page."""

    from_: datetime.datetime
    until: datetime.datetime
    eligible: int
    """Accounts whose return period has ended."""
    returned: int
    """Eligible accounts with at least one qualifying return."""
    accounts: list[InsightRetentionAccount]
    truncated: bool
    """The retention query reached its unit limit."""
    next_cursor: UUID | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        from_ = self.from_.isoformat()

        until = self.until.isoformat()

        eligible = self.eligible

        returned = self.returned

        accounts = []
        for accounts_item_data in self.accounts:
            accounts_item = accounts_item_data.to_dict()
            accounts.append(accounts_item)

        truncated = self.truncated

        next_cursor: str | Unset = UNSET
        if not isinstance(self.next_cursor, Unset):
            next_cursor = str(self.next_cursor)

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "from": from_,
                "until": until,
                "eligible": eligible,
                "returned": returned,
                "accounts": accounts,
                "truncated": truncated,
            }
        )
        if next_cursor is not UNSET:
            field_dict["next_cursor"] = next_cursor

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.insight_retention_account import InsightRetentionAccount

        d = dict(src_dict)
        from_ = datetime.datetime.fromisoformat(d.pop("from"))

        until = datetime.datetime.fromisoformat(d.pop("until"))

        eligible = d.pop("eligible")

        returned = d.pop("returned")

        accounts = []
        _accounts = d.pop("accounts")
        for accounts_item_data in _accounts:
            accounts_item = InsightRetentionAccount.from_dict(accounts_item_data)

            accounts.append(accounts_item)

        truncated = d.pop("truncated")

        _next_cursor = d.pop("next_cursor", UNSET)
        next_cursor: UUID | Unset
        if isinstance(_next_cursor, Unset):
            next_cursor = UNSET
        else:
            next_cursor = UUID(_next_cursor)

        insight_retention_accounts_page = cls(
            from_=from_,
            until=until,
            eligible=eligible,
            returned=returned,
            accounts=accounts,
            truncated=truncated,
            next_cursor=next_cursor,
        )

        insight_retention_accounts_page.additional_properties = d
        return insight_retention_accounts_page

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
