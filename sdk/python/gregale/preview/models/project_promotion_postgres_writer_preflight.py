from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.project_promotion_postgres_writer_release import ProjectPromotionPostgresWriterRelease


T = TypeVar("T", bound="ProjectPromotionPostgresWriterPreflight")


@_attrs_define
class ProjectPromotionPostgresWriterPreflight:
    """Staged writer compatibility verdict scoped to a current source qualification and the selected releases."""

    qualification_id: UUID
    manifest_sha256: str
    reviewed_base_sha: str
    status: str
    code: str
    next_step: str
    retryable: bool
    source: ProjectPromotionPostgresWriterRelease | Unset = UNSET
    """Deployment selected for the workload from an environment's live releases."""
    destination: ProjectPromotionPostgresWriterRelease | Unset = UNSET
    """Deployment selected for the workload from an environment's live releases."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        qualification_id = str(self.qualification_id)

        manifest_sha256 = self.manifest_sha256

        reviewed_base_sha = self.reviewed_base_sha

        status = self.status

        code = self.code

        next_step = self.next_step

        retryable = self.retryable

        source: dict[str, Any] | Unset = UNSET
        if not isinstance(self.source, Unset):
            source = self.source.to_dict()

        destination: dict[str, Any] | Unset = UNSET
        if not isinstance(self.destination, Unset):
            destination = self.destination.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "qualification_id": qualification_id,
                "manifest_sha256": manifest_sha256,
                "reviewed_base_sha": reviewed_base_sha,
                "status": status,
                "code": code,
                "next_step": next_step,
                "retryable": retryable,
            }
        )
        if source is not UNSET:
            field_dict["source"] = source
        if destination is not UNSET:
            field_dict["destination"] = destination

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.project_promotion_postgres_writer_release import ProjectPromotionPostgresWriterRelease

        d = dict(src_dict)
        qualification_id = UUID(d.pop("qualification_id"))

        manifest_sha256 = d.pop("manifest_sha256")

        reviewed_base_sha = d.pop("reviewed_base_sha")

        status = d.pop("status")

        code = d.pop("code")

        next_step = d.pop("next_step")

        retryable = d.pop("retryable")

        _source = d.pop("source", UNSET)
        source: ProjectPromotionPostgresWriterRelease | Unset
        if isinstance(_source, Unset):
            source = UNSET
        else:
            source = ProjectPromotionPostgresWriterRelease.from_dict(_source)

        _destination = d.pop("destination", UNSET)
        destination: ProjectPromotionPostgresWriterRelease | Unset
        if isinstance(_destination, Unset):
            destination = UNSET
        else:
            destination = ProjectPromotionPostgresWriterRelease.from_dict(_destination)

        project_promotion_postgres_writer_preflight = cls(
            qualification_id=qualification_id,
            manifest_sha256=manifest_sha256,
            reviewed_base_sha=reviewed_base_sha,
            status=status,
            code=code,
            next_step=next_step,
            retryable=retryable,
            source=source,
            destination=destination,
        )

        project_promotion_postgres_writer_preflight.additional_properties = d
        return project_promotion_postgres_writer_preflight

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
