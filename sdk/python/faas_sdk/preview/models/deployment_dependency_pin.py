from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.deployment_dependency_pin_kind import DeploymentDependencyPinKind, check_deployment_dependency_pin_kind
from ..types import UNSET, Unset

T = TypeVar("T", bound="DeploymentDependencyPin")


@_attrs_define
class DeploymentDependencyPin:
    """A dependency deployment captured at admission; it never follows a later deployment."""

    service: str
    app_id: str
    deployment_id: str
    kind: DeploymentDependencyPinKind | Unset = UNSET
    """Absent for a dependency that must serve. image (build gates only, ADR-20261209221722): the build reads that
    deployment's built image and waits only for its build to succeed."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        service = self.service

        app_id = self.app_id

        deployment_id = self.deployment_id

        kind: str | Unset = UNSET
        if not isinstance(self.kind, Unset):
            kind = self.kind

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "service": service,
                "app_id": app_id,
                "deployment_id": deployment_id,
            }
        )
        if kind is not UNSET:
            field_dict["kind"] = kind

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        service = d.pop("service")

        app_id = d.pop("app_id")

        deployment_id = d.pop("deployment_id")

        _kind = d.pop("kind", UNSET)
        kind: DeploymentDependencyPinKind | Unset
        if isinstance(_kind, Unset):
            kind = UNSET
        else:
            kind = check_deployment_dependency_pin_kind(_kind)

        deployment_dependency_pin = cls(
            service=service,
            app_id=app_id,
            deployment_id=deployment_id,
            kind=kind,
        )

        deployment_dependency_pin.additional_properties = d
        return deployment_dependency_pin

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
