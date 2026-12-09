from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.preview_build_log_page_status import PreviewBuildLogPageStatus, check_preview_build_log_page_status

if TYPE_CHECKING:
    from ..models.preview_build_log_line import PreviewBuildLogLine


T = TypeVar("T", bound="PreviewBuildLogPage")


@_attrs_define
class PreviewBuildLogPage:
    """A forward page of retained build output for a pinned preview build."""

    build_id: UUID
    status: PreviewBuildLogPageStatus
    lines: list[PreviewBuildLogLine]
    after_seq: str
    next_after_seq: str
    more: bool
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        build_id = str(self.build_id)

        status: str = self.status

        lines = []
        for lines_item_data in self.lines:
            lines_item = lines_item_data.to_dict()
            lines.append(lines_item)

        after_seq = self.after_seq

        next_after_seq = self.next_after_seq

        more = self.more

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "build_id": build_id,
                "status": status,
                "lines": lines,
                "after_seq": after_seq,
                "next_after_seq": next_after_seq,
                "more": more,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.preview_build_log_line import PreviewBuildLogLine

        d = dict(src_dict)
        build_id = UUID(d.pop("build_id"))

        status = check_preview_build_log_page_status(d.pop("status"))

        lines = []
        _lines = d.pop("lines")
        for lines_item_data in _lines:
            lines_item = PreviewBuildLogLine.from_dict(lines_item_data)

            lines.append(lines_item)

        after_seq = d.pop("after_seq")

        next_after_seq = d.pop("next_after_seq")

        more = d.pop("more")

        preview_build_log_page = cls(
            build_id=build_id,
            status=status,
            lines=lines,
            after_seq=after_seq,
            next_after_seq=next_after_seq,
            more=more,
        )

        preview_build_log_page.additional_properties = d
        return preview_build_log_page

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
