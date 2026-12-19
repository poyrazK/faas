from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.insight_funnel_request import InsightFunnelRequest


T = TypeVar("T", bound="InsightFunnelDropOffRequest")


@_attrs_define
class InsightFunnelDropOffRequest:
    """Insight funnel drop off request."""

    funnel: InsightFunnelRequest
    """A funnel query."""
    step: int
    """One-based funnel step with a following step."""
    accounts_for: str | Unset = UNSET
    """Event key from a returned path. An empty string selects accounts without a subsequent event. Omit to request
    the summary alone."""
    after: UUID | Unset = UNSET
    """Account cursor for the requested path."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        funnel = self.funnel.to_dict()

        step = self.step

        accounts_for = self.accounts_for

        after: str | Unset = UNSET
        if not isinstance(self.after, Unset):
            after = str(self.after)

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "funnel": funnel,
                "step": step,
            }
        )
        if accounts_for is not UNSET:
            field_dict["accounts_for"] = accounts_for
        if after is not UNSET:
            field_dict["after"] = after

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.insight_funnel_request import InsightFunnelRequest

        d = dict(src_dict)
        funnel = InsightFunnelRequest.from_dict(d.pop("funnel"))

        step = d.pop("step")

        accounts_for = d.pop("accounts_for", UNSET)

        _after = d.pop("after", UNSET)
        after: UUID | Unset
        if isinstance(_after, Unset):
            after = UNSET
        else:
            after = UUID(_after)

        insight_funnel_drop_off_request = cls(
            funnel=funnel,
            step=step,
            accounts_for=accounts_for,
            after=after,
        )

        insight_funnel_drop_off_request.additional_properties = d
        return insight_funnel_drop_off_request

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
