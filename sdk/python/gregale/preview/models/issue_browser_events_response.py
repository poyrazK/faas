from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

if TYPE_CHECKING:
    from ..models.issue_browser_events_dropped import IssueBrowserEventsDropped


T = TypeVar("T", bound="IssueBrowserEventsResponse")


@_attrs_define
class IssueBrowserEventsResponse:
    """How many events of a batch were kept and dropped."""

    accepted: int
    dropped: IssueBrowserEventsDropped
    """Events that were not kept: malformed, not the page's own (a browser extension, or a script the browser
    hides), or over the app's limits."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        accepted = self.accepted

        dropped = self.dropped.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "accepted": accepted,
                "dropped": dropped,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.issue_browser_events_dropped import IssueBrowserEventsDropped

        d = dict(src_dict)
        accepted = d.pop("accepted")

        dropped = IssueBrowserEventsDropped.from_dict(d.pop("dropped"))

        issue_browser_events_response = cls(
            accepted=accepted,
            dropped=dropped,
        )

        issue_browser_events_response.additional_properties = d
        return issue_browser_events_response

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
