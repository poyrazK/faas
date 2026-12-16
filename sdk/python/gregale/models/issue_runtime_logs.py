from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.issue_runtime_logs_status import IssueRuntimeLogsStatus, check_issue_runtime_logs_status

if TYPE_CHECKING:
    from ..models.issue_runtime_log_line import IssueRuntimeLogLine


T = TypeVar("T", bound="IssueRuntimeLogs")


@_attrs_define
class IssueRuntimeLogs:
    """A runtime failure occurrence's last log lines (ADR-20261215205834): pending until the instance's log archive is
    read, attached with up to 20 redacted lines from the five minutes before the failure (oldest first), or none when
    nothing was archived within 15 minutes. Present only in issue detail; never sent in webhooks, Slack, email or
    tracker tickets.

    """

    status: IssueRuntimeLogsStatus
    lines: list[IssueRuntimeLogLine]
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        status: str = self.status

        lines = []
        for lines_item_data in self.lines:
            lines_item = lines_item_data.to_dict()
            lines.append(lines_item)

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "status": status,
                "lines": lines,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.issue_runtime_log_line import IssueRuntimeLogLine

        d = dict(src_dict)
        status = check_issue_runtime_logs_status(d.pop("status"))

        lines = []
        _lines = d.pop("lines")
        for lines_item_data in _lines:
            lines_item = IssueRuntimeLogLine.from_dict(lines_item_data)

            lines.append(lines_item)

        issue_runtime_logs = cls(
            status=status,
            lines=lines,
        )

        issue_runtime_logs.additional_properties = d
        return issue_runtime_logs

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
