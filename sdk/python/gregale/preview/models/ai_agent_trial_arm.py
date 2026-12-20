from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar, cast

from attrs import define as _attrs_define
from attrs import field as _attrs_field

if TYPE_CHECKING:
    from ..models.ai_agent_trial_arm_trials_type_0_item import AIAgentTrialArmTrialsType0Item


T = TypeVar("T", bound="AIAgentTrialArm")


@_attrs_define
class AIAgentTrialArm:
    """One arm of an agent trial with its target and progress."""

    passed: int
    failed: int
    inconclusive: int
    consistent_cases: int
    charged_or_reserved_millicents: int
    trials: list[AIAgentTrialArmTrialsType0Item] | None
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        passed = self.passed

        failed = self.failed

        inconclusive = self.inconclusive

        consistent_cases = self.consistent_cases

        charged_or_reserved_millicents = self.charged_or_reserved_millicents

        trials: list[dict[str, Any]] | None
        if isinstance(self.trials, list):
            trials = []
            for trials_type_0_item_data in self.trials:
                trials_type_0_item = trials_type_0_item_data.to_dict()
                trials.append(trials_type_0_item)

        else:
            trials = self.trials

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "passed": passed,
                "failed": failed,
                "inconclusive": inconclusive,
                "consistent_cases": consistent_cases,
                "charged_or_reserved_millicents": charged_or_reserved_millicents,
                "trials": trials,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.ai_agent_trial_arm_trials_type_0_item import AIAgentTrialArmTrialsType0Item

        d = dict(src_dict)
        passed = d.pop("passed")

        failed = d.pop("failed")

        inconclusive = d.pop("inconclusive")

        consistent_cases = d.pop("consistent_cases")

        charged_or_reserved_millicents = d.pop("charged_or_reserved_millicents")

        def _parse_trials(data: object) -> list[AIAgentTrialArmTrialsType0Item] | None:
            if data is None:
                return data
            try:
                if not isinstance(data, list):
                    raise TypeError()
                trials_type_0 = []
                _trials_type_0 = data
                for trials_type_0_item_data in _trials_type_0:
                    trials_type_0_item = AIAgentTrialArmTrialsType0Item.from_dict(trials_type_0_item_data)

                    trials_type_0.append(trials_type_0_item)

                return trials_type_0
            except (TypeError, ValueError, AttributeError, KeyError):
                pass
            return cast(list[AIAgentTrialArmTrialsType0Item] | None, data)

        trials = _parse_trials(d.pop("trials"))

        ai_agent_trial_arm = cls(
            passed=passed,
            failed=failed,
            inconclusive=inconclusive,
            consistent_cases=consistent_cases,
            charged_or_reserved_millicents=charged_or_reserved_millicents,
            trials=trials,
        )

        ai_agent_trial_arm.additional_properties = d
        return ai_agent_trial_arm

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
