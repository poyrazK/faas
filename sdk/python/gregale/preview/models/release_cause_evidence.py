from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.release_cause_evidence_kind import ReleaseCauseEvidenceKind, check_release_cause_evidence_kind
from ..types import UNSET, Unset

T = TypeVar("T", bound="ReleaseCauseEvidence")


@_attrs_define
class ReleaseCauseEvidence:
    """One reason to suspect a change."""

    kind: ReleaseCauseEvidenceKind
    detail: str
    file: str | Unset = UNSET
    line: int | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        kind: str = self.kind

        detail = self.detail

        file = self.file

        line = self.line

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "kind": kind,
                "detail": detail,
            }
        )
        if file is not UNSET:
            field_dict["file"] = file
        if line is not UNSET:
            field_dict["line"] = line

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        kind = check_release_cause_evidence_kind(d.pop("kind"))

        detail = d.pop("detail")

        file = d.pop("file", UNSET)

        line = d.pop("line", UNSET)

        release_cause_evidence = cls(
            kind=kind,
            detail=detail,
            file=file,
            line=line,
        )

        release_cause_evidence.additional_properties = d
        return release_cause_evidence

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
