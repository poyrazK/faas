from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define

if TYPE_CHECKING:
    from ..models.insight_event_path_branch import InsightEventPathBranch
    from ..models.insight_event_paths_request import InsightEventPathsRequest


T = TypeVar("T", bound="InsightEventPaths")


@_attrs_define
class InsightEventPaths:
    """Insight event paths."""

    query: InsightEventPathsRequest
    """Insight event paths request."""
    root: InsightEventPathBranch
    """Insight event path branch."""
    open_windows: int
    """Accounts whose first starting event does not yet have a complete 30-minute window."""

    def to_dict(self) -> dict[str, Any]:
        query = self.query.to_dict()

        root = self.root.to_dict()

        open_windows = self.open_windows

        field_dict: dict[str, Any] = {}

        field_dict.update(
            {
                "query": query,
                "root": root,
                "open_windows": open_windows,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.insight_event_path_branch import InsightEventPathBranch
        from ..models.insight_event_paths_request import InsightEventPathsRequest

        d = dict(src_dict)
        query = InsightEventPathsRequest.from_dict(d.pop("query"))

        root = InsightEventPathBranch.from_dict(d.pop("root"))

        open_windows = d.pop("open_windows")

        insight_event_paths = cls(
            query=query,
            root=root,
            open_windows=open_windows,
        )

        return insight_event_paths
