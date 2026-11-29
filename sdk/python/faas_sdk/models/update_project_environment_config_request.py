from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.update_project_environment_config_request_values import UpdateProjectEnvironmentConfigRequestValues


T = TypeVar("T", bound="UpdateProjectEnvironmentConfigRequest")


@_attrs_define
class UpdateProjectEnvironmentConfigRequest:
    """Non-secret JSON configuration to append as a new environment version."""

    values: UpdateProjectEnvironmentConfigRequestValues
    expected_version: int | Unset = UNSET
    """The version the caller read. When set, the write answers 409
    `project_environment_config_changed` if another version was stored
    since; 0 means the environment had no configuration
    (ADR-20261128195037 §1.6).
    """

    def to_dict(self) -> dict[str, Any]:
        values = self.values.to_dict()

        expected_version = self.expected_version

        field_dict: dict[str, Any] = {}

        field_dict.update(
            {
                "values": values,
            }
        )
        if expected_version is not UNSET:
            field_dict["expected_version"] = expected_version

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.update_project_environment_config_request_values import (
            UpdateProjectEnvironmentConfigRequestValues,
        )

        d = dict(src_dict)
        values = UpdateProjectEnvironmentConfigRequestValues.from_dict(d.pop("values"))

        expected_version = d.pop("expected_version", UNSET)

        update_project_environment_config_request = cls(
            values=values,
            expected_version=expected_version,
        )

        return update_project_environment_config_request
