from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar, cast
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.ai_comparison_request_expected import AIComparisonRequestExpected


T = TypeVar("T", bound="AIComparisonRequest")


@_attrs_define
class AIComparisonRequest:
    """Supply text fixtures or select logged calls by app and optional feature. Omit quote to preview."""

    target: int
    judge_integration_id: UUID
    judge_model: str
    budget_millicents: int
    max_loss_rate: int
    model: str | Unset = UNSET
    app_id: UUID | Unset = UNSET
    capture_model: str | Unset = UNSET
    """Exact model returned by the provider in the baseline log."""
    feature: str | Unset = UNSET
    capture_ids: list[UUID] | Unset = UNSET
    fixtures: list[str] | Unset = UNSET
    require_json: bool | Unset = UNSET
    expected: AIComparisonRequestExpected | Unset = UNSET
    quote: str | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        target = self.target

        judge_integration_id = str(self.judge_integration_id)

        judge_model = self.judge_model

        budget_millicents = self.budget_millicents

        max_loss_rate = self.max_loss_rate

        model = self.model

        app_id: str | Unset = UNSET
        if not isinstance(self.app_id, Unset):
            app_id = str(self.app_id)

        capture_model = self.capture_model

        feature = self.feature

        capture_ids: list[str] | Unset = UNSET
        if not isinstance(self.capture_ids, Unset):
            capture_ids = []
            for capture_ids_item_data in self.capture_ids:
                capture_ids_item = str(capture_ids_item_data)
                capture_ids.append(capture_ids_item)

        fixtures: list[str] | Unset = UNSET
        if not isinstance(self.fixtures, Unset):
            fixtures = self.fixtures

        require_json = self.require_json

        expected: dict[str, Any] | Unset = UNSET
        if not isinstance(self.expected, Unset):
            expected = self.expected.to_dict()

        quote = self.quote

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "target": target,
                "judge_integration_id": judge_integration_id,
                "judge_model": judge_model,
                "budget_millicents": budget_millicents,
                "max_loss_rate": max_loss_rate,
            }
        )
        if model is not UNSET:
            field_dict["model"] = model
        if app_id is not UNSET:
            field_dict["app_id"] = app_id
        if capture_model is not UNSET:
            field_dict["capture_model"] = capture_model
        if feature is not UNSET:
            field_dict["feature"] = feature
        if capture_ids is not UNSET:
            field_dict["capture_ids"] = capture_ids
        if fixtures is not UNSET:
            field_dict["fixtures"] = fixtures
        if require_json is not UNSET:
            field_dict["require_json"] = require_json
        if expected is not UNSET:
            field_dict["expected"] = expected
        if quote is not UNSET:
            field_dict["quote"] = quote

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.ai_comparison_request_expected import AIComparisonRequestExpected

        d = dict(src_dict)
        target = d.pop("target")

        judge_integration_id = UUID(d.pop("judge_integration_id"))

        judge_model = d.pop("judge_model")

        budget_millicents = d.pop("budget_millicents")

        max_loss_rate = d.pop("max_loss_rate")

        model = d.pop("model", UNSET)

        _app_id = d.pop("app_id", UNSET)
        app_id: UUID | Unset
        if isinstance(_app_id, Unset):
            app_id = UNSET
        else:
            app_id = UUID(_app_id)

        capture_model = d.pop("capture_model", UNSET)

        feature = d.pop("feature", UNSET)

        _capture_ids = d.pop("capture_ids", UNSET)
        capture_ids: list[UUID] | Unset = UNSET
        if _capture_ids is not UNSET:
            capture_ids = []
            for capture_ids_item_data in _capture_ids:
                capture_ids_item = UUID(capture_ids_item_data)

                capture_ids.append(capture_ids_item)

        fixtures = cast(list[str], d.pop("fixtures", UNSET))

        require_json = d.pop("require_json", UNSET)

        _expected = d.pop("expected", UNSET)
        expected: AIComparisonRequestExpected | Unset
        if isinstance(_expected, Unset):
            expected = UNSET
        else:
            expected = AIComparisonRequestExpected.from_dict(_expected)

        quote = d.pop("quote", UNSET)

        ai_comparison_request = cls(
            target=target,
            judge_integration_id=judge_integration_id,
            judge_model=judge_model,
            budget_millicents=budget_millicents,
            max_loss_rate=max_loss_rate,
            model=model,
            app_id=app_id,
            capture_model=capture_model,
            feature=feature,
            capture_ids=capture_ids,
            fixtures=fixtures,
            require_json=require_json,
            expected=expected,
            quote=quote,
        )

        ai_comparison_request.additional_properties = d
        return ai_comparison_request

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
