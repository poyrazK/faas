from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

T = TypeVar("T", bound="ChooseHostedAgentRunWinnerRequest")


@_attrs_define
class ChooseHostedAgentRunWinnerRequest:
    """The candidate to make the winner of a run that fanned out."""

    run_id: UUID
    """The candidate to choose."""
    deliver: bool | Unset = False
    """Also send its result to where the agent delivers. A comment or check is updated; an email, review or pull
    request is a new one."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        run_id = str(self.run_id)

        deliver = self.deliver

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "run_id": run_id,
            }
        )
        if deliver is not UNSET:
            field_dict["deliver"] = deliver

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        run_id = UUID(d.pop("run_id"))

        deliver = d.pop("deliver", UNSET)

        choose_hosted_agent_run_winner_request = cls(
            run_id=run_id,
            deliver=deliver,
        )

        choose_hosted_agent_run_winner_request.additional_properties = d
        return choose_hosted_agent_run_winner_request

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
