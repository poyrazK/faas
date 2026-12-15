from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.release_diff_contract_evidence_document_source import (
    ReleaseDiffContractEvidenceDocumentSource,
    check_release_diff_contract_evidence_document_source,
)
from ..models.release_diff_contract_evidence_source import (
    ReleaseDiffContractEvidenceSource,
    check_release_diff_contract_evidence_source,
)
from ..types import UNSET, Unset

T = TypeVar("T", bound="ReleaseDiffContractEvidence")


@_attrs_define
class ReleaseDiffContractEvidence:
    """The origin and capture time of an API contract used in a release comparison."""

    source: ReleaseDiffContractEvidenceSource
    document_source: ReleaseDiffContractEvidenceDocumentSource | Unset = UNSET
    captured_at: datetime.datetime | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        source: str = self.source

        document_source: str | Unset = UNSET
        if not isinstance(self.document_source, Unset):
            document_source = self.document_source

        captured_at: str | Unset = UNSET
        if not isinstance(self.captured_at, Unset):
            captured_at = self.captured_at.isoformat()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "source": source,
            }
        )
        if document_source is not UNSET:
            field_dict["document_source"] = document_source
        if captured_at is not UNSET:
            field_dict["captured_at"] = captured_at

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        source = check_release_diff_contract_evidence_source(d.pop("source"))

        _document_source = d.pop("document_source", UNSET)
        document_source: ReleaseDiffContractEvidenceDocumentSource | Unset
        if isinstance(_document_source, Unset):
            document_source = UNSET
        else:
            document_source = check_release_diff_contract_evidence_document_source(_document_source)

        _captured_at = d.pop("captured_at", UNSET)
        captured_at: datetime.datetime | Unset
        if isinstance(_captured_at, Unset):
            captured_at = UNSET
        else:
            captured_at = datetime.datetime.fromisoformat(_captured_at)

        release_diff_contract_evidence = cls(
            source=source,
            document_source=document_source,
            captured_at=captured_at,
        )

        release_diff_contract_evidence.additional_properties = d
        return release_diff_contract_evidence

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
