from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.release_funnel_drop_off_accounts_request_period import (
    ReleaseFunnelDropOffAccountsRequestPeriod,
    check_release_funnel_drop_off_accounts_request_period,
)
from ..types import UNSET, Unset

T = TypeVar("T", bound="ReleaseFunnelDropOffAccountsRequest")


@_attrs_define
class ReleaseFunnelDropOffAccountsRequest:
    """Release funnel drop off accounts request."""

    step: int
    """One-based step with a following step."""
    period: ReleaseFunnelDropOffAccountsRequestPeriod
    event: str
    """Path event name, an empty string for no further events, or (other) for other events."""
    segment_index: int | Unset = UNSET
    """Zero-based index in the saved release review's segment rows."""
    after: str | Unset = UNSET
    """Opaque account cursor from the previous page."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        step = self.step

        period: str = self.period

        event = self.event

        segment_index = self.segment_index

        after = self.after

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "step": step,
                "period": period,
                "event": event,
            }
        )
        if segment_index is not UNSET:
            field_dict["segment_index"] = segment_index
        if after is not UNSET:
            field_dict["after"] = after

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        step = d.pop("step")

        period = check_release_funnel_drop_off_accounts_request_period(d.pop("period"))

        event = d.pop("event")

        segment_index = d.pop("segment_index", UNSET)

        after = d.pop("after", UNSET)

        release_funnel_drop_off_accounts_request = cls(
            step=step,
            period=period,
            event=event,
            segment_index=segment_index,
            after=after,
        )

        release_funnel_drop_off_accounts_request.additional_properties = d
        return release_funnel_drop_off_accounts_request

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
