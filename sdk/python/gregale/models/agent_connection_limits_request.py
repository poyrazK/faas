from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar, cast

from attrs import define as _attrs_define

from ..types import UNSET, Unset

T = TypeVar("T", bound="AgentConnectionLimitsRequest")


@_attrs_define
class AgentConnectionLimitsRequest:
    """Changes an agent connection's limits: a field left out keeps its setting, null returns it to the plan's default."""

    sandboxes: int | None | Unset = UNSET
    """Open sandbox sessions the agent may hold."""
    run_sandboxes: int | None | Unset = UNSET
    """Open sandbox sessions one keyless CI run may hold; at most sandboxes."""
    writes_per_minute: int | None | Unset = UNSET
    """Writes (POST, PUT, PATCH, DELETE) a minute."""
    default: bool | Unset = UNSET
    """Return every limit to the plan's default; send no limit with it."""
    resume: bool | Unset = UNSET
    """End a pause the failure breaker started."""

    def to_dict(self) -> dict[str, Any]:
        sandboxes: int | None | Unset
        if isinstance(self.sandboxes, Unset):
            sandboxes = UNSET
        else:
            sandboxes = self.sandboxes

        run_sandboxes: int | None | Unset
        if isinstance(self.run_sandboxes, Unset):
            run_sandboxes = UNSET
        else:
            run_sandboxes = self.run_sandboxes

        writes_per_minute: int | None | Unset
        if isinstance(self.writes_per_minute, Unset):
            writes_per_minute = UNSET
        else:
            writes_per_minute = self.writes_per_minute

        default = self.default

        resume = self.resume

        field_dict: dict[str, Any] = {}

        field_dict.update({})
        if sandboxes is not UNSET:
            field_dict["sandboxes"] = sandboxes
        if run_sandboxes is not UNSET:
            field_dict["run_sandboxes"] = run_sandboxes
        if writes_per_minute is not UNSET:
            field_dict["writes_per_minute"] = writes_per_minute
        if default is not UNSET:
            field_dict["default"] = default
        if resume is not UNSET:
            field_dict["resume"] = resume

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)

        def _parse_sandboxes(data: object) -> int | None | Unset:
            if data is None:
                return data
            if isinstance(data, Unset):
                return data
            return cast(int | None | Unset, data)

        sandboxes = _parse_sandboxes(d.pop("sandboxes", UNSET))

        def _parse_run_sandboxes(data: object) -> int | None | Unset:
            if data is None:
                return data
            if isinstance(data, Unset):
                return data
            return cast(int | None | Unset, data)

        run_sandboxes = _parse_run_sandboxes(d.pop("run_sandboxes", UNSET))

        def _parse_writes_per_minute(data: object) -> int | None | Unset:
            if data is None:
                return data
            if isinstance(data, Unset):
                return data
            return cast(int | None | Unset, data)

        writes_per_minute = _parse_writes_per_minute(d.pop("writes_per_minute", UNSET))

        default = d.pop("default", UNSET)

        resume = d.pop("resume", UNSET)

        agent_connection_limits_request = cls(
            sandboxes=sandboxes,
            run_sandboxes=run_sandboxes,
            writes_per_minute=writes_per_minute,
            default=default,
            resume=resume,
        )

        return agent_connection_limits_request
