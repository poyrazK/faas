from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.execution_path_history_window import ExecutionPathHistoryWindow


T = TypeVar("T", bound="ExecutionPathHistoryResponse")


@_attrs_define
class ExecutionPathHistoryResponse:
    """How an app's requests were served (warm, restored or booted) over two windows."""

    from_: datetime.datetime
    until: datetime.datetime
    budget_ms: int
    hours: list[ExecutionPathHistoryWindow]
    previous: ExecutionPathHistoryWindow
    """Execution path breakdown for one time window."""
    current: ExecutionPathHistoryWindow
    """Execution path breakdown for one time window."""
    first_observed_hour: datetime.datetime | Unset = UNSET
    """First hour in this response with recorded execution-path data."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        from_ = self.from_.isoformat()

        until = self.until.isoformat()

        budget_ms = self.budget_ms

        hours = []
        for hours_item_data in self.hours:
            hours_item = hours_item_data.to_dict()
            hours.append(hours_item)

        previous = self.previous.to_dict()

        current = self.current.to_dict()

        first_observed_hour: str | Unset = UNSET
        if not isinstance(self.first_observed_hour, Unset):
            first_observed_hour = self.first_observed_hour.isoformat()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "from": from_,
                "until": until,
                "budget_ms": budget_ms,
                "hours": hours,
                "previous": previous,
                "current": current,
            }
        )
        if first_observed_hour is not UNSET:
            field_dict["first_observed_hour"] = first_observed_hour

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.execution_path_history_window import ExecutionPathHistoryWindow

        d = dict(src_dict)
        from_ = datetime.datetime.fromisoformat(d.pop("from"))

        until = datetime.datetime.fromisoformat(d.pop("until"))

        budget_ms = d.pop("budget_ms")

        hours = []
        _hours = d.pop("hours")
        for hours_item_data in _hours:
            hours_item = ExecutionPathHistoryWindow.from_dict(hours_item_data)

            hours.append(hours_item)

        previous = ExecutionPathHistoryWindow.from_dict(d.pop("previous"))

        current = ExecutionPathHistoryWindow.from_dict(d.pop("current"))

        _first_observed_hour = d.pop("first_observed_hour", UNSET)
        first_observed_hour: datetime.datetime | Unset
        if isinstance(_first_observed_hour, Unset):
            first_observed_hour = UNSET
        else:
            first_observed_hour = datetime.datetime.fromisoformat(_first_observed_hour)

        execution_path_history_response = cls(
            from_=from_,
            until=until,
            budget_ms=budget_ms,
            hours=hours,
            previous=previous,
            current=current,
            first_observed_hour=first_observed_hour,
        )

        execution_path_history_response.additional_properties = d
        return execution_path_history_response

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
