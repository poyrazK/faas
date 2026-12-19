from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.insight_funnel_account import InsightFunnelAccount


T = TypeVar("T", bound="InsightFunnelAccountsPage")


@_attrs_define
class InsightFunnelAccountsPage:
    """Insight funnel accounts page."""

    from_: datetime.datetime
    until: datetime.datetime
    as_of: datetime.datetime
    total: int
    """Matching accounts within the query's unit limit."""
    accounts: list[InsightFunnelAccount]
    truncated: bool
    """The funnel query reached its unit limit."""
    next_cursor: str | Unset = UNSET
    """Opaque cursor for the next page in the requested sort order."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        from_ = self.from_.isoformat()

        until = self.until.isoformat()

        as_of = self.as_of.isoformat()

        total = self.total

        accounts = []
        for accounts_item_data in self.accounts:
            accounts_item = accounts_item_data.to_dict()
            accounts.append(accounts_item)

        truncated = self.truncated

        next_cursor = self.next_cursor

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "from": from_,
                "until": until,
                "as_of": as_of,
                "total": total,
                "accounts": accounts,
                "truncated": truncated,
            }
        )
        if next_cursor is not UNSET:
            field_dict["next_cursor"] = next_cursor

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.insight_funnel_account import InsightFunnelAccount

        d = dict(src_dict)
        from_ = datetime.datetime.fromisoformat(d.pop("from"))

        until = datetime.datetime.fromisoformat(d.pop("until"))

        as_of = datetime.datetime.fromisoformat(d.pop("as_of"))

        total = d.pop("total")

        accounts = []
        _accounts = d.pop("accounts")
        for accounts_item_data in _accounts:
            accounts_item = InsightFunnelAccount.from_dict(accounts_item_data)

            accounts.append(accounts_item)

        truncated = d.pop("truncated")

        next_cursor = d.pop("next_cursor", UNSET)

        insight_funnel_accounts_page = cls(
            from_=from_,
            until=until,
            as_of=as_of,
            total=total,
            accounts=accounts,
            truncated=truncated,
            next_cursor=next_cursor,
        )

        insight_funnel_accounts_page.additional_properties = d
        return insight_funnel_accounts_page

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
