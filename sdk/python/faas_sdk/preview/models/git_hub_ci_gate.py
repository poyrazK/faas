from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

T = TypeVar("T", bound="GitHubCIGate")


@_attrs_define
class GitHubCIGate:
    """The upstream CI workflow file and the deploy workflow file for GitHub CI-gated releases."""

    workflow: str | Unset = UNSET
    """ Repository-relative path to the required CI workflow. """
    deploy_workflow: str | Unset = UNSET
    """ Repository-relative path to the generated deploy workflow. """
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        workflow = self.workflow

        deploy_workflow = self.deploy_workflow

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update({})
        if workflow is not UNSET:
            field_dict["workflow"] = workflow
        if deploy_workflow is not UNSET:
            field_dict["deploy_workflow"] = deploy_workflow

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        workflow = d.pop("workflow", UNSET)

        deploy_workflow = d.pop("deploy_workflow", UNSET)

        git_hub_ci_gate = cls(
            workflow=workflow,
            deploy_workflow=deploy_workflow,
        )

        git_hub_ci_gate.additional_properties = d
        return git_hub_ci_gate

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
