from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

if TYPE_CHECKING:
    from ..models.insight_drop_off_cohort_source import InsightDropOffCohortSource


T = TypeVar("T", bound="InsightSavedAccountCohortRequest")


@_attrs_define
class InsightSavedAccountCohortRequest:
    """Insight saved account cohort request."""

    name: str
    source: InsightDropOffCohortSource
    """Insight drop off cohort source."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        name = self.name

        source = self.source.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "name": name,
                "source": source,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.insight_drop_off_cohort_source import InsightDropOffCohortSource

        d = dict(src_dict)
        name = d.pop("name")

        source = InsightDropOffCohortSource.from_dict(d.pop("source"))

        insight_saved_account_cohort_request = cls(
            name=name,
            source=source,
        )

        insight_saved_account_cohort_request.additional_properties = d
        return insight_saved_account_cohort_request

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
