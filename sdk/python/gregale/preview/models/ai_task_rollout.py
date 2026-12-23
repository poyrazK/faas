from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar, cast
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.ai_task_rollout_state import AITaskRolloutState, check_ai_task_rollout_state
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.ai_task_rollout_config import AITaskRolloutConfig


T = TypeVar("T", bound="AITaskRollout")


@_attrs_define
class AITaskRollout:
    """A task rollout and its current state."""

    id: UUID
    config: AITaskRolloutConfig
    """Arms, split and stop rules of a task rollout."""
    prompt: str
    control_revision: datetime.datetime
    candidate_revision: datetime.datetime
    starts_at: datetime.datetime
    closes_at: datetime.datetime
    state: AITaskRolloutState
    reason: str
    revision: int
    decided_at: datetime.datetime | None
    agent_run: str | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        id = str(self.id)

        config = self.config.to_dict()

        prompt = self.prompt

        control_revision = self.control_revision.isoformat()

        candidate_revision = self.candidate_revision.isoformat()

        starts_at = self.starts_at.isoformat()

        closes_at = self.closes_at.isoformat()

        state: str = self.state

        reason = self.reason

        revision = self.revision

        decided_at: None | str
        if isinstance(self.decided_at, datetime.datetime):
            decided_at = self.decided_at.isoformat()
        else:
            decided_at = self.decided_at

        agent_run = self.agent_run

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "id": id,
                "config": config,
                "prompt": prompt,
                "control_revision": control_revision,
                "candidate_revision": candidate_revision,
                "starts_at": starts_at,
                "closes_at": closes_at,
                "state": state,
                "reason": reason,
                "revision": revision,
                "decided_at": decided_at,
            }
        )
        if agent_run is not UNSET:
            field_dict["agent_run"] = agent_run

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.ai_task_rollout_config import AITaskRolloutConfig

        d = dict(src_dict)
        id = UUID(d.pop("id"))

        config = AITaskRolloutConfig.from_dict(d.pop("config"))

        prompt = d.pop("prompt")

        control_revision = datetime.datetime.fromisoformat(d.pop("control_revision"))

        candidate_revision = datetime.datetime.fromisoformat(d.pop("candidate_revision"))

        starts_at = datetime.datetime.fromisoformat(d.pop("starts_at"))

        closes_at = datetime.datetime.fromisoformat(d.pop("closes_at"))

        state = check_ai_task_rollout_state(d.pop("state"))

        reason = d.pop("reason")

        revision = d.pop("revision")

        def _parse_decided_at(data: object) -> datetime.datetime | None:
            if data is None:
                return data
            try:
                if not isinstance(data, str):
                    raise TypeError()
                decided_at_type_0 = datetime.datetime.fromisoformat(data)

                return decided_at_type_0
            except (TypeError, ValueError, AttributeError, KeyError):
                pass
            return cast(datetime.datetime | None, data)

        decided_at = _parse_decided_at(d.pop("decided_at"))

        agent_run = d.pop("agent_run", UNSET)

        ai_task_rollout = cls(
            id=id,
            config=config,
            prompt=prompt,
            control_revision=control_revision,
            candidate_revision=candidate_revision,
            starts_at=starts_at,
            closes_at=closes_at,
            state=state,
            reason=reason,
            revision=revision,
            decided_at=decided_at,
            agent_run=agent_run,
        )

        ai_task_rollout.additional_properties = d
        return ai_task_rollout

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
