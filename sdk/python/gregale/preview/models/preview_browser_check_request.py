from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar, cast
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.preview_browser_check_request_outcome import (
    PreviewBrowserCheckRequestOutcome,
    check_preview_browser_check_request_outcome,
)
from ..types import UNSET, Unset

T = TypeVar("T", bound="PreviewBrowserCheckRequest")


@_attrs_define
class PreviewBrowserCheckRequest:
    """Select a PR preview or staged production release from its GitHub deployment status. Omit outcome to start the check."""

    deployment_id: str
    github_deployment_id: int
    check_id: UUID | Unset = UNSET
    environment: bool | Unset = UNSET
    """Select the required browser check for the whole PR preview."""
    pr_number: int | Unset = UNSET
    """Pull request number for a PR preview."""
    spec: str | Unset = UNSET
    """Required Playwright spec of a PR preview environment or staged production release."""
    spec_sha256: str | Unset = UNSET
    """SHA-256 digest of the Playwright spec used for this browser run."""
    outcome: PreviewBrowserCheckRequestOutcome | Unset = UNSET
    observed_deployment_id: str | Unset = UNSET
    observed_workloads: list[str] | Unset = UNSET
    first_failure: str | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        deployment_id = self.deployment_id

        github_deployment_id = self.github_deployment_id

        check_id: str | Unset = UNSET
        if not isinstance(self.check_id, Unset):
            check_id = str(self.check_id)

        environment = self.environment

        pr_number = self.pr_number

        spec = self.spec

        spec_sha256 = self.spec_sha256

        outcome: str | Unset = UNSET
        if not isinstance(self.outcome, Unset):
            outcome = self.outcome

        observed_deployment_id = self.observed_deployment_id

        observed_workloads: list[str] | Unset = UNSET
        if not isinstance(self.observed_workloads, Unset):
            observed_workloads = self.observed_workloads

        first_failure = self.first_failure

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "deployment_id": deployment_id,
                "github_deployment_id": github_deployment_id,
            }
        )
        if check_id is not UNSET:
            field_dict["check_id"] = check_id
        if environment is not UNSET:
            field_dict["environment"] = environment
        if pr_number is not UNSET:
            field_dict["pr_number"] = pr_number
        if spec is not UNSET:
            field_dict["spec"] = spec
        if spec_sha256 is not UNSET:
            field_dict["spec_sha256"] = spec_sha256
        if outcome is not UNSET:
            field_dict["outcome"] = outcome
        if observed_deployment_id is not UNSET:
            field_dict["observed_deployment_id"] = observed_deployment_id
        if observed_workloads is not UNSET:
            field_dict["observed_workloads"] = observed_workloads
        if first_failure is not UNSET:
            field_dict["first_failure"] = first_failure

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        deployment_id = d.pop("deployment_id")

        github_deployment_id = d.pop("github_deployment_id")

        _check_id = d.pop("check_id", UNSET)
        check_id: UUID | Unset
        if isinstance(_check_id, Unset):
            check_id = UNSET
        else:
            check_id = UUID(_check_id)

        environment = d.pop("environment", UNSET)

        pr_number = d.pop("pr_number", UNSET)

        spec = d.pop("spec", UNSET)

        spec_sha256 = d.pop("spec_sha256", UNSET)

        _outcome = d.pop("outcome", UNSET)
        outcome: PreviewBrowserCheckRequestOutcome | Unset
        if isinstance(_outcome, Unset):
            outcome = UNSET
        else:
            outcome = check_preview_browser_check_request_outcome(_outcome)

        observed_deployment_id = d.pop("observed_deployment_id", UNSET)

        observed_workloads = cast(list[str], d.pop("observed_workloads", UNSET))

        first_failure = d.pop("first_failure", UNSET)

        preview_browser_check_request = cls(
            deployment_id=deployment_id,
            github_deployment_id=github_deployment_id,
            check_id=check_id,
            environment=environment,
            pr_number=pr_number,
            spec=spec,
            spec_sha256=spec_sha256,
            outcome=outcome,
            observed_deployment_id=observed_deployment_id,
            observed_workloads=observed_workloads,
            first_failure=first_failure,
        )

        preview_browser_check_request.additional_properties = d
        return preview_browser_check_request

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
