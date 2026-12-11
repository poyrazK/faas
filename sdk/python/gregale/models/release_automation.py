from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.release_automation_mode import ReleaseAutomationMode, check_release_automation_mode
from ..models.release_automation_rollout import ReleaseAutomationRollout, check_release_automation_rollout
from ..types import UNSET, Unset

T = TypeVar("T", bound="ReleaseAutomation")


@_attrs_define
class ReleaseAutomation:
    """An app’s automatic promotion policy and its current progress."""

    mode: ReleaseAutomationMode
    generation: int
    deployment_id: UUID | Unset = UNSET
    phase: str | Unset = UNSET
    blocker: str | Unset = UNSET
    message: str | Unset = UNSET
    rollout: ReleaseAutomationRollout | Unset = UNSET
    canary_step: int | Unset = UNSET
    """One-based canary step"""
    canary_total_steps: int | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        mode: str = self.mode

        generation = self.generation

        deployment_id: str | Unset = UNSET
        if not isinstance(self.deployment_id, Unset):
            deployment_id = str(self.deployment_id)

        phase = self.phase

        blocker = self.blocker

        message = self.message

        rollout: str | Unset = UNSET
        if not isinstance(self.rollout, Unset):
            rollout = self.rollout

        canary_step = self.canary_step

        canary_total_steps = self.canary_total_steps

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "mode": mode,
                "generation": generation,
            }
        )
        if deployment_id is not UNSET:
            field_dict["deployment_id"] = deployment_id
        if phase is not UNSET:
            field_dict["phase"] = phase
        if blocker is not UNSET:
            field_dict["blocker"] = blocker
        if message is not UNSET:
            field_dict["message"] = message
        if rollout is not UNSET:
            field_dict["rollout"] = rollout
        if canary_step is not UNSET:
            field_dict["canary_step"] = canary_step
        if canary_total_steps is not UNSET:
            field_dict["canary_total_steps"] = canary_total_steps

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        mode = check_release_automation_mode(d.pop("mode"))

        generation = d.pop("generation")

        _deployment_id = d.pop("deployment_id", UNSET)
        deployment_id: UUID | Unset
        if isinstance(_deployment_id, Unset):
            deployment_id = UNSET
        else:
            deployment_id = UUID(_deployment_id)

        phase = d.pop("phase", UNSET)

        blocker = d.pop("blocker", UNSET)

        message = d.pop("message", UNSET)

        _rollout = d.pop("rollout", UNSET)
        rollout: ReleaseAutomationRollout | Unset
        if isinstance(_rollout, Unset):
            rollout = UNSET
        else:
            rollout = check_release_automation_rollout(_rollout)

        canary_step = d.pop("canary_step", UNSET)

        canary_total_steps = d.pop("canary_total_steps", UNSET)

        release_automation = cls(
            mode=mode,
            generation=generation,
            deployment_id=deployment_id,
            phase=phase,
            blocker=blocker,
            message=message,
            rollout=rollout,
            canary_step=canary_step,
            canary_total_steps=canary_total_steps,
        )

        release_automation.additional_properties = d
        return release_automation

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
