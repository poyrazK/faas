from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

if TYPE_CHECKING:
    from ..models.retention_follow_up_progress import RetentionFollowUpProgress


T = TypeVar("T", bound="RetentionFollowUpBaseline")


@_attrs_define
class RetentionFollowUpBaseline:
    """Retention follow up baseline."""

    cohort_id: UUID
    name: str
    result: RetentionFollowUpProgress
    """Retention follow up progress."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        cohort_id = str(self.cohort_id)

        name = self.name

        result = self.result.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "cohort_id": cohort_id,
                "name": name,
                "result": result,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.retention_follow_up_progress import RetentionFollowUpProgress

        d = dict(src_dict)
        cohort_id = UUID(d.pop("cohort_id"))

        name = d.pop("name")

        result = RetentionFollowUpProgress.from_dict(d.pop("result"))

        retention_follow_up_baseline = cls(
            cohort_id=cohort_id,
            name=name,
            result=result,
        )

        retention_follow_up_baseline.additional_properties = d
        return retention_follow_up_baseline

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
