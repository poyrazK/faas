from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.release_evidence import ReleaseEvidence


T = TypeVar("T", bound="PreviewProductionCandidate")


@_attrs_define
class PreviewProductionCandidate:
    """
    Attributes:
        deployment_id (str):
        revision (int):
        phase (str):
        summary (str):
        url (str):
        release_evidence (ReleaseEvidence | Unset): Release checks and a separate snapshot of current traffic for a
            public HTTP app's default production scope.
    """

    deployment_id: str
    revision: int
    phase: str
    summary: str
    url: str
    release_evidence: ReleaseEvidence | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        deployment_id = self.deployment_id

        revision = self.revision

        phase = self.phase

        summary = self.summary

        url = self.url

        release_evidence: dict[str, Any] | Unset = UNSET
        if not isinstance(self.release_evidence, Unset):
            release_evidence = self.release_evidence.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "deployment_id": deployment_id,
                "revision": revision,
                "phase": phase,
                "summary": summary,
                "url": url,
            }
        )
        if release_evidence is not UNSET:
            field_dict["release_evidence"] = release_evidence

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.release_evidence import ReleaseEvidence

        d = dict(src_dict)
        deployment_id = d.pop("deployment_id")

        revision = d.pop("revision")

        phase = d.pop("phase")

        summary = d.pop("summary")

        url = d.pop("url")

        _release_evidence = d.pop("release_evidence", UNSET)
        release_evidence: ReleaseEvidence | Unset
        if isinstance(_release_evidence, Unset):
            release_evidence = UNSET
        else:
            release_evidence = ReleaseEvidence.from_dict(_release_evidence)

        preview_production_candidate = cls(
            deployment_id=deployment_id,
            revision=revision,
            phase=phase,
            summary=summary,
            url=url,
            release_evidence=release_evidence,
        )

        preview_production_candidate.additional_properties = d
        return preview_production_candidate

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
