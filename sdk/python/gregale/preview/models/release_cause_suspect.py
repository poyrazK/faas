from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.release_cause_suspect_confidence import (
    ReleaseCauseSuspectConfidence,
    check_release_cause_suspect_confidence,
)
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.release_cause_evidence import ReleaseCauseEvidence


T = TypeVar("T", bound="ReleaseCauseSuspect")


@_attrs_define
class ReleaseCauseSuspect:
    """A pull request, or a commit that names none."""

    commit_sha: str
    title: str
    url: str
    confidence: ReleaseCauseSuspectConfidence
    evidence: list[ReleaseCauseEvidence]
    pull_request: int | Unset = UNSET
    author: str | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        commit_sha = self.commit_sha

        title = self.title

        url = self.url

        confidence: str = self.confidence

        evidence = []
        for evidence_item_data in self.evidence:
            evidence_item = evidence_item_data.to_dict()
            evidence.append(evidence_item)

        pull_request = self.pull_request

        author = self.author

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "commit_sha": commit_sha,
                "title": title,
                "url": url,
                "confidence": confidence,
                "evidence": evidence,
            }
        )
        if pull_request is not UNSET:
            field_dict["pull_request"] = pull_request
        if author is not UNSET:
            field_dict["author"] = author

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.release_cause_evidence import ReleaseCauseEvidence

        d = dict(src_dict)
        commit_sha = d.pop("commit_sha")

        title = d.pop("title")

        url = d.pop("url")

        confidence = check_release_cause_suspect_confidence(d.pop("confidence"))

        evidence = []
        _evidence = d.pop("evidence")
        for evidence_item_data in _evidence:
            evidence_item = ReleaseCauseEvidence.from_dict(evidence_item_data)

            evidence.append(evidence_item)

        pull_request = d.pop("pull_request", UNSET)

        author = d.pop("author", UNSET)

        release_cause_suspect = cls(
            commit_sha=commit_sha,
            title=title,
            url=url,
            confidence=confidence,
            evidence=evidence,
            pull_request=pull_request,
            author=author,
        )

        release_cause_suspect.additional_properties = d
        return release_cause_suspect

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
