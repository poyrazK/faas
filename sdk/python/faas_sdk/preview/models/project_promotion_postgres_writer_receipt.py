from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.project_promotion_postgres_writer_observation import (
        ProjectPromotionPostgresWriterObservation,
    )


T = TypeVar("T", bound="ProjectPromotionPostgresWriterReceipt")


@_attrs_define
class ProjectPromotionPostgresWriterReceipt:
    """Retained writer checks from admission and queued dispatch. Requires PostgreSQL read access."""

    admission: ProjectPromotionPostgresWriterObservation
    """PostgreSQL writer verdict and observation time for one promotion check."""
    dispatch: ProjectPromotionPostgresWriterObservation | Unset = UNSET
    """PostgreSQL writer verdict and observation time for one promotion check."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        admission = self.admission.to_dict()

        dispatch: dict[str, Any] | Unset = UNSET
        if not isinstance(self.dispatch, Unset):
            dispatch = self.dispatch.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "admission": admission,
            }
        )
        if dispatch is not UNSET:
            field_dict["dispatch"] = dispatch

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.project_promotion_postgres_writer_observation import (
            ProjectPromotionPostgresWriterObservation,
        )

        d = dict(src_dict)
        admission = ProjectPromotionPostgresWriterObservation.from_dict(d.pop("admission"))

        _dispatch = d.pop("dispatch", UNSET)
        dispatch: ProjectPromotionPostgresWriterObservation | Unset
        if isinstance(_dispatch, Unset):
            dispatch = UNSET
        else:
            dispatch = ProjectPromotionPostgresWriterObservation.from_dict(_dispatch)

        project_promotion_postgres_writer_receipt = cls(
            admission=admission,
            dispatch=dispatch,
        )

        project_promotion_postgres_writer_receipt.additional_properties = d
        return project_promotion_postgres_writer_receipt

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
