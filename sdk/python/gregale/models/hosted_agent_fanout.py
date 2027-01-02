from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar, cast

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.hosted_agent_fanout_judge import HostedAgentFanoutJudge
    from ..models.hosted_agent_test_expect import HostedAgentTestExpect


T = TypeVar("T", bound="HostedAgentFanout")


@_attrs_define
class HostedAgentFanout:
    """Runs the task several times and keeps one result."""

    extend: bool | Unset = UNSET
    count: int | Unset = UNSET
    variants: list[str] | Unset = UNSET
    checks: list[HostedAgentTestExpect] | Unset = UNSET
    test: str | Unset = UNSET
    pick: str | Unset = UNSET
    retry: str | Unset = UNSET
    ai_budget_millicents: int | Unset = UNSET
    judge: HostedAgentFanoutJudge | Unset = UNSET
    """The run that compares the candidates of a task tried several times."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        extend = self.extend

        count = self.count

        variants: list[str] | Unset = UNSET
        if not isinstance(self.variants, Unset):
            variants = self.variants

        checks: list[dict[str, Any]] | Unset = UNSET
        if not isinstance(self.checks, Unset):
            checks = []
            for checks_item_data in self.checks:
                checks_item = checks_item_data.to_dict()
                checks.append(checks_item)

        test = self.test

        pick = self.pick

        retry = self.retry

        ai_budget_millicents = self.ai_budget_millicents

        judge: dict[str, Any] | Unset = UNSET
        if not isinstance(self.judge, Unset):
            judge = self.judge.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update({})
        if extend is not UNSET:
            field_dict["extend"] = extend
        if count is not UNSET:
            field_dict["count"] = count
        if variants is not UNSET:
            field_dict["variants"] = variants
        if checks is not UNSET:
            field_dict["checks"] = checks
        if test is not UNSET:
            field_dict["test"] = test
        if pick is not UNSET:
            field_dict["pick"] = pick
        if retry is not UNSET:
            field_dict["retry"] = retry
        if ai_budget_millicents is not UNSET:
            field_dict["ai_budget_millicents"] = ai_budget_millicents
        if judge is not UNSET:
            field_dict["judge"] = judge

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.hosted_agent_fanout_judge import HostedAgentFanoutJudge
        from ..models.hosted_agent_test_expect import HostedAgentTestExpect

        d = dict(src_dict)
        extend = d.pop("extend", UNSET)

        count = d.pop("count", UNSET)

        variants = cast(list[str], d.pop("variants", UNSET))

        _checks = d.pop("checks", UNSET)
        checks: list[HostedAgentTestExpect] | Unset = UNSET
        if _checks is not UNSET:
            checks = []
            for checks_item_data in _checks:
                checks_item = HostedAgentTestExpect.from_dict(checks_item_data)

                checks.append(checks_item)

        test = d.pop("test", UNSET)

        pick = d.pop("pick", UNSET)

        retry = d.pop("retry", UNSET)

        ai_budget_millicents = d.pop("ai_budget_millicents", UNSET)

        _judge = d.pop("judge", UNSET)
        judge: HostedAgentFanoutJudge | Unset
        if isinstance(_judge, Unset):
            judge = UNSET
        else:
            judge = HostedAgentFanoutJudge.from_dict(_judge)

        hosted_agent_fanout = cls(
            extend=extend,
            count=count,
            variants=variants,
            checks=checks,
            test=test,
            pick=pick,
            retry=retry,
            ai_budget_millicents=ai_budget_millicents,
            judge=judge,
        )

        hosted_agent_fanout.additional_properties = d
        return hosted_agent_fanout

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
