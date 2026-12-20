from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar, cast

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.problem_sandbox_job_definition_gate_matching_pairs_item import (
        ProblemSandboxJobDefinitionGateMatchingPairsItem,
    )


T = TypeVar("T", bound="ProblemSandboxJobDefinitionGateMatching")


@_attrs_define
class ProblemSandboxJobDefinitionGateMatching:
    """In matched mode the baseline summary includes only paired jobs. Any unmatched current job prevents evaluation."""

    pairs: list[ProblemSandboxJobDefinitionGateMatchingPairsItem]
    unmatched_current: list[str] | Unset = UNSET
    excluded_baseline: list[str] | Unset = UNSET
    cancelled_current: list[str] | Unset = UNSET
    cancelled_baseline: list[str] | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        pairs = []
        for pairs_item_data in self.pairs:
            pairs_item = pairs_item_data.to_dict()
            pairs.append(pairs_item)

        unmatched_current: list[str] | Unset = UNSET
        if not isinstance(self.unmatched_current, Unset):
            unmatched_current = self.unmatched_current

        excluded_baseline: list[str] | Unset = UNSET
        if not isinstance(self.excluded_baseline, Unset):
            excluded_baseline = self.excluded_baseline

        cancelled_current: list[str] | Unset = UNSET
        if not isinstance(self.cancelled_current, Unset):
            cancelled_current = self.cancelled_current

        cancelled_baseline: list[str] | Unset = UNSET
        if not isinstance(self.cancelled_baseline, Unset):
            cancelled_baseline = self.cancelled_baseline

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "pairs": pairs,
            }
        )
        if unmatched_current is not UNSET:
            field_dict["unmatched_current"] = unmatched_current
        if excluded_baseline is not UNSET:
            field_dict["excluded_baseline"] = excluded_baseline
        if cancelled_current is not UNSET:
            field_dict["cancelled_current"] = cancelled_current
        if cancelled_baseline is not UNSET:
            field_dict["cancelled_baseline"] = cancelled_baseline

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.problem_sandbox_job_definition_gate_matching_pairs_item import (
            ProblemSandboxJobDefinitionGateMatchingPairsItem,
        )

        d = dict(src_dict)
        pairs = []
        _pairs = d.pop("pairs")
        for pairs_item_data in _pairs:
            pairs_item = ProblemSandboxJobDefinitionGateMatchingPairsItem.from_dict(pairs_item_data)

            pairs.append(pairs_item)

        unmatched_current = cast(list[str], d.pop("unmatched_current", UNSET))

        excluded_baseline = cast(list[str], d.pop("excluded_baseline", UNSET))

        cancelled_current = cast(list[str], d.pop("cancelled_current", UNSET))

        cancelled_baseline = cast(list[str], d.pop("cancelled_baseline", UNSET))

        problem_sandbox_job_definition_gate_matching = cls(
            pairs=pairs,
            unmatched_current=unmatched_current,
            excluded_baseline=excluded_baseline,
            cancelled_current=cancelled_current,
            cancelled_baseline=cancelled_baseline,
        )

        problem_sandbox_job_definition_gate_matching.additional_properties = d
        return problem_sandbox_job_definition_gate_matching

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
