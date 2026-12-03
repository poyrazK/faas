from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.release_event_routing_deferred_retry_reason import (
    ReleaseEventRoutingDeferredRetryReason,
    check_release_event_routing_deferred_retry_reason,
)
from ..models.release_event_routing_deferred_retry_state import (
    ReleaseEventRoutingDeferredRetryState,
    check_release_event_routing_deferred_retry_state,
)
from ..types import UNSET, Unset

T = TypeVar("T", bound="ReleaseEventRoutingDeferredRetry")


@_attrs_define
class ReleaseEventRoutingDeferredRetry:
    """Latest saved capacity-deferred retry for this approved item."""

    state: ReleaseEventRoutingDeferredRetryState
    reason: ReleaseEventRoutingDeferredRetryReason | Unset = UNSET
    """ Reason a deferred retry stopped. """
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        state: str = self.state

        reason: str | Unset = UNSET
        if not isinstance(self.reason, Unset):
            reason = self.reason

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "state": state,
            }
        )
        if reason is not UNSET:
            field_dict["reason"] = reason

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        state = check_release_event_routing_deferred_retry_state(d.pop("state"))

        _reason = d.pop("reason", UNSET)
        reason: ReleaseEventRoutingDeferredRetryReason | Unset
        if isinstance(_reason, Unset):
            reason = UNSET
        else:
            reason = check_release_event_routing_deferred_retry_reason(_reason)

        release_event_routing_deferred_retry = cls(
            state=state,
            reason=reason,
        )

        release_event_routing_deferred_retry.additional_properties = d
        return release_event_routing_deferred_retry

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
