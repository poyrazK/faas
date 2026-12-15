from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.agent_connection_pause_view import AgentConnectionPauseView
    from ..models.agent_limit_value import AgentLimitValue


T = TypeVar("T", bound="AgentConnectionLimitsResponse")


@_attrs_define
class AgentConnectionLimitsResponse:
    """An agent connection's limits: open sandboxes, writes a minute, the failure breaker and any pause."""

    key_id: str
    sandboxes: AgentLimitValue
    """One of an agent connection's limits."""
    run_sandboxes: AgentLimitValue
    """One of an agent connection's limits."""
    writes_per_minute: AgentLimitValue
    """One of an agent connection's limits."""
    failure_threshold: int
    """Failed writes in a row that pause the connection's writes."""
    pause_seconds: int
    """How long such a pause lasts."""
    pause: AgentConnectionPauseView | Unset = UNSET
    """A pause the failure breaker started. It names the last failed write, never its body."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        key_id = self.key_id

        sandboxes = self.sandboxes.to_dict()

        run_sandboxes = self.run_sandboxes.to_dict()

        writes_per_minute = self.writes_per_minute.to_dict()

        failure_threshold = self.failure_threshold

        pause_seconds = self.pause_seconds

        pause: dict[str, Any] | Unset = UNSET
        if not isinstance(self.pause, Unset):
            pause = self.pause.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "key_id": key_id,
                "sandboxes": sandboxes,
                "run_sandboxes": run_sandboxes,
                "writes_per_minute": writes_per_minute,
                "failure_threshold": failure_threshold,
                "pause_seconds": pause_seconds,
            }
        )
        if pause is not UNSET:
            field_dict["pause"] = pause

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.agent_connection_pause_view import AgentConnectionPauseView
        from ..models.agent_limit_value import AgentLimitValue

        d = dict(src_dict)
        key_id = d.pop("key_id")

        sandboxes = AgentLimitValue.from_dict(d.pop("sandboxes"))

        run_sandboxes = AgentLimitValue.from_dict(d.pop("run_sandboxes"))

        writes_per_minute = AgentLimitValue.from_dict(d.pop("writes_per_minute"))

        failure_threshold = d.pop("failure_threshold")

        pause_seconds = d.pop("pause_seconds")

        _pause = d.pop("pause", UNSET)
        pause: AgentConnectionPauseView | Unset
        if isinstance(_pause, Unset):
            pause = UNSET
        else:
            pause = AgentConnectionPauseView.from_dict(_pause)

        agent_connection_limits_response = cls(
            key_id=key_id,
            sandboxes=sandboxes,
            run_sandboxes=run_sandboxes,
            writes_per_minute=writes_per_minute,
            failure_threshold=failure_threshold,
            pause_seconds=pause_seconds,
            pause=pause,
        )

        agent_connection_limits_response.additional_properties = d
        return agent_connection_limits_response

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
