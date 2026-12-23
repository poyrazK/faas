from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define

from ..types import UNSET, Unset

T = TypeVar("T", bound="InsightEventPathBranch")


@_attrs_define
class InsightEventPathBranch:
    """Insight event path branch."""

    event: str
    accounts: int
    stopped_accounts: int
    """Accounts whose complete window had no event after this prefix within the displayed depth."""
    other_accounts: int
    """Accounts following the less common next events grouped below the five displayed branches."""
    children: list[InsightEventPathBranch] | Unset = UNSET

    def to_dict(self) -> dict[str, Any]:
        event = self.event

        accounts = self.accounts

        stopped_accounts = self.stopped_accounts

        other_accounts = self.other_accounts

        children: list[dict[str, Any]] | Unset = UNSET
        if not isinstance(self.children, Unset):
            children = []
            for children_item_data in self.children:
                children_item = children_item_data.to_dict()
                children.append(children_item)

        field_dict: dict[str, Any] = {}

        field_dict.update(
            {
                "event": event,
                "accounts": accounts,
                "stopped_accounts": stopped_accounts,
                "other_accounts": other_accounts,
            }
        )
        if children is not UNSET:
            field_dict["children"] = children

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        event = d.pop("event")

        accounts = d.pop("accounts")

        stopped_accounts = d.pop("stopped_accounts")

        other_accounts = d.pop("other_accounts")

        _children = d.pop("children", UNSET)
        children: list[InsightEventPathBranch] | Unset = UNSET
        if _children is not UNSET:
            children = []
            for children_item_data in _children:
                children_item = InsightEventPathBranch.from_dict(children_item_data)

                children.append(children_item)

        insight_event_path_branch = cls(
            event=event,
            accounts=accounts,
            stopped_accounts=stopped_accounts,
            other_accounts=other_accounts,
            children=children,
        )

        return insight_event_path_branch
