from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.project_release_gateway_edit_operation import (
    ProjectReleaseGatewayEditOperation,
    check_project_release_gateway_edit_operation,
)
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.project_release_gateway_rollout import ProjectReleaseGatewayRollout


T = TypeVar("T", bound="ProjectReleaseGatewayEdit")


@_attrs_define
class ProjectReleaseGatewayEdit:
    """Metadata from a recorded app-owned rule mutation."""

    id: str
    app_id: UUID
    app_slug: str
    rule_id: UUID
    operation: ProjectReleaseGatewayEditOperation
    recorded_at: datetime.datetime
    policy_batch_id: str | Unset = UNSET
    """Links this edit to a committed app rule-set change in policy_batches."""
    rollout: ProjectReleaseGatewayRollout | Unset = UNSET
    """Current replay progress for the recorded edit across registered serving gateways. Counts apply when status
    is observed."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        id = self.id

        app_id = str(self.app_id)

        app_slug = self.app_slug

        rule_id = str(self.rule_id)

        operation: str = self.operation

        recorded_at = self.recorded_at.isoformat()

        policy_batch_id = self.policy_batch_id

        rollout: dict[str, Any] | Unset = UNSET
        if not isinstance(self.rollout, Unset):
            rollout = self.rollout.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "id": id,
                "app_id": app_id,
                "app_slug": app_slug,
                "rule_id": rule_id,
                "operation": operation,
                "recorded_at": recorded_at,
            }
        )
        if policy_batch_id is not UNSET:
            field_dict["policy_batch_id"] = policy_batch_id
        if rollout is not UNSET:
            field_dict["rollout"] = rollout

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.project_release_gateway_rollout import ProjectReleaseGatewayRollout

        d = dict(src_dict)
        id = d.pop("id")

        app_id = UUID(d.pop("app_id"))

        app_slug = d.pop("app_slug")

        rule_id = UUID(d.pop("rule_id"))

        operation = check_project_release_gateway_edit_operation(d.pop("operation"))

        recorded_at = datetime.datetime.fromisoformat(d.pop("recorded_at"))

        policy_batch_id = d.pop("policy_batch_id", UNSET)

        _rollout = d.pop("rollout", UNSET)
        rollout: ProjectReleaseGatewayRollout | Unset
        if isinstance(_rollout, Unset):
            rollout = UNSET
        else:
            rollout = ProjectReleaseGatewayRollout.from_dict(_rollout)

        project_release_gateway_edit = cls(
            id=id,
            app_id=app_id,
            app_slug=app_slug,
            rule_id=rule_id,
            operation=operation,
            recorded_at=recorded_at,
            policy_batch_id=policy_batch_id,
            rollout=rollout,
        )

        project_release_gateway_edit.additional_properties = d
        return project_release_gateway_edit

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
