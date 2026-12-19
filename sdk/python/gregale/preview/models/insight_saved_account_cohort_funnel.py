from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define

from ..models.insight_saved_account_cohort_funnel_unit import (
    InsightSavedAccountCohortFunnelUnit,
    check_insight_saved_account_cohort_funnel_unit,
)
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.insight_step_request import InsightStepRequest


T = TypeVar("T", bound="InsightSavedAccountCohortFunnel")


@_attrs_define
class InsightSavedAccountCohortFunnel:
    """Funnel used to capture a saved cohort. Steps are empty for follow-up cohorts."""

    steps: list[InsightStepRequest]
    from_: datetime.datetime | Unset = UNSET
    until: datetime.datetime | Unset = UNSET
    window: str | Unset = UNSET
    """Go duration from the first step to the last, 1h to 720h; default 168h (in InsightSavedAccountCohortFunnel)."""
    unit: InsightSavedAccountCohortFunnelUnit | Unset = "customer"
    by: str | Unset = UNSET
    """flag:KEY or property:KEY (in InsightSavedAccountCohortFunnel)."""
    cohort: str | Unset = UNSET
    """Live cohort key for an account funnel without a breakdown (in InsightSavedAccountCohortFunnel)."""
    comparison_cohort: str | Unset = UNSET
    """A second live cohort evaluated with the same settings as cohort (in InsightSavedAccountCohortFunnel)."""

    def to_dict(self) -> dict[str, Any]:
        steps = []
        for steps_item_data in self.steps:
            steps_item = steps_item_data.to_dict()
            steps.append(steps_item)

        from_: str | Unset = UNSET
        if not isinstance(self.from_, Unset):
            from_ = self.from_.isoformat()

        until: str | Unset = UNSET
        if not isinstance(self.until, Unset):
            until = self.until.isoformat()

        window = self.window

        unit: str | Unset = UNSET
        if not isinstance(self.unit, Unset):
            unit = self.unit

        by = self.by

        cohort = self.cohort

        comparison_cohort = self.comparison_cohort

        field_dict: dict[str, Any] = {}

        field_dict.update(
            {
                "steps": steps,
            }
        )
        if from_ is not UNSET:
            field_dict["from"] = from_
        if until is not UNSET:
            field_dict["until"] = until
        if window is not UNSET:
            field_dict["window"] = window
        if unit is not UNSET:
            field_dict["unit"] = unit
        if by is not UNSET:
            field_dict["by"] = by
        if cohort is not UNSET:
            field_dict["cohort"] = cohort
        if comparison_cohort is not UNSET:
            field_dict["comparison_cohort"] = comparison_cohort

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.insight_step_request import InsightStepRequest

        d = dict(src_dict)
        steps = []
        _steps = d.pop("steps")
        for steps_item_data in _steps:
            steps_item = InsightStepRequest.from_dict(steps_item_data)

            steps.append(steps_item)

        _from_ = d.pop("from", UNSET)
        from_: datetime.datetime | Unset
        if isinstance(_from_, Unset):
            from_ = UNSET
        else:
            from_ = datetime.datetime.fromisoformat(_from_)

        _until = d.pop("until", UNSET)
        until: datetime.datetime | Unset
        if isinstance(_until, Unset):
            until = UNSET
        else:
            until = datetime.datetime.fromisoformat(_until)

        window = d.pop("window", UNSET)

        _unit = d.pop("unit", UNSET)
        unit: InsightSavedAccountCohortFunnelUnit | Unset
        if isinstance(_unit, Unset):
            unit = UNSET
        else:
            unit = check_insight_saved_account_cohort_funnel_unit(_unit)

        by = d.pop("by", UNSET)

        cohort = d.pop("cohort", UNSET)

        comparison_cohort = d.pop("comparison_cohort", UNSET)

        insight_saved_account_cohort_funnel = cls(
            steps=steps,
            from_=from_,
            until=until,
            window=window,
            unit=unit,
            by=by,
            cohort=cohort,
            comparison_cohort=comparison_cohort,
        )

        return insight_saved_account_cohort_funnel
