from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

T = TypeVar("T", bound="AITaskCIEvidence")


@_attrs_define
class AITaskCIEvidence:
    """The CI run that passed an approved fixture suite."""

    run: str
    suite: str
    version: int
    digest: str
    passed: bool
    """Operator attestation for this reviewed manifest."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        run = self.run

        suite = self.suite

        version = self.version

        digest = self.digest

        passed = self.passed

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "run": run,
                "suite": suite,
                "version": version,
                "digest": digest,
                "passed": passed,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        run = d.pop("run")

        suite = d.pop("suite")

        version = d.pop("version")

        digest = d.pop("digest")

        passed = d.pop("passed")

        ai_task_ci_evidence = cls(
            run=run,
            suite=suite,
            version=version,
            digest=digest,
            passed=passed,
        )

        ai_task_ci_evidence.additional_properties = d
        return ai_task_ci_evidence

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
