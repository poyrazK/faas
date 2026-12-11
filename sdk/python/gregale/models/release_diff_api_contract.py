from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.release_diff_api_contract_request_status import (
    ReleaseDiffAPIContractRequestStatus,
    check_release_diff_api_contract_request_status,
)
from ..models.release_diff_api_contract_status import (
    ReleaseDiffAPIContractStatus,
    check_release_diff_api_contract_status,
)
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.release_diff_contract_evidence import ReleaseDiffContractEvidence
    from ..models.release_diff_contract_finding import ReleaseDiffContractFinding


T = TypeVar("T", bound="ReleaseDiffAPIContract")


@_attrs_define
class ReleaseDiffAPIContract:
    """Declared HTTP contract changes for the exact selected deployment pair."""

    status: ReleaseDiffAPIContractStatus
    request_status: ReleaseDiffAPIContractRequestStatus
    baseline: ReleaseDiffContractEvidence
    """The origin and capture time of an API contract used in a release comparison."""
    target: ReleaseDiffContractEvidence
    """The origin and capture time of an API contract used in a release comparison."""
    breaking: list[ReleaseDiffContractFinding]
    additions: list[ReleaseDiffContractFinding]
    unknowns: list[ReleaseDiffContractFinding]
    breaking_count: int
    addition_count: int
    unknown_count: int
    truncated: bool | Unset = UNSET
    """At least one list shows only its first 100 findings. Counts include the findings omitted from these lists."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        status: str = self.status

        request_status: str = self.request_status

        baseline = self.baseline.to_dict()

        target = self.target.to_dict()

        breaking = []
        for breaking_item_data in self.breaking:
            breaking_item = breaking_item_data.to_dict()
            breaking.append(breaking_item)

        additions = []
        for additions_item_data in self.additions:
            additions_item = additions_item_data.to_dict()
            additions.append(additions_item)

        unknowns = []
        for unknowns_item_data in self.unknowns:
            unknowns_item = unknowns_item_data.to_dict()
            unknowns.append(unknowns_item)

        breaking_count = self.breaking_count

        addition_count = self.addition_count

        unknown_count = self.unknown_count

        truncated = self.truncated

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "status": status,
                "request_status": request_status,
                "baseline": baseline,
                "target": target,
                "breaking": breaking,
                "additions": additions,
                "unknowns": unknowns,
                "breaking_count": breaking_count,
                "addition_count": addition_count,
                "unknown_count": unknown_count,
            }
        )
        if truncated is not UNSET:
            field_dict["truncated"] = truncated

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.release_diff_contract_evidence import ReleaseDiffContractEvidence
        from ..models.release_diff_contract_finding import ReleaseDiffContractFinding

        d = dict(src_dict)
        status = check_release_diff_api_contract_status(d.pop("status"))

        request_status = check_release_diff_api_contract_request_status(d.pop("request_status"))

        baseline = ReleaseDiffContractEvidence.from_dict(d.pop("baseline"))

        target = ReleaseDiffContractEvidence.from_dict(d.pop("target"))

        breaking = []
        _breaking = d.pop("breaking")
        for breaking_item_data in _breaking:
            breaking_item = ReleaseDiffContractFinding.from_dict(breaking_item_data)

            breaking.append(breaking_item)

        additions = []
        _additions = d.pop("additions")
        for additions_item_data in _additions:
            additions_item = ReleaseDiffContractFinding.from_dict(additions_item_data)

            additions.append(additions_item)

        unknowns = []
        _unknowns = d.pop("unknowns")
        for unknowns_item_data in _unknowns:
            unknowns_item = ReleaseDiffContractFinding.from_dict(unknowns_item_data)

            unknowns.append(unknowns_item)

        breaking_count = d.pop("breaking_count")

        addition_count = d.pop("addition_count")

        unknown_count = d.pop("unknown_count")

        truncated = d.pop("truncated", UNSET)

        release_diff_api_contract = cls(
            status=status,
            request_status=request_status,
            baseline=baseline,
            target=target,
            breaking=breaking,
            additions=additions,
            unknowns=unknowns,
            breaking_count=breaking_count,
            addition_count=addition_count,
            unknown_count=unknown_count,
            truncated=truncated,
        )

        release_diff_api_contract.additional_properties = d
        return release_diff_api_contract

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
