from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar, cast

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.insight_fix_validation_cohort_source import InsightFixValidationCohortSource
    from ..models.insight_retention_follow_up_cohort_source import InsightRetentionFollowUpCohortSource
    from ..models.insight_saved_account_cohort_funnel import InsightSavedAccountCohortFunnel


T = TypeVar("T", bound="InsightSavedAccountCohortSource")


@_attrs_define
class InsightSavedAccountCohortSource:
    """Insight saved account cohort source."""

    funnel: InsightSavedAccountCohortFunnel
    """Funnel used to capture a saved cohort. Steps are empty for follow-up cohorts."""
    step: int
    """One-based funnel step or zero for a retention follow-up."""
    event: None | str
    """Following funnel event when applicable."""
    funnel_name: str | Unset = UNSET
    fix_validation: InsightFixValidationCohortSource | Unset = UNSET
    """Saved fix comparison behind this cohort. The parent funnel range contains the post-fix entry window."""
    retention_follow_up: InsightRetentionFollowUpCohortSource | Unset = UNSET
    """Insight retention follow up cohort source."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        funnel = self.funnel.to_dict()

        step = self.step

        event: None | str
        event = self.event

        funnel_name = self.funnel_name

        fix_validation: dict[str, Any] | Unset = UNSET
        if not isinstance(self.fix_validation, Unset):
            fix_validation = self.fix_validation.to_dict()

        retention_follow_up: dict[str, Any] | Unset = UNSET
        if not isinstance(self.retention_follow_up, Unset):
            retention_follow_up = self.retention_follow_up.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "funnel": funnel,
                "step": step,
                "event": event,
            }
        )
        if funnel_name is not UNSET:
            field_dict["funnel_name"] = funnel_name
        if fix_validation is not UNSET:
            field_dict["fix_validation"] = fix_validation
        if retention_follow_up is not UNSET:
            field_dict["retention_follow_up"] = retention_follow_up

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.insight_fix_validation_cohort_source import InsightFixValidationCohortSource
        from ..models.insight_retention_follow_up_cohort_source import InsightRetentionFollowUpCohortSource
        from ..models.insight_saved_account_cohort_funnel import InsightSavedAccountCohortFunnel

        d = dict(src_dict)
        funnel = InsightSavedAccountCohortFunnel.from_dict(d.pop("funnel"))

        step = d.pop("step")

        def _parse_event(data: object) -> None | str:
            if data is None:
                return data
            return cast(None | str, data)

        event = _parse_event(d.pop("event"))

        funnel_name = d.pop("funnel_name", UNSET)

        _fix_validation = d.pop("fix_validation", UNSET)
        fix_validation: InsightFixValidationCohortSource | Unset
        if isinstance(_fix_validation, Unset):
            fix_validation = UNSET
        else:
            fix_validation = InsightFixValidationCohortSource.from_dict(_fix_validation)

        _retention_follow_up = d.pop("retention_follow_up", UNSET)
        retention_follow_up: InsightRetentionFollowUpCohortSource | Unset
        if isinstance(_retention_follow_up, Unset):
            retention_follow_up = UNSET
        else:
            retention_follow_up = InsightRetentionFollowUpCohortSource.from_dict(_retention_follow_up)

        insight_saved_account_cohort_source = cls(
            funnel=funnel,
            step=step,
            event=event,
            funnel_name=funnel_name,
            fix_validation=fix_validation,
            retention_follow_up=retention_follow_up,
        )

        insight_saved_account_cohort_source.additional_properties = d
        return insight_saved_account_cohort_source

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
