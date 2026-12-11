from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.release_event_routing_handler_retry_item_recovery_status import (
    ReleaseEventRoutingHandlerRetryItemRecoveryStatus,
    check_release_event_routing_handler_retry_item_recovery_status,
)
from ..types import UNSET, Unset

T = TypeVar("T", bound="ReleaseEventRoutingHandlerRetryItemRecovery")


@_attrs_define
class ReleaseEventRoutingHandlerRetryItemRecovery:
    """Recovery details for the original invocation and the exact retry generation."""

    status: ReleaseEventRoutingHandlerRetryItemRecoveryStatus
    """Whether a stored follow-up is in progress or has a confirmed success for the exact replay."""
    followup_selection_id: UUID | Unset = UNSET
    """Follow-up selection supporting the reported status when one is retained."""
    followup_replay_invocation_id: UUID | Unset = UNSET
    """Exact replay recorded by that follow-up."""
    followup_results_url: str | Unset = UNSET
    """Relative API URL for the supporting follow-up selection."""
    followup_dashboard_url: str | Unset = UNSET
    """Relative release dashboard URL for the supporting follow-up selection."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        status: str = self.status

        followup_selection_id: str | Unset = UNSET
        if not isinstance(self.followup_selection_id, Unset):
            followup_selection_id = str(self.followup_selection_id)

        followup_replay_invocation_id: str | Unset = UNSET
        if not isinstance(self.followup_replay_invocation_id, Unset):
            followup_replay_invocation_id = str(self.followup_replay_invocation_id)

        followup_results_url = self.followup_results_url

        followup_dashboard_url = self.followup_dashboard_url

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "status": status,
            }
        )
        if followup_selection_id is not UNSET:
            field_dict["followup_selection_id"] = followup_selection_id
        if followup_replay_invocation_id is not UNSET:
            field_dict["followup_replay_invocation_id"] = followup_replay_invocation_id
        if followup_results_url is not UNSET:
            field_dict["followup_results_url"] = followup_results_url
        if followup_dashboard_url is not UNSET:
            field_dict["followup_dashboard_url"] = followup_dashboard_url

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        status = check_release_event_routing_handler_retry_item_recovery_status(d.pop("status"))

        _followup_selection_id = d.pop("followup_selection_id", UNSET)
        followup_selection_id: UUID | Unset
        if isinstance(_followup_selection_id, Unset):
            followup_selection_id = UNSET
        else:
            followup_selection_id = UUID(_followup_selection_id)

        _followup_replay_invocation_id = d.pop("followup_replay_invocation_id", UNSET)
        followup_replay_invocation_id: UUID | Unset
        if isinstance(_followup_replay_invocation_id, Unset):
            followup_replay_invocation_id = UNSET
        else:
            followup_replay_invocation_id = UUID(_followup_replay_invocation_id)

        followup_results_url = d.pop("followup_results_url", UNSET)

        followup_dashboard_url = d.pop("followup_dashboard_url", UNSET)

        release_event_routing_handler_retry_item_recovery = cls(
            status=status,
            followup_selection_id=followup_selection_id,
            followup_replay_invocation_id=followup_replay_invocation_id,
            followup_results_url=followup_results_url,
            followup_dashboard_url=followup_dashboard_url,
        )

        release_event_routing_handler_retry_item_recovery.additional_properties = d
        return release_event_routing_handler_retry_item_recovery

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
