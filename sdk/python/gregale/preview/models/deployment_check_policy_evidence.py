from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.deployment_check_policy_evidence_status import (
    DeploymentCheckPolicyEvidenceStatus,
    check_deployment_check_policy_evidence_status,
)

if TYPE_CHECKING:
    from ..models.git_hub_release_check_evidence import GitHubReleaseCheckEvidence


T = TypeVar("T", bound="DeploymentCheckPolicyEvidence")


@_attrs_define
class DeploymentCheckPolicyEvidence:
    """The policy revision and check results recorded for a particular deployment."""

    revision: int
    current_revision: int
    status: DeploymentCheckPolicyEvidenceStatus
    checks: list[GitHubReleaseCheckEvidence]
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        revision = self.revision

        current_revision = self.current_revision

        status: str = self.status

        checks = []
        for checks_item_data in self.checks:
            checks_item = checks_item_data.to_dict()
            checks.append(checks_item)

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "revision": revision,
                "current_revision": current_revision,
                "status": status,
                "checks": checks,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.git_hub_release_check_evidence import GitHubReleaseCheckEvidence

        d = dict(src_dict)
        revision = d.pop("revision")

        current_revision = d.pop("current_revision")

        status = check_deployment_check_policy_evidence_status(d.pop("status"))

        checks = []
        _checks = d.pop("checks")
        for checks_item_data in _checks:
            checks_item = GitHubReleaseCheckEvidence.from_dict(checks_item_data)

            checks.append(checks_item)

        deployment_check_policy_evidence = cls(
            revision=revision,
            current_revision=current_revision,
            status=status,
            checks=checks,
        )

        deployment_check_policy_evidence.additional_properties = d
        return deployment_check_policy_evidence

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
