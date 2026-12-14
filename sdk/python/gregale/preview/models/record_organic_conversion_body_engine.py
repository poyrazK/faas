from typing import Literal

RecordOrganicConversionBodyEngine = Literal["google", "other"]

RECORD_ORGANIC_CONVERSION_BODY_ENGINE_VALUES: set[RecordOrganicConversionBodyEngine] = {
    "google",
    "other",
}


def check_record_organic_conversion_body_engine(value: str) -> RecordOrganicConversionBodyEngine:
    if value in RECORD_ORGANIC_CONVERSION_BODY_ENGINE_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {RECORD_ORGANIC_CONVERSION_BODY_ENGINE_VALUES!r}")
