from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

T = TypeVar("T", bound="FirstGitPreviewOperation")


@_attrs_define
class FirstGitPreviewOperation:
    """An exact Git preview operation that a developer or assistant can resume."""

    operation_id: str
    repository_scope: bool | Unset = UNSET
    """Opt in to automatic private previews for eligible pull requests on the reviewed base branch. Only accepted
    when enabling previews."""
    fresh_probe: bool | Unset = UNSET
    """Request a new GET on preview verify even if a saved proof exists."""
    stage_production: bool | Unset = UNSET
    """Stage or recover a first production build at zero traffic from this verified repository preview."""
    activate_production: bool | Unset = UNSET
    """Review or recover first public activation of the verified production stage."""
    activation_review: str | Unset = UNSET
    """Signed review token required on apply after explicit approval of the public release."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        operation_id = self.operation_id

        repository_scope = self.repository_scope

        fresh_probe = self.fresh_probe

        stage_production = self.stage_production

        activate_production = self.activate_production

        activation_review = self.activation_review

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "operation_id": operation_id,
            }
        )
        if repository_scope is not UNSET:
            field_dict["repository_scope"] = repository_scope
        if fresh_probe is not UNSET:
            field_dict["fresh_probe"] = fresh_probe
        if stage_production is not UNSET:
            field_dict["stage_production"] = stage_production
        if activate_production is not UNSET:
            field_dict["activate_production"] = activate_production
        if activation_review is not UNSET:
            field_dict["activation_review"] = activation_review

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        operation_id = d.pop("operation_id")

        repository_scope = d.pop("repository_scope", UNSET)

        fresh_probe = d.pop("fresh_probe", UNSET)

        stage_production = d.pop("stage_production", UNSET)

        activate_production = d.pop("activate_production", UNSET)

        activation_review = d.pop("activation_review", UNSET)

        first_git_preview_operation = cls(
            operation_id=operation_id,
            repository_scope=repository_scope,
            fresh_probe=fresh_probe,
            stage_production=stage_production,
            activate_production=activate_production,
            activation_review=activation_review,
        )

        first_git_preview_operation.additional_properties = d
        return first_git_preview_operation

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
