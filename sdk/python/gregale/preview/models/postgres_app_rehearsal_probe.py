from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

T = TypeVar("T", bound="PostgresAppRehearsalProbe")


@_attrs_define
class PostgresAppRehearsalProbe:
    """Live response check made from the HTTP probe saved by an app recovery rehearsal."""

    run_id: UUID
    app: str
    app_id: UUID
    scope: str
    source_database_id: UUID
    probe_path: str
    expected_body_sha256: str
    project_id: UUID | Unset = UNSET
    environment_id: UUID | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        run_id = str(self.run_id)

        app = self.app

        app_id = str(self.app_id)

        scope = self.scope

        source_database_id = str(self.source_database_id)

        probe_path = self.probe_path

        expected_body_sha256 = self.expected_body_sha256

        project_id: str | Unset = UNSET
        if not isinstance(self.project_id, Unset):
            project_id = str(self.project_id)

        environment_id: str | Unset = UNSET
        if not isinstance(self.environment_id, Unset):
            environment_id = str(self.environment_id)

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "run_id": run_id,
                "app": app,
                "app_id": app_id,
                "scope": scope,
                "source_database_id": source_database_id,
                "probe_path": probe_path,
                "expected_body_sha256": expected_body_sha256,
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
        run_id = UUID(d.pop("run_id"))

        app = d.pop("app")

        app_id = UUID(d.pop("app_id"))

        scope = d.pop("scope")

        source_database_id = UUID(d.pop("source_database_id"))

        probe_path = d.pop("probe_path")

        expected_body_sha256 = d.pop("expected_body_sha256")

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

        postgres_app_rehearsal_probe = cls(
            run_id=run_id,
            app=app,
            app_id=app_id,
            scope=scope,
            source_database_id=source_database_id,
            probe_path=probe_path,
            expected_body_sha256=expected_body_sha256,
            project_id=project_id,
            environment_id=environment_id,
        )

        postgres_app_rehearsal_probe.additional_properties = d
        return postgres_app_rehearsal_probe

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
