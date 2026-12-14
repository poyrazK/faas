from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define

from ..models.record_organic_conversion_body_engine import (
    RecordOrganicConversionBodyEngine,
    check_record_organic_conversion_body_engine,
)
from ..models.record_organic_conversion_body_landing import (
    RecordOrganicConversionBodyLanding,
    check_record_organic_conversion_body_landing,
)
from ..models.record_organic_conversion_body_stage import (
    RecordOrganicConversionBodyStage,
    check_record_organic_conversion_body_stage,
)

T = TypeVar("T", bound="RecordOrganicConversionBody")


@_attrs_define
class RecordOrganicConversionBody:
    stage: RecordOrganicConversionBodyStage
    engine: RecordOrganicConversionBodyEngine
    landing: RecordOrganicConversionBodyLanding

    def to_dict(self) -> dict[str, Any]:
        stage: str = self.stage

        engine: str = self.engine

        landing: str = self.landing

        field_dict: dict[str, Any] = {}

        field_dict.update(
            {
                "stage": stage,
                "engine": engine,
                "landing": landing,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        stage = check_record_organic_conversion_body_stage(d.pop("stage"))

        engine = check_record_organic_conversion_body_engine(d.pop("engine"))

        landing = check_record_organic_conversion_body_landing(d.pop("landing"))

        record_organic_conversion_body = cls(
            stage=stage,
            engine=engine,
            landing=landing,
        )

        return record_organic_conversion_body
