from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.hosted_agent_outcome import HostedAgentOutcome


T = TypeVar("T", bound="HostedAgentOutputsDeliveriesItem")


@_attrs_define
class HostedAgentOutputsDeliveriesItem:
    type_: str
    state: str
    attempts: int
    url: str | Unset = UNSET
    truncated: bool | Unset = UNSET
    outcome: HostedAgentOutcome | Unset = UNSET
    """How a finished hosted run ended."""
    finished_at: datetime.datetime | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        type_ = self.type_

        state = self.state

        attempts = self.attempts

        url = self.url

        truncated = self.truncated

        outcome: dict[str, Any] | Unset = UNSET
        if not isinstance(self.outcome, Unset):
            outcome = self.outcome.to_dict()

        finished_at: str | Unset = UNSET
        if not isinstance(self.finished_at, Unset):
            finished_at = self.finished_at.isoformat()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "type": type_,
                "state": state,
                "attempts": attempts,
            }
        )
        if url is not UNSET:
            field_dict["url"] = url
        if truncated is not UNSET:
            field_dict["truncated"] = truncated
        if outcome is not UNSET:
            field_dict["outcome"] = outcome
        if finished_at is not UNSET:
            field_dict["finished_at"] = finished_at

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.hosted_agent_outcome import HostedAgentOutcome

        d = dict(src_dict)
        type_ = d.pop("type")

        state = d.pop("state")

        attempts = d.pop("attempts")

        url = d.pop("url", UNSET)

        truncated = d.pop("truncated", UNSET)

        _outcome = d.pop("outcome", UNSET)
        outcome: HostedAgentOutcome | Unset
        if isinstance(_outcome, Unset):
            outcome = UNSET
        else:
            outcome = HostedAgentOutcome.from_dict(_outcome)

        _finished_at = d.pop("finished_at", UNSET)
        finished_at: datetime.datetime | Unset
        if isinstance(_finished_at, Unset):
            finished_at = UNSET
        else:
            finished_at = datetime.datetime.fromisoformat(_finished_at)

        hosted_agent_outputs_deliveries_item = cls(
            type_=type_,
            state=state,
            attempts=attempts,
            url=url,
            truncated=truncated,
            outcome=outcome,
            finished_at=finished_at,
        )

        hosted_agent_outputs_deliveries_item.additional_properties = d
        return hosted_agent_outputs_deliveries_item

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
