from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.project_promotion_postgres_schema_gate_status import (
    ProjectPromotionPostgresSchemaGateStatus,
    check_project_promotion_postgres_schema_gate_status,
)
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.project_promotion_postgres_schema_row import ProjectPromotionPostgresSchemaRow


T = TypeVar("T", bound="ProjectPromotionPostgresSchemaGate")


@_attrs_define
class ProjectPromotionPostgresSchemaGate:
    """Verdict for the requested schema check, without catalog definitions."""

    status: ProjectPromotionPostgresSchemaGateStatus
    code: str
    next_step: str
    databases: list[ProjectPromotionPostgresSchemaRow]
    manifest_sha256: str | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        status: str = self.status

        code = self.code

        next_step = self.next_step

        databases = []
        for databases_item_data in self.databases:
            databases_item = databases_item_data.to_dict()
            databases.append(databases_item)

        manifest_sha256 = self.manifest_sha256

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "status": status,
                "code": code,
                "next_step": next_step,
                "databases": databases,
            }
        )
        if manifest_sha256 is not UNSET:
            field_dict["manifest_sha256"] = manifest_sha256

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.project_promotion_postgres_schema_row import ProjectPromotionPostgresSchemaRow

        d = dict(src_dict)
        status = check_project_promotion_postgres_schema_gate_status(d.pop("status"))

        code = d.pop("code")

        next_step = d.pop("next_step")

        databases = []
        _databases = d.pop("databases")
        for databases_item_data in _databases:
            databases_item = ProjectPromotionPostgresSchemaRow.from_dict(databases_item_data)

            databases.append(databases_item)

        manifest_sha256 = d.pop("manifest_sha256", UNSET)

        project_promotion_postgres_schema_gate = cls(
            status=status,
            code=code,
            next_step=next_step,
            databases=databases,
            manifest_sha256=manifest_sha256,
        )

        project_promotion_postgres_schema_gate.additional_properties = d
        return project_promotion_postgres_schema_gate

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
