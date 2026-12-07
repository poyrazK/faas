from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.postgres_migration_writer_case import PostgresMigrationWriterCase
    from ..models.project_promotion_postgres_writer_evidence import (
        ProjectPromotionPostgresWriterEvidence,
    )
    from ..models.project_promotion_postgres_writer_release import (
        ProjectPromotionPostgresWriterRelease,
    )


T = TypeVar("T", bound="ProjectPromotionPostgresWriterGate")


@_attrs_define
class ProjectPromotionPostgresWriterGate:
    """Read-only writer compatibility verdict for the selected source and destination releases."""

    evidence: ProjectPromotionPostgresWriterEvidence
    """Selects one migration and the exact retained pull request commit pair."""
    status: str
    code: str
    next_step: str
    enforced_at_promotion: bool | Unset = UNSET
    """True when the preview token requires this writer rehearsal at admission and queued dispatch."""
    source: ProjectPromotionPostgresWriterRelease | Unset = UNSET
    """Deployment selected for the workload from an environment's live releases."""
    destination: ProjectPromotionPostgresWriterRelease | Unset = UNSET
    """Deployment selected for the workload from an environment's live releases."""
    rehearsal_base_sha: str | Unset = UNSET
    """Retained PR base commit when the rehearsal pair differs from the selected releases."""
    rehearsal_head_sha: str | Unset = UNSET
    """Retained PR head commit when the rehearsal pair differs from the selected releases."""
    writer_run_id: UUID | Unset = UNSET
    cases: list[PostgresMigrationWriterCase] | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        evidence = self.evidence.to_dict()

        status = self.status

        code = self.code

        next_step = self.next_step

        enforced_at_promotion = self.enforced_at_promotion

        source: dict[str, Any] | Unset = UNSET
        if not isinstance(self.source, Unset):
            source = self.source.to_dict()

        destination: dict[str, Any] | Unset = UNSET
        if not isinstance(self.destination, Unset):
            destination = self.destination.to_dict()

        rehearsal_base_sha = self.rehearsal_base_sha

        rehearsal_head_sha = self.rehearsal_head_sha

        writer_run_id: str | Unset = UNSET
        if not isinstance(self.writer_run_id, Unset):
            writer_run_id = str(self.writer_run_id)

        cases: list[dict[str, Any]] | Unset = UNSET
        if not isinstance(self.cases, Unset):
            cases = []
            for cases_item_data in self.cases:
                cases_item = cases_item_data.to_dict()
                cases.append(cases_item)

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "evidence": evidence,
                "status": status,
                "code": code,
                "next_step": next_step,
            }
        )
        if enforced_at_promotion is not UNSET:
            field_dict["enforced_at_promotion"] = enforced_at_promotion
        if source is not UNSET:
            field_dict["source"] = source
        if destination is not UNSET:
            field_dict["destination"] = destination
        if rehearsal_base_sha is not UNSET:
            field_dict["rehearsal_base_sha"] = rehearsal_base_sha
        if rehearsal_head_sha is not UNSET:
            field_dict["rehearsal_head_sha"] = rehearsal_head_sha
        if writer_run_id is not UNSET:
            field_dict["writer_run_id"] = writer_run_id
        if cases is not UNSET:
            field_dict["cases"] = cases

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.postgres_migration_writer_case import PostgresMigrationWriterCase
        from ..models.project_promotion_postgres_writer_evidence import (
            ProjectPromotionPostgresWriterEvidence,
        )
        from ..models.project_promotion_postgres_writer_release import (
            ProjectPromotionPostgresWriterRelease,
        )

        d = dict(src_dict)
        evidence = ProjectPromotionPostgresWriterEvidence.from_dict(d.pop("evidence"))

        status = d.pop("status")

        code = d.pop("code")

        next_step = d.pop("next_step")

        enforced_at_promotion = d.pop("enforced_at_promotion", UNSET)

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

        rehearsal_base_sha = d.pop("rehearsal_base_sha", UNSET)

        rehearsal_head_sha = d.pop("rehearsal_head_sha", UNSET)

        _writer_run_id = d.pop("writer_run_id", UNSET)
        writer_run_id: UUID | Unset
        if isinstance(_writer_run_id, Unset):
            writer_run_id = UNSET
        else:
            writer_run_id = UUID(_writer_run_id)

        _cases = d.pop("cases", UNSET)
        cases: list[PostgresMigrationWriterCase] | Unset = UNSET
        if _cases is not UNSET:
            cases = []
            for cases_item_data in _cases:
                cases_item = PostgresMigrationWriterCase.from_dict(cases_item_data)

                cases.append(cases_item)

        project_promotion_postgres_writer_gate = cls(
            evidence=evidence,
            status=status,
            code=code,
            next_step=next_step,
            enforced_at_promotion=enforced_at_promotion,
            source=source,
            destination=destination,
            rehearsal_base_sha=rehearsal_base_sha,
            rehearsal_head_sha=rehearsal_head_sha,
            writer_run_id=writer_run_id,
            cases=cases,
        )

        project_promotion_postgres_writer_gate.additional_properties = d
        return project_promotion_postgres_writer_gate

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
