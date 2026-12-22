from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

T = TypeVar("T", bound="AITaskAgentPins")


@_attrs_define
class AITaskAgentPins:
    """Agent build pins that a rollout's canary split is held to."""

    account_id: UUID
    app_id: UUID
    deployment_id: UUID
    build_id: UUID
    commit_sha: str
    prompt_id: UUID
    prompt_version: int
    control_route: UUID
    control_revision_us: int
    candidate_route: UUID
    candidate_revision_us: int
    task_type: str
    success_rule: str
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        account_id = str(self.account_id)

        app_id = str(self.app_id)

        deployment_id = str(self.deployment_id)

        build_id = str(self.build_id)

        commit_sha = self.commit_sha

        prompt_id = str(self.prompt_id)

        prompt_version = self.prompt_version

        control_route = str(self.control_route)

        control_revision_us = self.control_revision_us

        candidate_route = str(self.candidate_route)

        candidate_revision_us = self.candidate_revision_us

        task_type = self.task_type

        success_rule = self.success_rule

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "account_id": account_id,
                "app_id": app_id,
                "deployment_id": deployment_id,
                "build_id": build_id,
                "commit_sha": commit_sha,
                "prompt_id": prompt_id,
                "prompt_version": prompt_version,
                "control_route": control_route,
                "control_revision_us": control_revision_us,
                "candidate_route": candidate_route,
                "candidate_revision_us": candidate_revision_us,
                "task_type": task_type,
                "success_rule": success_rule,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        account_id = UUID(d.pop("account_id"))

        app_id = UUID(d.pop("app_id"))

        deployment_id = UUID(d.pop("deployment_id"))

        build_id = UUID(d.pop("build_id"))

        commit_sha = d.pop("commit_sha")

        prompt_id = UUID(d.pop("prompt_id"))

        prompt_version = d.pop("prompt_version")

        control_route = UUID(d.pop("control_route"))

        control_revision_us = d.pop("control_revision_us")

        candidate_route = UUID(d.pop("candidate_route"))

        candidate_revision_us = d.pop("candidate_revision_us")

        task_type = d.pop("task_type")

        success_rule = d.pop("success_rule")

        ai_task_agent_pins = cls(
            account_id=account_id,
            app_id=app_id,
            deployment_id=deployment_id,
            build_id=build_id,
            commit_sha=commit_sha,
            prompt_id=prompt_id,
            prompt_version=prompt_version,
            control_route=control_route,
            control_revision_us=control_revision_us,
            candidate_route=candidate_route,
            candidate_revision_us=candidate_revision_us,
            task_type=task_type,
            success_rule=success_rule,
        )

        ai_task_agent_pins.additional_properties = d
        return ai_task_agent_pins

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
