from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define

from ..types import UNSET, Unset

T = TypeVar("T", bound="DatabaseRestoreSwitchTarget")


@_attrs_define
class DatabaseRestoreSwitchTarget:
    """Identities from the saved rehearsal-backed review. Requires expected_plan_hash and rehearsal_run_id on the switch
    request.

    """

    app_id: UUID
    deployment_id: UUID
    """Serving deployment recorded in the rehearsal."""
    project_id: UUID | Unset = UNSET
    """Required with environment_id for a named environment."""
    environment_id: UUID | Unset = UNSET
    """Required with project_id for a named environment."""

    def to_dict(self) -> dict[str, Any]:
        app_id = str(self.app_id)

        deployment_id = str(self.deployment_id)

        project_id: str | Unset = UNSET
        if not isinstance(self.project_id, Unset):
            project_id = str(self.project_id)

        environment_id: str | Unset = UNSET
        if not isinstance(self.environment_id, Unset):
            environment_id = str(self.environment_id)

        field_dict: dict[str, Any] = {}

        field_dict.update(
            {
                "app_id": app_id,
                "deployment_id": deployment_id,
            }
        )
        if project_id is not UNSET:
            field_dict["project_id"] = project_id
        if environment_id is not UNSET:
            field_dict["environment_id"] = environment_id

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        app_id = UUID(d.pop("app_id"))

        deployment_id = UUID(d.pop("deployment_id"))

        _project_id = d.pop("project_id", UNSET)
        project_id: UUID | Unset
        if isinstance(_project_id, Unset):
            project_id = UNSET
        else:
            project_id = UUID(_project_id)

        _environment_id = d.pop("environment_id", UNSET)
        environment_id: UUID | Unset
        if isinstance(_environment_id, Unset):
            environment_id = UNSET
        else:
            environment_id = UUID(_environment_id)

        database_restore_switch_target = cls(
            app_id=app_id,
            deployment_id=deployment_id,
            project_id=project_id,
            environment_id=environment_id,
        )

        return database_restore_switch_target
