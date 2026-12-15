from typing import Literal

RecordOrganicConversionBodyStage = Literal[
    "organic_first_deploy", "organic_landing", "organic_product_click", "organic_signup"
]

RECORD_ORGANIC_CONVERSION_BODY_STAGE_VALUES: set[RecordOrganicConversionBodyStage] = {
    "organic_first_deploy",
    "organic_landing",
    "organic_product_click",
    "organic_signup",
}


def check_record_organic_conversion_body_stage(value: str) -> RecordOrganicConversionBodyStage:
    if value in RECORD_ORGANIC_CONVERSION_BODY_STAGE_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {RECORD_ORGANIC_CONVERSION_BODY_STAGE_VALUES!r}")
