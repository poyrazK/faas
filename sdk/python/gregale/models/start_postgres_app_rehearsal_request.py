from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

T = TypeVar("T", bound="StartPostgresAppRehearsalRequest")


@_attrs_define
class StartPostgresAppRehearsalRequest:
    """Reviewed source scope and HTTP probe for admitting a PostgreSQL app recovery rehearsal."""

    approved: bool
    app_id: UUID
    deployment_id: str
    configuration_hash: str
    source_database_id: UUID
    source_binding_id: UUID
    environment_key: str
    point_in_time: datetime.datetime
    probe_path: str
    expected_body_sha256: str
    scope: str | Unset = UNSET
    """Named environment selected for the new rehearsal. Omit to use the default binding."""
    project_id: UUID | Unset = UNSET
    """Project UUID reviewed before admitting a rehearsal for a named environment."""
    environment_id: UUID | Unset = UNSET
    """Environment UUID reviewed before admitting this rehearsal."""
    runtime_config_fingerprint: str | Unset = UNSET
    """Runtime configuration fingerprint from the reviewed admission verdict. Required to submit a new rehearsal."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        approved = self.approved

        app_id = str(self.app_id)

        deployment_id = self.deployment_id

        configuration_hash = self.configuration_hash

        source_database_id = str(self.source_database_id)

        source_binding_id = str(self.source_binding_id)

        environment_key = self.environment_key

        point_in_time = self.point_in_time.isoformat()

        probe_path = self.probe_path

        expected_body_sha256 = self.expected_body_sha256

        scope = self.scope

        project_id: str | Unset = UNSET
        if not isinstance(self.project_id, Unset):
            project_id = str(self.project_id)

        environment_id: str | Unset = UNSET
        if not isinstance(self.environment_id, Unset):
            environment_id = str(self.environment_id)

        runtime_config_fingerprint = self.runtime_config_fingerprint

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "approved": approved,
                "app_id": app_id,
                "deployment_id": deployment_id,
                "configuration_hash": configuration_hash,
                "source_database_id": source_database_id,
                "source_binding_id": source_binding_id,
                "environment_key": environment_key,
                "point_in_time": point_in_time,
                "probe_path": probe_path,
                "expected_body_sha256": expected_body_sha256,
            }
        )
        if scope is not UNSET:
            field_dict["scope"] = scope
        if project_id is not UNSET:
            field_dict["project_id"] = project_id
        if environment_id is not UNSET:
            field_dict["environment_id"] = environment_id
        if runtime_config_fingerprint is not UNSET:
            field_dict["runtime_config_fingerprint"] = runtime_config_fingerprint

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        approved = d.pop("approved")

        app_id = UUID(d.pop("app_id"))

        deployment_id = d.pop("deployment_id")

        configuration_hash = d.pop("configuration_hash")

        source_database_id = UUID(d.pop("source_database_id"))

        source_binding_id = UUID(d.pop("source_binding_id"))

        environment_key = d.pop("environment_key")

        point_in_time = datetime.datetime.fromisoformat(d.pop("point_in_time"))

        probe_path = d.pop("probe_path")

        expected_body_sha256 = d.pop("expected_body_sha256")

        scope = d.pop("scope", UNSET)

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

        runtime_config_fingerprint = d.pop("runtime_config_fingerprint", UNSET)

        start_postgres_app_rehearsal_request = cls(
            approved=approved,
            app_id=app_id,
            deployment_id=deployment_id,
            configuration_hash=configuration_hash,
            source_database_id=source_database_id,
            source_binding_id=source_binding_id,
            environment_key=environment_key,
            point_in_time=point_in_time,
            probe_path=probe_path,
            expected_body_sha256=expected_body_sha256,
            scope=scope,
            project_id=project_id,
            environment_id=environment_id,
            runtime_config_fingerprint=runtime_config_fingerprint,
        )

        start_postgres_app_rehearsal_request.additional_properties = d
        return start_postgres_app_rehearsal_request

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
