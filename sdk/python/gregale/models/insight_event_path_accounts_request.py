from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar, cast
from uuid import UUID

from attrs import define as _attrs_define

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.insight_event_paths_request import InsightEventPathsRequest


T = TypeVar("T", bound="InsightEventPathAccountsRequest")


@_attrs_define
class InsightEventPathAccountsRequest:
    """Insight event path accounts request."""

    query: InsightEventPathsRequest
    """Insight event paths request."""
    prefix: list[str]
    """Ordered follow-up events in a branch. An empty prefix starts at the root."""
    terminal: bool | Unset = UNSET
    """Match accounts with no further event after the prefix. Applies before the third follow-up step."""
    after: UUID | Unset = UNSET
    """Cursor returned by the previous page (in InsightEventPathAccountsRequest)."""

    def to_dict(self) -> dict[str, Any]:
        query = self.query.to_dict()

        prefix = self.prefix

        terminal = self.terminal

        after: str | Unset = UNSET
        if not isinstance(self.after, Unset):
            after = str(self.after)

        field_dict: dict[str, Any] = {}

        field_dict.update(
            {
                "query": query,
                "prefix": prefix,
            }
        )
        if terminal is not UNSET:
            field_dict["terminal"] = terminal
        if after is not UNSET:
            field_dict["after"] = after

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.insight_event_paths_request import InsightEventPathsRequest

        d = dict(src_dict)
        query = InsightEventPathsRequest.from_dict(d.pop("query"))

        prefix = cast(list[str], d.pop("prefix"))

        terminal = d.pop("terminal", UNSET)

        _after = d.pop("after", UNSET)
        after: UUID | Unset
        if isinstance(_after, Unset):
            after = UNSET
        else:
            after = UUID(_after)

        insight_event_path_accounts_request = cls(
            query=query,
            prefix=prefix,
            terminal=terminal,
            after=after,
        )

        return insight_event_path_accounts_request
