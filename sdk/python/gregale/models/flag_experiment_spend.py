from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

if TYPE_CHECKING:
    from ..models.flag_experiment_ai_spend import FlagExperimentAISpend
    from ..models.flag_experiment_issues_spend import FlagExperimentIssuesSpend


T = TypeVar("T", bound="FlagExperimentSpend")


@_attrs_define
class FlagExperimentSpend:
    """One variant's AI gateway use and issue events, per exposed customer; descriptive, with no significance test."""

    variant: str
    exposed: int
    ai: FlagExperimentAISpend
    """AI gateway use by the variant's customers after first exposure, from the project's apps; cost in USD
    millicents."""
    issues: FlagExperimentIssuesSpend
    """Issue events of the variant's customers after first exposure, from the environment's deployments."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        variant = self.variant

        exposed = self.exposed

        ai = self.ai.to_dict()

        issues = self.issues.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "variant": variant,
                "exposed": exposed,
                "ai": ai,
                "issues": issues,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.flag_experiment_ai_spend import FlagExperimentAISpend
        from ..models.flag_experiment_issues_spend import FlagExperimentIssuesSpend

        d = dict(src_dict)
        variant = d.pop("variant")

        exposed = d.pop("exposed")

        ai = FlagExperimentAISpend.from_dict(d.pop("ai"))

        issues = FlagExperimentIssuesSpend.from_dict(d.pop("issues"))

        flag_experiment_spend = cls(
            variant=variant,
            exposed=exposed,
            ai=ai,
            issues=issues,
        )

        flag_experiment_spend.additional_properties = d
        return flag_experiment_spend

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
