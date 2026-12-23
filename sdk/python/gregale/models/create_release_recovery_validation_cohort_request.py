from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

T = TypeVar("T", bound="CreateReleaseRecoveryValidationCohortRequest")


@_attrs_define
class CreateReleaseRecoveryValidationCohortRequest:
    """Create release recovery validation cohort request."""

    name: str
    activation_id: UUID
    """Fix activation on the saved comparison (in CreateReleaseRecoveryValidationCohortRequest)."""
    segment_index: int
    """Zero-based index in the saved segment rows (in CreateReleaseRecoveryValidationCohortRequest)."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        name = self.name

        activation_id = str(self.activation_id)

        segment_index = self.segment_index

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "name": name,
                "activation_id": activation_id,
                "segment_index": segment_index,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        name = d.pop("name")

        activation_id = UUID(d.pop("activation_id"))

        segment_index = d.pop("segment_index")

        create_release_recovery_validation_cohort_request = cls(
            name=name,
            activation_id=activation_id,
            segment_index=segment_index,
        )

        create_release_recovery_validation_cohort_request.additional_properties = d
        return create_release_recovery_validation_cohort_request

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
