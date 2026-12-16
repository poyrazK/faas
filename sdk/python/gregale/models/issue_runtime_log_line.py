from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.issue_runtime_log_line_stream import IssueRuntimeLogLineStream, check_issue_runtime_log_line_stream

T = TypeVar("T", bound="IssueRuntimeLogLine")


@_attrs_define
class IssueRuntimeLogLine:
    """One archived log line the instance wrote before a runtime failure."""

    at: datetime.datetime
    stream: IssueRuntimeLogLineStream
    line: str
    """Redacted and capped at 1 KiB, like an exception message."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        at = self.at.isoformat()

        stream: str = self.stream

        line = self.line

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "at": at,
                "stream": stream,
                "line": line,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        at = datetime.datetime.fromisoformat(d.pop("at"))

        stream = check_issue_runtime_log_line_stream(d.pop("stream"))

        line = d.pop("line")

        issue_runtime_log_line = cls(
            at=at,
            stream=stream,
            line=line,
        )

        issue_runtime_log_line.additional_properties = d
        return issue_runtime_log_line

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
